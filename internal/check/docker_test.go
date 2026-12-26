package check

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/docker"
)

func TestDockerCheck(t *testing.T) {
	state := map[string]string{
		"ok":      `{"RestartCount":0,"State":{"Status":"running"}}`,
		"healthy": `{"RestartCount":0,"State":{"Status":"running","Health":{"Status":"healthy"}}}`,
		"sick":    `{"RestartCount":0,"State":{"Status":"running","Health":{"Status":"unhealthy"}}}`,
		"booting": `{"RestartCount":0,"State":{"Status":"running","Health":{"Status":"starting"}}}`,
		"exited":  `{"RestartCount":0,"State":{"Status":"exited","ExitCode":137}}`,
		"paused":  `{"RestartCount":0,"State":{"Status":"paused"}}`,
	}
	restarts := 1
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/containers/"), "/json")
		if name == "loop" {
			_, _ = fmt.Fprintf(w, `{"Name":"/loop","RestartCount":%d,"State":{"Status":"running"}}`, restarts)
			return
		}
		if s, ok := state[name]; ok {
			_, _ = fmt.Fprint(w, `{"Name":"/`+name+`",`+s[1:])
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	dc, _ := docker.New("tcp://" + strings.TrimPrefix(srv.URL, "http://"))
	d := &Docker{Client: dc}
	check := func(names ...string) Result {
		return d.Check(context.Background(), DockerConfig{Containers: names}, time.Second)
	}

	for name, want := range map[string]struct {
		ok  bool
		msg string
	}{
		"ok":      {true, "running"},
		"healthy": {true, "running (healthy)"},
		"sick":    {false, "running but unhealthy"},
		"booting": {false, "running, health check starting"},
		"exited":  {false, "exited with code 137"},
		"paused":  {false, "paused"},
		"gone":    {false, "container not found"},
	} {
		if r := check(name); r.OK != want.ok || r.Message != want.msg {
			t.Errorf("%s: %v %q, want %v %q", name, r.OK, r.Message, want.ok, want.msg)
		}
	}
	if r := check("loop"); !r.OK {
		t.Errorf("first look at a container with old restarts failed: %q", r.Message)
	}
	restarts = 2
	if r := check("loop"); r.OK || !strings.Contains(r.Message, "restarted") {
		t.Errorf("restart between checks: %v %q", r.OK, r.Message)
	}
	if r := check("loop"); !r.OK {
		t.Errorf("no restart since last check: %q", r.Message)
	}

	// Groups: up only when every container is, and the message names each failure.
	if r := check("ok", "healthy"); !r.OK || r.Message != "all 2 containers running" {
		t.Errorf("healthy group: %v %q", r.OK, r.Message)
	}
	if r := check("exited", "ok", "gone"); r.OK || r.Message != "2 of 3 down: exited: exited with code 137; gone: container not found" {
		t.Errorf("group with failures: %v %q", r.OK, r.Message)
	}
	if r := check("g1", "g2", "g3", "g4", "g5", "g6", "g7"); !strings.HasSuffix(r.Message, "; and 2 more") {
		t.Errorf("long failure list: %q", r.Message)
	}
	// A container in a group and in its own monitor: both see the restart.
	check("loop", "ok")
	restarts = 3
	if a, b := check("loop"), check("loop", "ok"); a.OK || b.OK {
		t.Errorf("restart seen by single=%v group=%v, want both down", !a.OK, !b.OK)
	}
	if r := (&Docker{}).Check(context.Background(), DockerConfig{Containers: []string{"x"}}, time.Second); r.OK || !strings.Contains(r.Message, "DOCKER_HOST") {
		t.Errorf("unconfigured: %q", r.Message)
	}
	if c, err := Decode("docker", `{"containers":["web","db"]}`); err != nil || c.Target() != "container web, db" {
		t.Errorf("decode/target = %q %v", c.Target(), err)
	}
}

// silence is a status for which the server closes the connection instead of answering.
const silence = 0

// Silence of Docker is no HTTP answer or a gateway status. Every other answer is judged.
func TestDockerSilence(t *testing.T) {
	exited := `{"Name":"/web","State":{"Status":"exited","ExitCode":1}}`
	for _, tc := range []struct {
		inspect int
		body    string
		want    DockerAPI
		msg     string
	}{
		{404, "", DockerAnswered, "container not found"},
		{200, exited, DockerAnswered, "exited with code 1"},
		{500, "", DockerAnswered, "docker answered HTTP 500"},
		{403, "", DockerAnswered, "docker answered HTTP 403"},
		{200, "<html>", DockerAnswered, "invalid character '<' looking for beginning of value"},
		{502, "", DockerSilent, "Docker does not answer about web: docker answered HTTP 502"},
		{503, "", DockerSilent, "Docker does not answer about web: docker answered HTTP 503"},
		{504, "", DockerSilent, "Docker does not answer about web: docker answered HTTP 504"},
		{silence, "", DockerSilent, "Docker does not answer about web: EOF"},
	} {
		t.Run(fmt.Sprint(tc.inspect), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if tc.inspect == silence {
					panic(http.ErrAbortHandler)
				}
				w.WriteHeader(tc.inspect)
				_, _ = fmt.Fprint(w, tc.body)
			}))
			defer srv.Close()
			dc, _ := docker.New("tcp://" + strings.TrimPrefix(srv.URL, "http://"))
			r := (&Docker{Client: dc}).Check(context.Background(), DockerConfig{Containers: []string{"web"}}, time.Second)
			if r.OK || r.Docker != tc.want || r.Message != tc.msg {
				t.Errorf("ok %v, docker %d, %q; want docker %d, %q", r.OK, r.Docker, r.Message, tc.want, tc.msg)
			}
		})
	}
	if r := (&Docker{}).Check(context.Background(), DockerConfig{Containers: []string{"web"}}, time.Second); r.Docker != 0 {
		t.Errorf("without DOCKER_HOST: docker %d, want 0", r.Docker)
	}
}

