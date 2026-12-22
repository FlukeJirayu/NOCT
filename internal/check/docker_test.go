package check

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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
