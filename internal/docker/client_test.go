package docker

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func frame(kind byte, s string) []byte {
	h := make([]byte, 8, 8+len(s))
	h[0] = kind
	binary.BigEndian.PutUint32(h[4:], uint32(len(s)))
	return append(h, s...)
}

// fake answers the few Engine endpoints the client uses.
func fake(t *testing.T, tty bool, logs []byte) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("client sent %s", r.Method)
		}
		switch r.URL.Path {
		case "/containers/json":
			_, _ = fmt.Fprint(w, `[{"Names":["/web"],"Image":"nginx","State":"running","Status":"Up 2 hours (healthy)"},{"Names":["/job"],"Image":"busybox","State":"exited","Status":"Exited (1) 3 minutes ago"}]`)
		case "/containers/web/json":
			_, _ = fmt.Fprintf(w, `{"Name":"/web","RestartCount":2,"State":{"Status":"running","ExitCode":0,"StartedAt":"2026-12-22T10:00:00Z","Health":{"Status":"healthy"}},"Config":{"Tty":%t}}`, tty)
		case "/containers/be/json": // id prefix of another container, as the Engine resolves it
			_, _ = fmt.Fprint(w, `{"Name":"/web","State":{"Status":"running"}}`)
		case "/containers/web/logs":
			if r.URL.Query().Get("tail") != "50" || r.URL.Query().Get("timestamps") != "1" {
				t.Errorf("logs query %s", r.URL.RawQuery)
			}
			_, _ = w.Write(logs)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	c, err := New("tcp://" + strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func collect(t *testing.T, c *Client) []Line {
	t.Helper()
	var got []Line
	ls, err := c.Logs(context.Background(), "web", 50, time.Time{}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ls.Close() }()
	if err := ls.Each(func(l Line) error { got = append(got, l); return nil }); err != nil {
		t.Fatal(err)
	}
	return got
}

func TestListAndInspect(t *testing.T) {
	c := fake(t, false, nil)
	list, err := c.List(context.Background())
	if err != nil || len(list) != 2 || list[0].Name != "web" || list[0].Health != "healthy" || list[1].State != "exited" {
		t.Fatalf("List = %+v, %v", list, err)
	}
	st, err := c.Inspect(context.Background(), "web")
	if err != nil || st.Status != "running" || st.Health != "healthy" || st.RestartCount != 2 {
		t.Fatalf("Inspect = %+v, %v", st, err)
	}
	if _, err := c.Inspect(context.Background(), "gone"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing container: %v, want ErrNotFound", err)
	}
	if _, err := c.Inspect(context.Background(), "be"); !errors.Is(err, ErrNotFound) {
		t.Errorf("id prefix resolved to another container: %v, want ErrNotFound", err)
	}
	if _, err := c.Logs(context.Background(), "gone", 10, time.Time{}, true); !errors.Is(err, ErrNotFound) {
		t.Errorf("logs of missing container: %v, want ErrNotFound", err)
	}
	for _, bad := range []string{"../images/json", "a/b", "", "-x", "web?all=1"} {
		if _, err := c.Inspect(context.Background(), bad); !errors.Is(err, ErrInvalidName) {
			t.Errorf("Inspect(%q) = %v, want ErrInvalidName", bad, err)
		}
	}
}

func TestLogsMultiplexed(t *testing.T) {
	var b []byte
	b = append(b, frame(1, "2026-12-22T10:00:00.1Z hello\n2026-12-22T10:00:00.2Z wor")...)
	b = append(b, frame(2, "2026-12-22T10:00:00.3Z \x1b[31mboom\x1b[0m\r\n")...)
	b = append(b, frame(1, "ld\n2026-12-22T10:00:00.4Z tail-no-newline")...)
	got := collect(t, fake(t, false, b))
	want := []Line{
		{"2026-12-22T10:00:00.1Z", "stdout", "hello"},
		{"2026-12-22T10:00:00.3Z", "stderr", "boom"},
		{"2026-12-22T10:00:00.2Z", "stdout", "world"},
		{"2026-12-22T10:00:00.4Z", "stdout", "tail-no-newline"},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

func TestLogsTTY(t *testing.T) {
	got := collect(t, fake(t, true, []byte("2026-12-22T10:00:00Z one\r\n2026-12-22T10:00:01Z two\n")))
	if len(got) != 2 || got[0].Text != "one" || got[1].Text != "two" || got[0].Stream != "" {
		t.Errorf("got %q", got)
	}
}

func TestLongLineIsCut(t *testing.T) {
	long := strings.Repeat("x", MaxLine*2)
	got := collect(t, fake(t, false, append(frame(1, long+"\n"), frame(1, "next\n")...)))
	if len(got) != 2 || len(got[0].Text) != MaxLine || got[1].Text != "next" {
		t.Errorf("lines %d, first %d bytes", len(got), len(got[0].Text))
	}
}

func TestDaemonDown(t *testing.T) {
	c, _ := New("tcp://127.0.0.1:1")
	if _, err := c.List(context.Background()); err == nil || !strings.Contains(err.Error(), "docker unreachable") {
		t.Errorf("err = %v", err)
	}
	if c, err := New(""); c != nil || err != nil {
		t.Errorf("empty host = %v, %v; want feature off", c, err)
	}
	if _, err := New("ssh://host"); err == nil {
		t.Error("ssh:// accepted")
	}
}

func TestMemory(t *testing.T) {
	for name, tc := range map[string]struct {
		body string
		want int64
		err  error
	}{
		"cgroup v2":          {`{"usage":100,"stats":{"inactive_file":30}}`, 70, nil},
		"cgroup v1":          {`{"usage":100,"stats":{"inactive_file":10,"total_inactive_file":40}}`, 60, nil},
		"inactive above use": {`{"usage":100,"stats":{"inactive_file":300}}`, 100, nil},
		"stopped":            {`{}`, 0, ErrNoMemoryStats},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if q := r.URL.Query(); r.URL.Path != "/containers/web/stats" || q.Get("stream") != "false" || q.Get("one-shot") != "true" {
				t.Errorf("request %s", r.URL)
			}
			_, _ = fmt.Fprintf(w, `{"memory_stats":%s}`, tc.body)
		}))
		c, _ := New("tcp://" + strings.TrimPrefix(srv.URL, "http://"))
		if got, err := c.Memory(context.Background(), "web"); got != tc.want || !errors.Is(err, tc.err) {
			t.Errorf("%s = %d %v, want %d %v", name, got, err, tc.want, tc.err)
		}
		srv.Close()
	}
	c, _ := New("tcp://127.0.0.1:1")
	if _, err := c.Memory(context.Background(), "../x"); !errors.Is(err, ErrInvalidName) {
		t.Errorf("bad name = %v", err)
	}
}

func TestFailures(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/containers/refused/json":
			w.WriteHeader(http.StatusForbidden)
		case "/containers/broken/json":
			w.WriteHeader(http.StatusBadGateway)
		case "/containers/garbage/json":
			_, _ = fmt.Fprint(w, "not json")
		case "/containers/slow/json":
			<-r.Context().Done()
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	c, err := New(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	brief := func() context.Context {
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		t.Cleanup(cancel)
		return ctx
	}
	gaveUp, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	for _, tc := range []struct {
		name string
		ctx  context.Context
		want int64
	}{
		{"gone", context.Background(), 0},
		{"slow", gaveUp, 0}, // the caller left
		{"refused", context.Background(), 1},
		{"broken", context.Background(), 1},
		{"garbage", context.Background(), 1},
		{"slow", brief(), 1}, // timeout
	} {
		before := c.Failures()
		if _, err := c.Inspect(tc.ctx, tc.name); err == nil {
			t.Errorf("%s: no error", tc.name)
		}
		if got := c.Failures() - before; got != tc.want {
			t.Errorf("%s: counted %d failures, want %d", tc.name, got, tc.want)
		}
	}
}

// What counts as silence of the Engine, in one table. The runner turns silence into an outage,
// so a status that is in the wrong column either hides a container or alerts for all of them.
func TestNoAnswer(t *testing.T) {
	for status, want := range map[int]bool{
		0: true, 502: true, 503: true, 504: true,
		200: false, 301: false, 400: false, 401: false, 403: false, 404: false, 409: false, 429: false, 500: false, 501: false, 505: false,
	} {
		if got := noAnswer(status, false); got != want {
			t.Errorf("noAnswer(%d) = %v, want %v", status, got, want)
		}
	}
	if !noAnswer(200, true) {
		t.Error("a reply that breaks off is an answer")
	}

	// The same through the client: a broken connection, a reply cut short, and a complete one
	// that makes no sense.
	for name, tc := range map[string]struct {
		handler http.HandlerFunc
		silent  bool
	}{
		"closed": {func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }, true},
		"cut short": {func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "99")
			_, _ = fmt.Fprint(w, `{"Name"`)
		}, true},
		"no JSON":   {func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, "<html>") }, false},
		"empty":     {func(http.ResponseWriter, *http.Request) {}, false},
		"error 500": {func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) }, false},
		"error 503": {func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) }, true},
	} {
		srv := httptest.NewServer(tc.handler)
		c, _ := New("tcp://" + strings.TrimPrefix(srv.URL, "http://"))
		if _, err := c.Inspect(context.Background(), "web"); err == nil || errors.Is(err, ErrUnreachable) != tc.silent {
			t.Errorf("%s: %v, want unreachable %v", name, err, tc.silent)
		}
		srv.Close()
	}
}
