package api

import (
	"bufio"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/docker"
)

// fakeDocker serves "web" (running, healthy) whose log is two lines and then stays open
// until the request ends, as `docker logs -f` does.
func fakeDocker(t *testing.T) *docker.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/containers/json":
			_, _ = fmt.Fprint(w, `[{"Names":["/web"],"Image":"nginx","State":"running","Status":"Up 1 hour (healthy)"},{"Names":["/api"],"Image":"api","State":"exited","Status":"Exited (1)"}]`)
		case "/containers/web/json":
			_, _ = fmt.Fprint(w, `{"Name":"/web","RestartCount":0,"State":{"Status":"running","Health":{"Status":"healthy"}},"Config":{"Tty":false},"HostConfig":{"Memory":536870912}}`)
		case "/containers/web/stats":
			_, _ = fmt.Fprint(w, `{"memory_stats":{"usage":335544320,"stats":{"inactive_file":20971520}}}`)
		case "/containers/web/logs":
			for _, s := range []string{"2026-12-22T10:00:00Z hello <b>\n", "2026-12-22T10:00:01Z second\n"} {
				h := make([]byte, 8)
				h[0] = 1
				binary.BigEndian.PutUint32(h[4:], uint32(len(s)))
				_, _ = w.Write(append(h, s...))
			}
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	dc, err := docker.New("tcp://" + strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	return dc
}

func TestContainersOff(t *testing.T) {
	c := newClient(t, newTestServer(t, "", false))
	c.do("POST", "/auth/setup", admin, nil)
	if res := c.do("GET", "/containers", nil, nil); res.StatusCode != 503 {
		t.Errorf("list without DOCKER_HOST = %d, want 503", res.StatusCode)
	}
	if res := c.do("GET", "/containers/logs?name=web", nil, nil); res.StatusCode != 503 {
		t.Errorf("logs without DOCKER_HOST = %d, want 503", res.StatusCode)
	}
	var p Problem
	res := c.do("POST", "/monitors", map[string]any{"name": "d", "type": "docker", "docker": map[string][]string{"containers": {"web"}}}, &p)
	if res.StatusCode != 422 || p.Errors == nil || len(*p.Errors) == 0 || (*p.Errors)[0].Field != "docker.containers" {
		t.Errorf("docker monitor without DOCKER_HOST = %d %+v, want 422 on docker.containers", res.StatusCode, p)
	}
}

func TestContainersListAndMonitor(t *testing.T) {
	c := newClient(t, newTestServerDocker(t, "", false, fakeDocker(t)))
	c.do("POST", "/auth/setup", admin, nil)
	var list struct{ Items []Container }
	if res := c.do("GET", "/containers", nil, &list); res.StatusCode != 200 || len(list.Items) != 2 || list.Items[0].Name != "api" || list.Items[1].Health != "healthy" {
		t.Fatalf("list = %d %+v", res.StatusCode, list)
	}
	k := newKey(t, c, map[string]any{"name": "script"})
	req, _ := http.NewRequest("GET", c.srv.URL+"/api/v1/containers", nil)
	req.Header.Set("Authorization", "Bearer "+k.Token)
	if res, _ := c.srv.Client().Do(req); res.StatusCode != 401 {
		t.Errorf("list with API key = %d, want 401 (cookie only)", res.StatusCode)
	}

	for _, bad := range []string{"../x", "a b", ""} {
		if res := c.do("POST", "/monitors", map[string]any{"name": "d", "type": "docker", "docker": map[string][]string{"containers": {bad}}}, nil); res.StatusCode != 422 && res.StatusCode != 400 {
			t.Errorf("container %q = %d, want 4xx", bad, res.StatusCode)
		}
	}
	var m Monitor
	if res := c.do("POST", "/monitors", map[string]any{"name": "web", "type": "docker", "docker": map[string][]string{"containers": {"web"}}}, &m); res.StatusCode != 201 || m.Docker == nil || m.Docker.Containers[0] != "web" {
		t.Fatalf("create docker monitor = %d %+v", res.StatusCode, m)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		c.do("GET", "/monitors/"+itoa(m.Id), nil, &m)
		if m.Status == Up {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if m.Status != Up {
		t.Errorf("docker monitor status = %s, want up", m.Status)
	}
}

// A Docker that accepts the connection and never answers must not hold the request open.
func TestContainersListTimeout(t *testing.T) {
	alone(t) // it sets listTimeout, and the answer has a time limit
	old := listTimeout
	listTimeout = 100 * time.Millisecond
	t.Cleanup(func() { listTimeout = old })
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	t.Cleanup(srv.Close)
	dc, err := docker.New("tcp://" + strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	c := newClient(t, newTestServerDocker(t, "", false, dc))
	c.do("POST", "/auth/setup", admin, nil)
	start := time.Now()
	if res := c.do("GET", "/containers", nil, nil); res.StatusCode != 502 {
		t.Errorf("list with a hung Docker = %d, want 502", res.StatusCode)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("list with a hung Docker took %s, want about %s", d, listTimeout)
	}
}

func openLogs(t *testing.T, c *client, path string) (*http.Response, *bufio.Reader) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	req, _ := http.NewRequestWithContext(ctx, "GET", c.srv.URL+"/api/v1"+path, nil)
	res, err := c.c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = res.Body.Close() })
	return res, bufio.NewReader(res.Body)
}

