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
	check := func(name string) Result {
		return d.Check(context.Background(), DockerConfig{Container: name}, time.Second)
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
	if r := (&Docker{}).Check(context.Background(), DockerConfig{Container: "x"}, time.Second); r.OK || !strings.Contains(r.Message, "DOCKER_HOST") {
		t.Errorf("unconfigured: %q", r.Message)
	}
	if c, err := Decode("docker", `{"container":"web"}`); err != nil || c.Target() != "container web" {
		t.Errorf("decode/target = %q %v", c.Target(), err)
	}
}
