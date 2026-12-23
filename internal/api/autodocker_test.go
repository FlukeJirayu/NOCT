package api

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/docker"
)

type fakeList struct {
	mu   sync.Mutex
	list []map[string]any
}

func (f *fakeList) set(cs ...map[string]any) { f.mu.Lock(); f.list = cs; f.mu.Unlock() }

// start is when every container of ctr started.
var start = time.Now().Truncate(time.Second)

func ctr(name, state string, labels map[string]string) map[string]any {
	return map[string]any{"Names": []string{"/" + name}, "Image": "img", "State": state, "Status": state, "Labels": labels, "started": start}
}

// newWatch is a server whose Docker answers with f's list, and its watcher.
func newWatch(t *testing.T, f *fakeList, byProject bool) (*client, *containerWatch) {
	t.Helper()
	eng := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.URL.Path == "/containers/json" {
			_ = json.NewEncoder(w).Encode(f.list)
			return
		}
		name := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/containers"), "/json")
		for _, c := range f.list {
			if c["Names"].([]string)[0] == name {
				_ = json.NewEncoder(w).Encode(map[string]any{"Name": name, "State": map[string]any{"Status": c["State"], "StartedAt": c["started"]}})
				return
			}
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(eng.Close)
	dc, _ := docker.New("tcp://" + strings.TrimPrefix(eng.URL, "http://"))
	srv := newTestServerDocker(t, "", false, dc)
	c := newClient(t, srv)
	c.do("POST", "/auth/setup", admin, nil)
	v, _ := testServers.Load(srv.URL)
	s := v.(*Server)
	w := &containerWatch{s: s, byProject: byProject}
	return c, w
}

func TestAutoMonitor(t *testing.T) {
	f := &fakeList{}
	c, w := newWatch(t, f, false)
	ctx := context.Background()
	now := start
	poll := func() {
		t.Helper()
		if err := w.poll(ctx, now); err != nil {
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
	if res := c.do("POST", "/monitors", map[string]any{"name": "my web", "type": "docker", "docker": map[string][]string{"containers": {"mine"}}}, nil); res.StatusCode != 201 {
		t.Fatal(res.StatusCode)
	}
	f.set(ctr("old", "running", nil), ctr("new", "running", nil), ctr("job", "running", nil),
		ctr("mine", "running", nil), ctr("quiet", "running", map[string]string{OptOutLabel: "false"}), ctr("later", "created", nil))
	for range 10 { // minutes 0 to 9
		poll()
		now = now.Add(time.Minute)
	}
	if n := names(); len(n) != 1 {
		t.Fatalf("monitors before 10 minutes of running: %v; one-off jobs would get monitors", n)
	}
	restarted := ctr("later", "running", nil)
	restarted["started"] = now
	f.set(ctr("old", "running", nil), ctr("new", "running", nil), ctr("job", "exited", nil),
		ctr("mine", "running", nil), ctr("quiet", "running", map[string]string{OptOutLabel: "false"}), restarted)
	poll()
	n := names()
	if !n["new"] || n["job"] || n["quiet"] || n["old"] || n["mine"] || n["later"] || len(n) != 2 {
		t.Fatalf("after 10 minutes: %v, want my web + new", n)
	}
	now = now.Add(minUptime)
	poll()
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

// groups maps each monitor's name to its containers.
func groups(t *testing.T, c *client) map[string]string {
	t.Helper()
	var list struct{ Items []MonitorSummary }
	c.do("GET", "/monitors", nil, &list)
	out := map[string]string{}
	for _, m := range list.Items {
		out[m.Name] = m.Target
	}
	return out
}

func TestAutoMonitorGroups(t *testing.T) {
	in := func(p string) map[string]string { return map[string]string{"com.docker.compose.project": p} }
	for _, byProject := range []bool{false, true} {
		f := &fakeList{}
		c, w := newWatch(t, f, byProject)
		poll := func() {
			t.Helper()
			if err := w.poll(context.Background(), start.Add(minUptime)); err != nil {
				t.Fatal(err)
			}
		}
		old := []map[string]any{ctr("shop-web", "running", in("shop")), ctr("shop-db", "running", in("shop")), ctr("blog-web", "running", in("blog"))}
		f.set(old...)
		poll()
		for name, cs := range map[string][]string{"my shop": {"shop-web", "shop-db"}, "mixed": {"blog-web", "shop-db"}} {
			if res := c.do("POST", "/monitors", map[string]any{"name": name, "type": "docker", "intervalSeconds": 120, "docker": map[string]any{"containers": cs}}, nil); res.StatusCode != 201 {
				t.Fatal(res.StatusCode)
			}
		}
		f.set(append(old, ctr("shop-worker", "running", in("shop")), ctr("blog-db", "running", in("blog")),
			ctr("new-a", "running", in("new")), ctr("new-b", "running", in("new")), ctr("solo", "running", nil))...)
		poll()
		poll()
		want := map[string]string{
			"my shop": "container shop-web, shop-db, shop-worker", // joins the project's group
			"mixed":   "container blog-web, shop-db",              // spans projects: left alone
			"solo":    "container solo",
		}
		if byProject {
			want["blog"], want["new"] = "container blog-db", "container new-a, new-b"
		} else {
			want["blog-db"], want["new-a"], want["new-b"] = "container blog-db", "container new-a", "container new-b"
		}
		if got := groups(t, c); !maps.Equal(got, want) {
			t.Errorf("byProject=%v:\n got %v\nwant %v", byProject, got, want)
		}
		var list struct{ Items []MonitorSummary }
		c.do("GET", "/monitors", nil, &list)
		for _, x := range list.Items {
			var m Monitor
			if c.do("GET", "/monitors/"+itoa(x.Id), nil, &m); x.Name == "my shop" && m.IntervalSeconds != 120 {
				t.Errorf("joining a group changed its interval to %d", m.IntervalSeconds)
			}
		}
	}
}