func TestContainerLogsStream(t *testing.T) {
	c := newClient(t, newTestServerDocker(t, "", false, fakeDocker(t)))
	c.do("POST", "/auth/setup", admin, nil)

	if res, _ := openLogs(t, c, "/containers/logs?name=nope"); res.StatusCode != 404 {
		t.Errorf("missing container = %d, want 404", res.StatusCode)
	}
	if res, _ := openLogs(t, c, "/containers/logs?name=web&tail=5000"); res.StatusCode != 422 {
		t.Errorf("tail over max = %d, want 422", res.StatusCode)
	}
	res, r := openLogs(t, c, "/containers/logs?name=web&tail=10")
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("open = %d %s", res.StatusCode, res.Header.Get("Content-Type"))
	}
	var got []string
	for len(got) < 2 {
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatalf("read: %v (got %q)", err, got)
		}
		if strings.HasPrefix(line, "data: ") {
			got = append(got, strings.TrimSpace(line))
		}
	}
	if got[0] != `data: {"container":"web","stream":"stdout","text":"hello \u003cb\u003e","time":"2026-12-22T10:00:00Z"}` || !strings.Contains(got[1], `"second"`) {
		t.Errorf("lines %q", got)
	}

	c.do("POST", "/auth/logout", nil, nil)
	done := make(chan struct{})
	go func() { _, _ = io.Copy(io.Discard, r); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("log stream still open after logout")
	}
}

func TestContainerLogsLimit(t *testing.T) {
	c := newClient(t, newTestServerDocker(t, "", false, fakeDocker(t)))
	c.do("POST", "/auth/setup", admin, nil)
	v, _ := testServers.Load(c.srv.URL)
	s := v.(*Server)
	s.logStreams.Store(maxLogStreams - 1)
	if res, _ := openLogs(t, c, "/containers/logs?name=web&name=api"); res.StatusCode != 429 {
		t.Errorf("two logs with one slot left = %d, want 429", res.StatusCode)
	}
	if res, _ := openLogs(t, c, "/containers/logs?name=web"); res.StatusCode != 200 {
		t.Errorf("one log with one slot left = %d, want 200 (a refused request must give its slots back)", res.StatusCode)
	}
	if res, _ := openLogs(t, c, "/containers/logs?name=web"); res.StatusCode != 429 {
		t.Errorf("log over the limit = %d, want 429", res.StatusCode)
	}
}

