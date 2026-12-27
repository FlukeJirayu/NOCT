package api

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/docker"
)

type fakeList struct {
	mu     sync.Mutex
	list   []map[string]any
	hidden string // exists, but the list does not show it
	broken bool   // every request fails
}

func (f *fakeList) set(cs ...map[string]any) { f.mu.Lock(); f.list = cs; f.mu.Unlock() }

func (f *fakeList) breakDocker(b bool) { f.mu.Lock(); f.broken = b; f.mu.Unlock() }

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
		if f.broken {
			http.Error(w, "down", http.StatusInternalServerError)
			return
		}
		if r.URL.Path == "/containers/json" {
			_ = json.NewEncoder(w).Encode(f.list)
			return
		}
		name := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/containers"), "/json")
		for _, c := range append(f.list, ctr(f.hidden, "running", nil)) {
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
	s.AutoMonitorDefault = DockerAutoMonitorContainer
	if byProject {
		s.AutoMonitorDefault = DockerAutoMonitorProject
	}
	w := &containerWatch{s: s, timeout: pollTimeout, missing: map[string]time.Time{}}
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

// Only auto-created monitors nobody edited go, and only once Docker has said for goneAfter
// that the container does not exist.
func TestAutoMonitorGone(t *testing.T) {
	f := &fakeList{}
	c, w := newWatch(t, f, false)
	now := start
	poll := func(after time.Duration) {
		t.Helper()
		now = now.Add(after)
		if err := w.poll(context.Background(), now); err != nil {
			t.Fatal(err)
		}
	}
	want := func(step string, names ...string) {
		t.Helper()
		got := slices.Sorted(maps.Keys(groups(t, c)))
		if !slices.Equal(got, names) {
			t.Fatalf("%s: monitors %v, want %v", step, got, names)
		}
	}
	poll(0) // first run, no containers yet
	if res := c.do("POST", "/monitors", map[string]any{"name": "mine", "type": "docker", "tags": []string{"docker", "auto"}, "docker": map[string]any{"containers": []string{"mine"}}}, nil); res.StatusCode != 201 {
		t.Fatal(res.StatusCode)
	}
	f.set(ctr("ci-job-1", "running", nil), ctr("edited", "running", nil), ctr("linked", "running", nil), ctr("mine", "running", nil), ctr("web", "running", nil))
	poll(minUptime)
	want("created", "ci-job-1", "edited", "linked", "mine", "web")

	var list struct{ Items []MonitorSummary }
	c.do("GET", "/monitors", nil, &list)
	for _, m := range list.Items {
		if m.Name == "ci-job-1" { // a pin does not keep a monitor whose container is gone
			c.do("PUT", "/monitors/"+itoa(m.Id)+"/pin", nil, nil)
		}
		if m.Name == "edited" {
			if res := c.do("PUT", "/monitors/"+itoa(m.Id), map[string]any{"name": "edited", "type": "docker", "docker": map[string]any{"containers": []string{"edited"}}}, nil); res.StatusCode != 200 {
				t.Fatal(res.StatusCode)
			}
		}
	}

	stopped := ctr("web", "exited", nil)
	f.set(stopped)
	f.mu.Lock()
	f.hidden = "linked"
	f.mu.Unlock()
	poll(time.Minute)
	poll(goneAfter - time.Second)
	want("before the grace period ends", "ci-job-1", "edited", "linked", "mine", "web")

	// Back for one poll: the grace period starts over.
	f.set(stopped, ctr("ci-job-1", "running", nil))
	poll(time.Second)
	f.set(stopped)
	poll(time.Minute)

	// Docker unreachable: nothing goes, and the time without answers does not count.
	f.breakDocker(true)
	for range 2 { // the monitors stay younger than establishedAge
		now = now.Add(goneAfter)
		if err := w.poll(context.Background(), now); err == nil {
			t.Fatal("poll succeeded with Docker down")
		}
	}
	want("Docker unreachable", "ci-job-1", "edited", "linked", "mine", "web")
	f.breakDocker(false)
	poll(time.Minute)
	want("Docker back", "ci-job-1", "edited", "linked", "mine", "web")

	poll(goneAfter)
	want("gone", "edited", "linked", "mine", "web")

	// The name is forgotten: a container that returns is monitored again.
	f.set(stopped, ctr("ci-job-1", "running", nil))
	poll(time.Minute)
	want("returned", "ci-job-1", "edited", "linked", "mine", "web")
	for _, m := range c.list() {
		if m.Pinned {
			t.Errorf("%s is pinned, want a new monitor without the old pin", m.Name)
		}
	}
}

// A group the auto-monitor started loses the containers that are gone, and goes with the
// last one. A group the user made loses only containers the auto-monitor added.
func TestAutoMonitorGoneGroup(t *testing.T) {
	in := func(name, p string) map[string]any {
		return ctr(name, "running", map[string]string{"com.docker.compose.project": p})
	}
	f := &fakeList{}
	c, w := newWatch(t, f, true)
	now := start
	poll := func(after time.Duration) {
		t.Helper()
		now = now.Add(after)
		if err := w.poll(context.Background(), now); err != nil {
			t.Fatal(err)
		}
	}
	want := func(step string, want map[string]string) {
		t.Helper()
		if got := groups(t, c); !maps.Equal(got, want) {
			t.Fatalf("%s:\n got %v\nwant %v", step, got, want)
		}
	}
	poll(0)
	if res := c.do("POST", "/monitors", map[string]any{"name": "my blog", "type": "docker", "docker": map[string]any{"containers": []string{"blog-web", "blog-db"}}}, nil); res.StatusCode != 201 {
		t.Fatal(res.StatusCode)
	}
	f.set(in("shop-web", "shop"), in("shop-db", "shop"), in("shop-job", "shop"), in("blog-web", "blog"), in("blog-job", "blog"))
	poll(minUptime)
	want("started", map[string]string{"my blog": "container blog-web, blog-db, blog-job", "shop": "container shop-web, shop-db, shop-job"})

	f.set(in("shop-web", "shop"), in("shop-db", "shop"))
	poll(0)
	poll(goneAfter)
	want("one gone", map[string]string{"my blog": "container blog-web, blog-db", "shop": "container shop-web, shop-db"})

	f.set()
	poll(0)
	poll(goneAfter)
	want("all gone", map[string]string{"my blog": "container blog-web, blog-db"})
}

// A monitor older than establishedAge outlives a maintenance window; it goes only after
// goneAfterLong without its container.
func TestAutoMonitorGoneEstablished(t *testing.T) {
	in := func(name string) map[string]any {
		return ctr(name, "running", map[string]string{"com.docker.compose.project": "shop"})
	}
	f := &fakeList{}
	c, w := newWatch(t, f, true)
	now := start
	poll := func(after time.Duration) {
		t.Helper()
		now = now.Add(after)
		if err := w.poll(context.Background(), now); err != nil {
			t.Fatal(err)
		}
	}
	want := func(step string, want map[string]string) {
		t.Helper()
		if got := groups(t, c); !maps.Equal(got, want) {
			t.Fatalf("%s:\n got %v\nwant %v", step, got, want)
		}
	}
	all := map[string]string{"web": "container web", "shop": "container shop-web, shop-db"}
	poll(0)
	f.set(ctr("web", "running", nil), in("shop-web"), in("shop-db"))
	poll(minUptime)
	want("created", all)
	poll(2 * time.Hour)

	f.set(in("shop-web"))
	poll(0)
	poll(30 * time.Minute)
	want("absent 30 minutes", all)
	poll(90 * time.Minute)
	want("absent 2 hours", all)

	// Back for one poll: the wait starts over.
	f.set(ctr("web", "running", nil), in("shop-web"), in("shop-db"))
	poll(time.Minute)
	f.set(in("shop-web"))
	poll(time.Minute)
	poll(goneAfterLong - time.Second)
	want("absent just under 24 hours since it came back", all)
	poll(2 * time.Second)
	want("absent just over 24 hours", map[string]string{"shop": "container shop-web"})
}

// A user's edit that lands while the watcher is adding a container to the group survives,
// and a container the user then keeps in a PUT stays when it is gone.
func TestAutoMonitorJoinKeepsEdit(t *testing.T) {
	labels := map[string]string{"com.docker.compose.project": "shop"}
	f := &fakeList{}
	c, w := newWatch(t, f, false)
	poll := func(now time.Time) {
		t.Helper()
		if err := w.poll(context.Background(), now); err != nil {
			t.Fatal(err)
		}
	}
	poll(start)
	body := map[string]any{"name": "my shop", "type": "docker", "docker": map[string]any{"containers": []string{"shop-web", "shop-db"}}}
	var m Monitor
	if res := c.do("POST", "/monitors", body, &m); res.StatusCode != 201 {
		t.Fatal(res.StatusCode)
	}
	f.set(ctr("shop-web", "running", labels), ctr("shop-job", "running", labels))

	w.s.editMu.Lock() // a PUT is in progress
	done := make(chan error)
	go func() { done <- w.poll(context.Background(), start.Add(minUptime)) }()
	time.Sleep(100 * time.Millisecond) // the watcher gets as far as it can
	in := MonitorInput{Name: "renamed", Type: Docker, Docker: &DockerConfig{Containers: []string{"shop-web", "shop-db"}}, IntervalSeconds: new(120), TimeoutSeconds: new(10)}
	_, err := w.s.updateMonitor(context.Background(), UpdateMonitorRequestObject{MonitorId: m.Id, Body: &in}, nil)
	w.s.editMu.Unlock()
	if err := errors.Join(err, <-done); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"renamed": "container shop-web, shop-db, shop-job"}
	if got := groups(t, c); !maps.Equal(got, want) {
		t.Fatalf("after the join: %v, want %v", got, want)
	}

	body["name"], body["docker"] = "renamed", map[string]any{"containers": []string{"shop-web", "shop-db", "shop-job"}}
	if res := c.do("PUT", "/monitors/"+itoa(m.Id), body, nil); res.StatusCode != 200 {
		t.Fatal(res.StatusCode)
	}
	f.set(ctr("shop-web", "running", labels))
	poll(start.Add(minUptime))
	poll(start.Add(minUptime + goneAfter))
	if got := groups(t, c); !maps.Equal(got, want) {
		t.Errorf("after the user's PUT: %v, want %v", got, want)
	}
}