// What Docker said about one container of a group counts, although it is silent about the next.
func TestDockerGroupHalfAnswered(t *testing.T) {
	for state, want := range map[string]Result{
		"exited":  {Message: "1 of 2 down: a: exited with code 0", Docker: DockerAnswered, DockerGap: true},
		"running": {Message: "Docker does not answer about b: docker answered HTTP 502", Docker: DockerPartly},
	} {
		dc, _ := docker.New("tcp://docker")
		dc.SetTransport(roundTrip(func(r *http.Request) (*http.Response, error) {
			res := httptest.NewRecorder()
			if r.URL.Path == "/containers/a/json" {
				_, _ = fmt.Fprintf(res, `{"Name":"/a","State":{"Status":%q}}`, state)
			} else {
				res.WriteHeader(502)
			}
			return res.Result(), nil
		}))
		before := time.Now()
		r := (&Docker{Client: dc}).Check(context.Background(), DockerConfig{Containers: []string{"a", "b"}}, time.Second)
		if r.OK || r.Message != want.Message || r.Docker != want.Docker {
			t.Errorf("a %s: docker %d, %q; want %d, %q", state, r.Docker, r.Message, want.Docker, want.Message)
		}
		// The runner has to know that b got no answer, and when the answer about a came.
		if r.DockerGap != want.DockerGap || r.DockerHeard.Before(before) || r.DockerHeard.After(time.Now()) {
			t.Errorf("a %s: gap %v, heard %v; want gap %v and the time of the answer about a", state, r.DockerGap, r.DockerHeard, want.DockerGap)
		}
	}
}

// An error of Docker about one container is an answer, and it fails the monitor. That Docker
// gave none about the other is said too.
func TestDockerGroupErrorAndSilence(t *testing.T) {
	dc, _ := docker.New("tcp://docker")
	dc.SetTransport(roundTrip(func(r *http.Request) (*http.Response, error) {
		res := httptest.NewRecorder()
		res.WriteHeader(map[bool]int{true: 500, false: 502}[r.URL.Path == "/containers/a/json"])
		return res.Result(), nil
	}))
	r := (&Docker{Client: dc}).Check(context.Background(), DockerConfig{Containers: []string{"a", "b"}}, time.Second)
	if r.OK || r.Docker != DockerAnswered || !r.DockerGap || r.DockerHeard.IsZero() {
		t.Errorf("ok %v, docker %d, gap %v, heard %v, %q; want an answer that fails, with a gap", r.OK, r.Docker, r.DockerGap, r.DockerHeard, r.Message)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// A check waits as long as its monitor allows, neither shorter nor longer, however long Docker
// was silent before. The question whether Docker is there has its own limit.
func TestDockerPatience(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var latency time.Duration
		dc, _ := docker.New("tcp://docker")
		dc.SetTransport(roundTrip(func(r *http.Request) (*http.Response, error) {
			select {
			case <-time.After(latency):
				res := httptest.NewRecorder()
				_, _ = fmt.Fprint(res, `{"Name":"/web","State":{"Status":"running"}}`)
				return res.Result(), nil
			case <-r.Context().Done():
				return nil, r.Context().Err()
			}
		}))
		d := &Docker{Client: dc}
		for _, tc := range []struct{ latency, timeout time.Duration }{
			{time.Hour, 10}, {time.Hour, 60}, {6, 10}, {59, 60}, {time.Hour, 10}, {4, 3}, {6, 10},
		} {
			timeout := tc.timeout * time.Second
			if latency = tc.latency; latency < time.Hour {
				latency *= time.Second
			}
			start := time.Now()
			r := d.Check(context.Background(), DockerConfig{Containers: []string{"web"}}, timeout)
			if took := time.Since(start); took != min(latency, timeout) || r.OK != (latency < timeout) {
				t.Errorf("answer after %v, timeout %v: %+v after %v", latency, timeout, r, took)
			}
			start = time.Now()
			ok := d.Answers(context.Background())
			if took := time.Since(start); took != min(latency, answerTimeout) || ok != (latency < answerTimeout) {
				t.Errorf("answer after %v: there %v after %v", latency, ok, took)
			}
		}
	})
}