// Several containers share one stream; one that is missing or stops does not end it.
func TestContainerLogsMerged(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.Split(r.URL.Path, "/")[2]
		switch {
		case name == "gone":
			http.NotFound(w, r)
		case strings.HasSuffix(r.URL.Path, "/json"):
			_, _ = fmt.Fprintf(w, `{"Name":"/%s","State":{"Status":"exited"},"Config":{"Tty":true}}`, name)
		default:
			_, _ = fmt.Fprintf(w, "2026-12-22T10:00:00Z from %s\n", name)
		}
	}))
	t.Cleanup(srv.Close)
	dc, _ := docker.New("tcp://" + strings.TrimPrefix(srv.URL, "http://"))
	c := newClient(t, newTestServerDocker(t, "", false, dc))
	c.do("POST", "/auth/setup", admin, nil)
	res, r := openLogs(t, c, "/containers/logs?name=web&name=gone&name=db")
	body, err := io.ReadAll(r)
	if err != nil || res.StatusCode != 200 {
		t.Fatal(res.StatusCode, err)
	}
	s := string(body)
	for _, want := range []string{
		`{"container":"web","stream":"","text":"from web"`, `{"container":"db","stream":"","text":"from db"`,
		"event: ended\ndata: {\"container\":\"web\"}", "event: ended\ndata: {\"container\":\"db\"}", "event: ended\ndata: {\"container\":\"gone\"}",
	} {
		if strings.Count(s, want) != 1 {
			t.Errorf("want once: %s", want)
		}
	}
	if !strings.HasSuffix(s, "event: end\ndata: {}\n\n") {
		t.Errorf("no final end:\n%s", s)
	}
}

// A proxy that drops an idle log request must not end the stream while the container runs:
// the server reopens it from after the last line, and ends it once the container stops.
func TestContainerLogsReopen(t *testing.T) {
	var calls atomic.Int32
	running := atomic.Bool{}
	running.Store(true)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/containers/web/json":
			st := "running"
			if !running.Load() {
				st = "exited"
			}
			_, _ = fmt.Fprintf(w, `{"Name":"/web","State":{"Status":%q},"Config":{"Tty":true}}`, st)
		case "/containers/web/logs":
			switch calls.Add(1) {
			case 1:
				_, _ = fmt.Fprint(w, "2026-12-22T10:00:00.5Z first\n") // then the "proxy" closes it
			case 2:
				if r.URL.Query().Get("since") != "1797933600.500000001" || r.URL.Query().Get("tail") != "0" {
					t.Errorf("reopen query %s", r.URL.RawQuery)
				}
				_, _ = fmt.Fprint(w, "2026-12-22T10:00:05Z second\n")
				running.Store(false) // the container stops; this stream ends too
			default:
				t.Error("reopened after the container stopped")
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	dc, _ := docker.New("tcp://" + strings.TrimPrefix(srv.URL, "http://"))
	c := newClient(t, newTestServerDocker(t, "", false, dc))
	c.do("POST", "/auth/setup", admin, nil)
	_, r := openLogs(t, c, "/containers/logs?name=web")
	body, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	s := string(body)
	if !strings.Contains(s, `"first"`) || !strings.Contains(s, `"second"`) || !strings.HasSuffix(s, "event: end\ndata: {}\n\n") {
		t.Errorf("stream:\n%s", s)
	}
}

// A busy container writes while Noct asks for its log, so the last of the tail lines can be
// newer than the request. The range is still cut.
func TestContainerLogsCutBusy(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/json") {
			time.Sleep(3 * time.Millisecond)
			_, _ = fmt.Fprint(w, `{"Name":"/web","State":{"Status":"exited"},"Config":{"Tty":true}}`)
			return
		}
		w.(http.Flusher).Flush() // Docker answers before it reads the log
		time.Sleep(3 * time.Millisecond)
		for i := range 5 {
			_, _ = fmt.Fprintf(w, "%s line %d\n", time.Now().Add(time.Duration(i-4)*time.Millisecond).UTC().Format(time.RFC3339Nano), i)
		}
	}))
	t.Cleanup(srv.Close)
	dc, _ := docker.New("tcp://" + strings.TrimPrefix(srv.URL, "http://"))
	c := newClient(t, newTestServerDocker(t, "", false, dc))
	c.do("POST", "/auth/setup", admin, nil)
	_, r := openLogs(t, c, "/containers/logs?name=web&tail=5&since=1h")
	body, err := io.ReadAll(r)
	if err != nil || strings.Count(string(body), "event: cut") != 1 {
		t.Errorf("want one cut event, err %v:\n%s", err, body)
	}
}

