// Package docker reads container state and logs from the Docker Engine API. It only
// issues GET requests: it has no method that can start, stop or change anything.
// Point DOCKER_HOST at a read-only socket proxy rather than the raw socket where possible.
package docker

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

var (
	ErrNotFound    = errors.New("container not found")
	ErrInvalidName = errors.New("invalid container name")
	// ErrUnreachable matches every error that means the Engine API did not answer, see noAnswer.
	ErrUnreachable = errors.New("docker unreachable")
)

// unreachable makes err match ErrUnreachable and keeps its text.
type unreachable struct{ error }

func (unreachable) Is(target error) bool { return target == ErrUnreachable }
func (e unreachable) Unwrap() error      { return e.error }

// noAnswer decides what counts as silence of the Engine API rather than an answer: no HTTP
// response at all (status 0), a gateway status, which a proxy sends for a daemon that is down,
// or a connection that broke off in the middle of the reply. Any other status is an answer, a
// 500 and a 403 too, and so is a complete reply that makes no sense.
func noAnswer(status int, cutShort bool) bool {
	switch status {
	case 0, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	}
	return cutShort
}

// failure counts err and marks it as unreachable if Docker did not answer.
func (c *Client) failure(status int, cutShort bool, err error) error {
	if err = c.failed(err); noAnswer(status, cutShort) {
		return unreachable{err}
	}
	return err
}

