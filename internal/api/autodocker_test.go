package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/FlukeJirayu/NOCT/internal/docker"
)

type fakeList struct {
	mu   sync.Mutex
	list []map[string]any
}

func (f *fakeList) set(cs ...map[string]any) { f.mu.Lock(); f.list = cs; f.mu.Unlock() }

func ctr(name, state string, labels map[string]string) map[string]any {
	return map[string]any{"Names": []string{"/" + name}, "Image": "img", "State": state, "Status": state, "Labels": labels}
}

func TestAutoMonitor(t *testing.T) {
	f := &fakeList{}
	eng := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/containers/json" {
			http.NotFound(w, r) // checks of created monitors just fail; not under test here
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(f.list)
	}))
	t.Cleanup(eng.Close)
	dc, _ := docker.New("tcp://" + strings.TrimPrefix(eng.URL, "http://"))
	srv := newTestServerDocker(t, "", false, dc)
	c := newClient(t, srv)
	c.do("POST", "/auth/setup", admin, nil)
	v, _ := testServers.Load(srv.URL)
	s := v.(*Server)
	w := &containerWatch{s: s, pending: map[string]bool{}}
	ctx := context.Background()
	poll := func() {
		t.Helper()
		if err := w.poll(ctx); err != nil {
			t.Fatal(err)
		}
	}
	names := func() map[string]bool {
		t.Helper()
		var list struct{ Items []MonitorSummary }
		c.do("GET", "/monitors", nil, &list)
		out := map[string]bool{}
		for _, m := range list.Items {
			out[m.Name] = true
		}
		return out
	}

	// First run: existing containers are recorded, not monitored.
	f.set(ctr("old", "running", nil), ctr("stopped", "exited", nil))
	poll()
	poll()
	if n := names(); len(n) != 0 {
		t.Fatalf("monitors for pre-existing containers: %v", n)
	}

	// A user's own monitor for "mine" must not be duplicated.
	if res := c.do("POST", "/monitors", map[string]any{"name": "my web", "type": "docker", "docker": map[string]string{"container": "mine"}}, nil); res.StatusCode != 201 {
		t.Fatal(res.StatusCode)
	}
	f.set(ctr("old", "running", nil), ctr("new", "running", nil), ctr("job", "running", nil),
		ctr("mine", "running", nil), ctr("quiet", "running", map[string]string{OptOutLabel: "false"}), ctr("later", "created", nil))
	poll()
	if n := names(); n["new"] {
		t.Fatal("monitor created after one poll; one-off jobs would get monitors")
	}
	f.set(ctr("old", "running", nil), ctr("new", "running", nil), ctr("job", "exited", nil),
		ctr("mine", "running", nil), ctr("quiet", "running", map[string]string{OptOutLabel: "false"}), ctr("later", "running", nil))
	poll()
	n := names()
	if !n["new"] || n["job"] || n["quiet"] || n["old"] || n["mine"] || n["later"] || len(n) != 2 {
		t.Fatalf("after second poll: %v, want my web + new", n)
	}
	poll() // "later" has now run at two polls
	if n := names(); !n["later"] || len(n) != 3 {
		t.Fatalf("later: %v", n)
	}

	// Deleting an auto-created monitor does not bring it back.
	var list struct{ Items []MonitorSummary }
	c.do("GET", "/monitors", nil, &list)
	for _, m := range list.Items {
		if m.Name == "new" {
			c.do("DELETE", "/monitors/"+itoa(m.Id), nil, nil)
		}
	}
	poll()
	poll()
	if n := names(); n["new"] {
		t.Error("deleted auto monitor came back")
	}
	var m Monitor
	for _, x := range list.Items {
		if x.Name == "later" {
			c.do("GET", "/monitors/"+itoa(x.Id), nil, &m)
		}
	}
	if m.IntervalSeconds != 60 || m.TimeoutSeconds != 10 || m.Retries != 1 || len(m.Tags) != 2 {
		t.Errorf("auto monitor settings %+v", m)
	}
}