// since goes to Docker as a time, only when asked for, and nothing off the list gets there.
func TestContainerLogsSince(t *testing.T) {
	var got atomic.Pointer[url.Values]
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/json") {
			_, _ = fmt.Fprintf(w, `{"Name":"/%s","State":{"Status":"exited"},"Config":{"Tty":true}}`, strings.Split(r.URL.Path, "/")[2])
			return
		}
		q := r.URL.Query()
		got.Store(&q)
		for i := range 3 { // as after a cut to tail=3; the last line is newer than the request
			_, _ = fmt.Fprintf(w, "%s line %d\n", time.Now().Add(time.Duration(i-2)*time.Minute+30*time.Second).UTC().Format(time.RFC3339Nano), i)
		}
	}))
	t.Cleanup(srv.Close)
	dc, _ := docker.New("tcp://" + strings.TrimPrefix(srv.URL, "http://"))
	c := newClient(t, newTestServerDocker(t, "", false, dc))
	c.do("POST", "/auth/setup", admin, nil)
	read := func(query string) string {
		t.Helper()
		res, r := openLogs(t, c, "/containers/logs?name=web"+query)
		body, err := io.ReadAll(r)
		if err != nil || res.StatusCode != 200 {
			t.Fatalf("%s = %d %v", query, res.StatusCode, err)
		}
		return string(body)
	}

	if s := read("&tail=2"); got.Load().Has("since") || strings.Contains(s, "event: cut") {
		t.Errorf("without since: Docker query %v, stream:\n%s", got.Load(), s)
	}
	for v, d := range map[string]time.Duration{"15m": 15 * time.Minute, "1h": time.Hour, "6h": 6 * time.Hour, "24h": 24 * time.Hour} {
		read("&tail=7&since=" + v)
		sec, err := strconv.ParseFloat(got.Load().Get("since"), 64)
		if ago := time.Since(time.UnixMicro(int64(sec * 1e6))); err != nil || (ago-d).Abs() > 5*time.Second {
			t.Errorf("since=%s: Docker got %q, %s ago", v, got.Load().Get("since"), ago)
		}
		if got.Load().Get("tail") != "7" {
			t.Errorf("since=%s: tail %q, want 7", v, got.Load().Get("tail"))
		}
	}
	// Two of the three lines are from before the request.
	if s := read("&tail=2&since=1h"); strings.Count(s, "event: cut\ndata: {\"container\":\"web\"}\n\n") != 1 {
		t.Errorf("range that fills tail: want one cut event:\n%s", s)
	}
	if s := read("&tail=3&since=1h"); strings.Contains(s, "event: cut") {
		t.Errorf("range below tail: want no cut event:\n%s", s)
	}

	got.Store(nil)
	for _, bad := range []string{"2h", "1H", "60m", "-1h", "1797933600", "", "1h%26follow%3D0", "1h&since=bogus", "1h&since=1h"} {
		if res, _ := openLogs(t, c, "/containers/logs?name=web&since="+bad); res.StatusCode != 422 {
			t.Errorf("since=%q = %d, want 422", bad, res.StatusCode)
		}
	}
	if got.Load() != nil {
		t.Errorf("a rejected since reached Docker: %v", got.Load())
	}
}