// validName is Docker's own rule for container names. Checking it before a name goes
// into a URL path keeps a crafted name from reaching another Engine endpoint.
var validName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,254}$`)

func ValidName(name string) bool { return validName.MatchString(name) }

type Client struct {
	http *http.Client // no overall timeout: log streams stay open; callers pass deadlines
	base string

	failures atomic.Int64
}

// SetTransport replaces the connection to the Engine. For tests.
func (c *Client) SetTransport(rt http.RoundTripper) { c.http.Transport = rt }

// Failures counts the requests that failed since the start: no connection, a timeout, an
// error status or an unreadable answer. A missing container is an answer, not a failure.
func (c *Client) Failures() int64 { return c.failures.Load() }

// failed counts err, unless the caller gave up on the request (a closed log page, shutdown).
func (c *Client) failed(err error) error {
	if !errors.Is(err, context.Canceled) {
		c.failures.Add(1)
	}
	return err
}

// New returns a client for host (unix:///var/run/docker.sock, tcp://proxy:2375 or
// http://proxy:2375), or nil when host is empty, which turns the feature off.
func New(host string) (*Client, error) {
	if host == "" {
		return nil, nil
	}
	u, err := url.Parse(host)
	if err != nil {
		return nil, fmt.Errorf("DOCKER_HOST: %w", err)
	}
	switch u.Scheme {
	case "unix":
		path := u.Path
		tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", path)
		}}
		return &Client{http: &http.Client{Transport: tr}, base: "http://docker"}, nil
	case "tcp", "http":
		if u.Host == "" {
			return nil, fmt.Errorf("DOCKER_HOST %q has no host", host)
		}
		return &Client{http: &http.Client{Transport: &http.Transport{}}, base: "http://" + u.Host}, nil
	default:
		return nil, fmt.Errorf("DOCKER_HOST must be unix://, tcp:// or http://, got %q", host)
	}
}

func (c *Client) get(ctx context.Context, path string, q url.Values) (*http.Response, error) {
	u := c.base + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, c.failure(0, false, fmt.Errorf("docker unreachable: %w", unwrapURL(err)))
	}
	switch {
	case res.StatusCode == http.StatusNotFound:
		_ = res.Body.Close()
		return nil, ErrNotFound
	case res.StatusCode != http.StatusOK:
		_ = res.Body.Close()
		return nil, c.failure(res.StatusCode, false, fmt.Errorf("docker answered HTTP %d", res.StatusCode))
	}
	return res, nil
}

// unwrapURL drops the request URL from net/http errors; it carries the proxy address.
func unwrapURL(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

func (c *Client) decode(res *http.Response, v any) error {
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err != nil {
		return c.failure(res.StatusCode, true, err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		return c.failure(res.StatusCode, false, err)
	}
	return nil
}

// Answers reports whether the Engine API answers at all, by asking for the container list. What
// it answers does not matter.
func (c *Client) Answers(ctx context.Context) bool {
	res, err := c.get(ctx, "/containers/json", url.Values{"all": {"1"}})
	if err != nil {
		return !errors.Is(err, ErrUnreachable)
	}
	_ = res.Body.Close()
	return true
}

// projectLabel is set by Docker Compose on every container it creates.
const projectLabel = "com.docker.compose.project"

// Container is one row of the container list.
type Container struct {
	Name   string            `json:"name"`
	Image  string            `json:"image"`
	State  string            `json:"state"`  // running, exited, restarting, paused, created, dead
	Status string            `json:"status"` // Docker's text, e.g. "Up 3 hours (healthy)"
	Health string            `json:"health"` // healthy, unhealthy, starting, or "" without a healthcheck
	Labels map[string]string `json:"-"`
}

// Project is the container's Compose project, or "".
func (c Container) Project() string { return c.Labels[projectLabel] }

func (c *Client) List(ctx context.Context) ([]Container, error) {
	res, err := c.get(ctx, "/containers/json", url.Values{"all": {"1"}})
	if err != nil {
		return nil, err
	}
	var raw []struct {
		Names  []string
		Image  string
		State  string
		Status string
		Labels map[string]string
	}
	if err := c.decode(res, &raw); err != nil {
		return nil, err
	}
	out := make([]Container, 0, len(raw))
	for _, r := range raw {
		name := ""
		if len(r.Names) > 0 {
			name = strings.TrimPrefix(r.Names[0], "/")
		}
		out = append(out, Container{Name: name, Image: r.Image, State: r.State, Status: r.Status, Health: healthFromStatus(r.Status), Labels: r.Labels})
	}
	return out, nil
}

func healthFromStatus(s string) string {
	switch {
	case strings.Contains(s, "(unhealthy)"):
		return "unhealthy"
	case strings.Contains(s, "(healthy)"):
		return "healthy"
	case strings.Contains(s, "(health: starting)"):
		return "starting"
	}
	return ""
}

// State is what a check needs from GET /containers/{name}/json.
type State struct {
	Status       string // running, exited, restarting, paused, created, dead
	ExitCode     int
	Health       string // healthy, unhealthy, starting, or ""
	RestartCount int
	StartedAt    time.Time
	TTY          bool
	MemoryLimit  int64 // bytes; 0 = no limit of its own
}

func (c *Client) Inspect(ctx context.Context, name string) (State, error) {
	if !ValidName(name) {
		return State{}, ErrInvalidName
	}
	res, err := c.get(ctx, "/containers/"+url.PathEscape(name)+"/json", nil)
	if err != nil {
		return State{}, err
	}
	var raw struct {
		Name         string
		RestartCount int
		State        struct {
			Status    string
			ExitCode  int
			StartedAt time.Time
			Health    *struct{ Status string }
		}
		Config     struct{ Tty bool }
		HostConfig struct{ Memory int64 }
	}
	if err := c.decode(res, &raw); err != nil {
		return State{}, err
	}
	// The Engine also resolves a unique id prefix, so "db" can match a container whose id
	// starts with db once the one named db is gone. Only the exact name counts.
	if raw.Name != "/"+name {
		return State{}, ErrNotFound
	}
	s := State{Status: raw.State.Status, ExitCode: raw.State.ExitCode, RestartCount: raw.RestartCount, StartedAt: raw.State.StartedAt, TTY: raw.Config.Tty, MemoryLimit: raw.HostConfig.Memory}
	if raw.State.Health != nil {
		s.Health = raw.State.Health.Status
	}
	return s, nil
}

// ErrNoMemoryStats means the container has stopped, or the kernel does not account memory
// per container.
var ErrNoMemoryStats = errors.New("no memory stats")

// Memory returns the bytes a running container uses, without the page cache the kernel can
// take back: the figure `docker stats` shows.
func (c *Client) Memory(ctx context.Context, name string) (int64, error) {
	if !ValidName(name) {
		return 0, ErrInvalidName
	}
	// one-shot skips the second CPU sample, which takes the Engine a second or more.
	res, err := c.get(ctx, "/containers/"+url.PathEscape(name)+"/stats", url.Values{"stream": {"false"}, "one-shot": {"true"}})
	if err != nil {
		return 0, err
	}
	var raw struct {
		Memory struct {
			Usage int64
			Stats struct {
				V1Inactive int64 `json:"total_inactive_file"` // cgroup v1
				V2Inactive int64 `json:"inactive_file"`       // cgroup v2; v1 has it too, without children
			}
		} `json:"memory_stats"`
	}
	if err := c.decode(res, &raw); err != nil {
		return 0, err
	}
	m := raw.Memory
	if m.Usage == 0 {
		return 0, ErrNoMemoryStats
	}
	inactive := m.Stats.V1Inactive
	if inactive == 0 {
		inactive = m.Stats.V2Inactive
	}
	if inactive < m.Usage {
		return m.Usage - inactive, nil
	}
	return m.Usage, nil
}

// Line is one log line. Stream is "stdout" or "stderr" ("" for TTY containers, which
// merge both).
type Line struct {
	Time   string `json:"time"`
	Stream string `json:"stream"`
	Text   string `json:"text"`
}

// MaxLine caps one log line; longer lines are cut so one runaway line cannot fill memory.
const MaxLine = 16 << 10

// LogStream is an open log response. Read it with Each, then Close it.
type LogStream struct {
	body io.ReadCloser
	tty  bool
}

// Logs opens the last tail lines of name, only those after since when it is set, and
// then, when follow is set, new lines as they come. Errors such as a missing container
// come back here, before any line is read.
func (c *Client) Logs(ctx context.Context, name string, tail int, since time.Time, follow bool) (*LogStream, error) {
	st, err := c.Inspect(ctx, name)
	if err != nil {
		return nil, err
	}
	q := url.Values{"stdout": {"1"}, "stderr": {"1"}, "timestamps": {"1"}, "tail": {strconv.Itoa(tail)}}
	if follow {
		q.Set("follow", "1")
	}
	if !since.IsZero() {
		q.Set("since", fmt.Sprintf("%d.%09d", since.Unix(), since.Nanosecond()))
	}
	res, err := c.get(ctx, "/containers/"+url.PathEscape(name)+"/logs", q)
	if err != nil {
		return nil, err
	}
	return &LogStream{body: res.Body, tty: st.TTY}, nil
}

// Each calls fn for every line until the stream ends, its context ends or fn returns an
// error. A TTY container's log is raw text; any other is multiplexed.
func (l *LogStream) Each(fn func(Line) error) error {
	if l.tty {
		return scanLines(l.body, "", fn)
	}
	return demux(l.body, fn)
}

func (l *LogStream) Close() error { return l.body.Close() }

// demux splits Docker's multiplexed stream: each frame is an 8-byte header (stream type,
// 3 zero bytes, big-endian payload size) followed by the payload, which may hold part
// of a line or several lines.
func demux(r io.Reader, fn func(Line) error) error {
	br := bufio.NewReader(r)
	partial := map[byte]*strings.Builder{1: {}, 2: {}}
	var hdr [8]byte
	for {
		if _, err := io.ReadFull(br, hdr[:]); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return flush(partial, fn)
			}
			return err
		}
		kind := hdr[0]
		size := int64(binary.BigEndian.Uint32(hdr[4:]))
		b, ok := partial[kind]
		if !ok { // stdin echo or unknown: skip the payload
			if _, err := io.CopyN(io.Discard, br, size); err != nil {
				return nil
			}
			continue
		}
		payload := make([]byte, min(size, 1<<20))
		if _, err := io.ReadFull(br, payload); err != nil {
			return flush(partial, fn)
		}
		if size > int64(len(payload)) {
			if _, err := io.CopyN(io.Discard, br, size-int64(len(payload))); err != nil {
				return flush(partial, fn)
			}
		}
		for len(payload) > 0 {
			i := strings.IndexByte(string(payload), '\n')
			if i < 0 {
				if b.Len() < MaxLine {
					b.Write(payload[:min(len(payload), MaxLine-b.Len())])
				}
				break
			}
			if b.Len() < MaxLine {
				b.Write(payload[:min(i, MaxLine-b.Len())])
			}
			if err := fn(parse(b.String(), streamName(kind))); err != nil {
				return err
			}
			b.Reset()
			payload = payload[i+1:]
		}
	}
}

func flush(partial map[byte]*strings.Builder, fn func(Line) error) error {
	for _, k := range []byte{1, 2} {
		if b := partial[k]; b.Len() > 0 {
			if err := fn(parse(b.String(), streamName(k))); err != nil {
				return err
			}
		}
	}
	return nil
}

func streamName(k byte) string {
	if k == 2 {
		return "stderr"
	}
	return "stdout"
}

func scanLines(r io.Reader, stream string, fn func(Line) error) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		t := sc.Text()
		if len(t) > MaxLine {
			t = t[:MaxLine]
		}
		if err := fn(parse(t, stream)); err != nil {
			return err
		}
	}
	if errors.Is(sc.Err(), bufio.ErrTooLong) {
		return nil // a line over 1 MiB ends the stream; the client reconnects
	}
	return sc.Err()
}

// parse splits the RFC 3339 timestamp Docker puts before each line and strips ANSI
// colour codes and the carriage return of CRLF output.
func parse(raw, stream string) Line {
	l := Line{Stream: stream, Text: raw}
	if i := strings.IndexByte(raw, ' '); i > 0 {
		if _, err := time.Parse(time.RFC3339Nano, raw[:i]); err == nil {
			l.Time, l.Text = raw[:i], raw[i+1:]
		}
	}
	l.Text = ansi.ReplaceAllString(strings.TrimSuffix(l.Text, "\r"), "")
	return l
}

var ansi = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)