// A Docker proxy that accepts the request but never answers must not hang the watcher.
func TestAutoMonitorPollTimeout(t *testing.T) {
	stop := make(chan struct{})
	eng := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-stop }))
	defer eng.Close()
	defer close(stop)
	dc, _ := docker.New("tcp://" + strings.TrimPrefix(eng.URL, "http://"))
	v, _ := testServers.Load(newTestServerDocker(t, "", false, dc).URL)
	v.(*Server).AutoMonitorDefault = DockerAutoMonitorContainer
	w := &containerWatch{s: v.(*Server), timeout: 50 * time.Millisecond}
	done := make(chan error, 1)
	go func() { done <- w.poll(context.Background(), start) }()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("poll error %v, want deadline exceeded", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("poll still waiting for Docker")
	}
}

// The setting turns the watcher on and off, and turning it on gives nothing to the
// containers of that moment, also when Noct restarts before the next poll.
func TestAutoMonitorSetting(t *testing.T) {
	in := func(p string) map[string]string { return map[string]string{"com.docker.compose.project": p} }
	f := &fakeList{}
	c, w := newWatch(t, f, false)
	now := start.Add(minUptime)
	poll := func() {
		t.Helper()
		if err := w.poll(context.Background(), now); err != nil {
			t.Fatal(err)
		}
	}
	set := func(mode string) {
		t.Helper()
		var s Settings
		if res := c.do("PUT", "/settings", map[string]any{"dockerAutoMonitor": mode}, &s); res.StatusCode != 200 || string(s.DockerAutoMonitor) != mode || !s.DockerConfigured {
			t.Fatalf("PUT %s = %d %+v", mode, res.StatusCode, s)
		}
	}
	check := func(when string, want map[string]string) {
		t.Helper()
		if got := groups(t, c); !maps.Equal(got, want) {
			t.Errorf("%s:\n got %v\nwant %v", when, got, want)
		}
	}
	var s Settings
	if c.do("GET", "/settings", nil, &s); s.DockerAutoMonitor != DockerAutoMonitorContainer {
		t.Errorf("without a stored setting = %s, want the mode of DOCKER_AUTO_MONITOR", s.DockerAutoMonitor)
	}

	f.set(ctr("old", "running", nil))
	poll()
	set("off")
	f.set(ctr("old", "running", nil), ctr("while-off", "running", nil))
	poll()
	check("off", map[string]string{})

	set("container")
	w = &containerWatch{s: w.s, timeout: pollTimeout, missing: map[string]time.Time{}} // a restart
	f.breakDocker(true)
	if err := w.poll(context.Background(), now); err == nil {
		t.Error("a poll without Docker reported no error")
	}
	f.breakDocker(false)
	poll()
	poll()
	check("turned on", map[string]string{})

	f.set(ctr("old", "running", nil), ctr("while-off", "running", nil), ctr("later", "running", nil))
	poll()
	check("a container after turning on", map[string]string{"later": "container later"})

	// The mode is read at every poll.
	set("project")
	f.set(ctr("old", "running", nil), ctr("while-off", "running", nil), ctr("later", "running", nil), ctr("shop-web", "running", in("shop")))
	poll()
	set("container")
	f.set(ctr("old", "running", nil), ctr("while-off", "running", nil), ctr("later", "running", nil), ctr("shop-web", "running", in("shop")),
		ctr("shop-db", "running", in("shop")), ctr("blog-web", "running", in("blog")))
	poll()
	check("project, then container", map[string]string{
		"later":    "container later",
		"shop":     "container shop-web", // one container: not a group while the mode is container
		"shop-db":  "container shop-db",
		"blog-web": "container blog-web",
	})
	set("project")
	f.set(ctr("old", "running", nil), ctr("while-off", "running", nil), ctr("later", "running", nil), ctr("shop-web", "running", in("shop")),
		ctr("shop-db", "running", in("shop")), ctr("blog-web", "running", in("blog")), ctr("shop-worker", "running", in("shop")))
	poll()
	check("back to project", map[string]string{
		"later":    "container later",
		"shop":     "container shop-web, shop-worker", // the group this mode started takes the next one
		"shop-db":  "container shop-db",
		"blog-web": "container blog-web",
	})

	// A value that this version does not know never creates monitors.
	if err := c.store().SetAutoMonitorMode(t.Context(), "everything"); err != nil {
		t.Fatal(err)
	}
	f.set(ctr("unknown-mode", "running", nil))
	poll()
	if c.do("GET", "/settings", nil, &s); s.DockerAutoMonitor != DockerAutoMonitorOff || groups(t, c)["unknown-mode"] != "" {
		t.Errorf("unknown stored mode = %s %v, want off and no monitor", s.DockerAutoMonitor, groups(t, c))
	}
	if res := c.do("PUT", "/settings", map[string]any{"dockerAutoMonitor": "everything"}, nil); res.StatusCode != 422 {
		t.Errorf("PUT of an unknown mode = %d, want 422", res.StatusCode)
	}
}
