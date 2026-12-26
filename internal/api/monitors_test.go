package api

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// target is a fake site that counts hits and answers with the status in code.
type target struct {
	*httptest.Server
	hits atomic.Int32
	code atomic.Int32
}

func newTarget(t *testing.T) *target {
	tg := &target{}
	tg.code.Store(200)
	tg.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		tg.hits.Add(1)
		w.WriteHeader(int(tg.code.Load()))
	}))
	t.Cleanup(tg.Close)
	return tg
}

func loggedIn(t *testing.T) *client {
	c := newClient(t, newTestServer(t, "", false))
	if res := c.do("POST", "/auth/setup", admin, nil); res.StatusCode != 201 {
		t.Fatalf("setup = %d", res.StatusCode)
	}
	return c
}

// waitFor polls cond every 50ms for up to 5s.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

func (c *client) monitor(id int64) (Monitor, int) {
	c.t.Helper()
	req, _ := http.NewRequest("GET", c.srv.URL+"/api/v1/monitors/"+itoa(id), nil)
	res, err := c.c.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, _ := io.ReadAll(res.Body)
	var m Monitor
	if res.StatusCode == 200 {
		if err := json.Unmarshal(b, &m); err != nil {
			c.t.Fatal(err)
		}
	} else if res.StatusCode != 404 {
		c.t.Fatalf("GET monitor %d = %d %s", id, res.StatusCode, b)
	}
	return m, res.StatusCode
}

func itoa(id int64) string { return strconv.FormatInt(id, 10) }

func (c *client) list() []MonitorSummary {
	var l ListMonitors200JSONResponse
	c.do("GET", "/monitors", nil, &l)
	return l.Items
}

// Create, check, pause, resume, edit, delete.
func TestMonitorLifecycle(t *testing.T) {
	c := loggedIn(t)
	tg := newTarget(t)

	// Only name, type and url: every default comes back filled.
	var m Monitor
	res := c.do("POST", "/monitors", map[string]any{"name": "site", "type": "http", "http": map[string]any{"url": tg.URL}}, &m)
	if res.StatusCode != 201 || res.Header.Get("Location") != "/api/v1/monitors/"+itoa(m.Id) {
		t.Fatalf("create = %d Location %q", res.StatusCode, res.Header.Get("Location"))
	}
	h := m.Http
	if m.Status != Pending || m.IntervalSeconds != 60 || m.TimeoutSeconds != 10 || m.Retries != 1 || m.Tags == nil || m.NotificationIds == nil ||
		h == nil || val(h.Method) != GET || val(h.MaxRedirects) != 10 || len(val(h.AcceptedStatusCodes)) != 1 || h.Headers == nil || h.CertExpiryAlert == nil {
		t.Fatalf("created monitor missing defaults: %+v http %+v", m, h)
	}

	// First check runs at once; the writer commits within about a second.
	waitFor(t, "first beat", func() bool { m, _ = c.monitor(m.Id); return m.Status == Up })
	l := c.list()
	if len(l) != 1 || l[0].Target != tg.URL || len(l[0].Recent) != 1 || l[0].LastResponseMs == nil || l[0].Uptime24h == nil || *l[0].Uptime24h != 100 {
		t.Errorf("summary = %+v", l)
	}

	// Pause: no more checks, and the status stays paused.
	if res := c.do("POST", "/monitors/"+itoa(m.Id)+"/pause", nil, &m); res.StatusCode != 200 || m.Status != Paused {
		t.Fatalf("pause = %d %s", res.StatusCode, m.Status)
	}
	if res := c.do("POST", "/monitors/"+itoa(m.Id)+"/pause", nil, &m); res.StatusCode != 200 || m.Status != Paused {
		t.Errorf("second pause = %d %s, want a no-op", res.StatusCode, m.Status)
	}
	hits := tg.hits.Load()

	// Edit while paused keeps paused.
	tg.code.Store(503)
	body := map[string]any{"name": "site", "type": "http", "intervalSeconds": 30, "retries": 0, "http": map[string]any{"url": tg.URL}}
	if res := c.do("PUT", "/monitors/"+itoa(m.Id), body, &m); res.StatusCode != 200 || m.Status != Paused || m.IntervalSeconds != 30 {
		t.Fatalf("put while paused = %d %s %d", res.StatusCode, m.Status, m.IntervalSeconds)
	}
	time.Sleep(1500 * time.Millisecond)
	if tg.hits.Load() != hits {
		t.Errorf("paused monitor was checked")
	}

	// Resume: pending, checked at once, and the target now fails with retries 0.
	if res := c.do("POST", "/monitors/"+itoa(m.Id)+"/resume", nil, &m); res.StatusCode != 200 || m.Status != Pending {
		t.Fatalf("resume = %d %s", res.StatusCode, m.Status)
	}
	waitFor(t, "down after resume", func() bool { m, _ = c.monitor(m.Id); return m.Status == Down })

	// Renaming does not reset; changing a check setting does.
	body["name"] = "renamed"
	if res := c.do("PUT", "/monitors/"+itoa(m.Id), body, &m); res.StatusCode != 200 || m.Status != Down || m.Name != "renamed" {
		t.Errorf("rename = %d %s %q, want status kept", res.StatusCode, m.Status, m.Name)
	}
	tg.code.Store(200)
	body["timeoutSeconds"] = 5
	if res := c.do("PUT", "/monitors/"+itoa(m.Id), body, &m); res.StatusCode != 200 || m.Status != Pending {
		t.Errorf("check-setting change = %d %s, want pending", res.StatusCode, m.Status)
	}
	waitFor(t, "up after reset", func() bool { m, _ = c.monitor(m.Id); return m.Status == Up })

	// Delete: 404 afterwards and no further checks.
	if res := c.do("DELETE", "/monitors/"+itoa(m.Id), nil, nil); res.StatusCode != 204 {
		t.Fatalf("delete = %d", res.StatusCode)
	}
	if _, code := c.monitor(m.Id); code != 404 {
		t.Errorf("get after delete = %d", code)
	}
	if res := c.do("POST", "/monitors/"+itoa(m.Id)+"/pause", nil, nil); res.StatusCode != 404 {
		t.Errorf("pause after delete = %d", res.StatusCode)
	}
	if len(c.list()) != 0 {
		t.Error("deleted monitor still listed")
	}
}

func TestMonitorValidation(t *testing.T) {
	c := loggedIn(t)
	fields := func(body map[string]any) map[string]bool {
		var p Problem
		if res := c.do("POST", "/monitors", body, &p); res.StatusCode != 422 {
			t.Fatalf("%v = %d, want 422", body, res.StatusCode)
		}
		got := map[string]bool{}
		for _, e := range *p.Errors {
			got[e.Field] = true
		}
		return got
	}
	for _, tc := range []struct {
		body map[string]any
		want string
	}{
		{map[string]any{"name": "x", "type": "http"}, "http"},
		{map[string]any{"name": "x", "type": "http", "http": map[string]any{"url": "ftp://x"}}, "http.url"},
		{map[string]any{"name": "x", "type": "http", "http": map[string]any{"url": "https://http://x/"}}, "http.url"}, // pasted over the prefilled scheme
		{map[string]any{"name": "x", "type": "http", "http": map[string]any{"url": "http://x", "body": "a"}}, "http.body"},
		{map[string]any{"name": "x", "type": "http", "http": map[string]any{"url": "http://x", "acceptedStatusCodes": []string{"299-200"}}}, "http.acceptedStatusCodes.0"},
		{map[string]any{"name": "x", "type": "http", "intervalSeconds": 20, "timeoutSeconds": 20, "http": map[string]any{"url": "http://x"}}, "timeoutSeconds"},
		{map[string]any{"name": "x", "type": "http", "notificationIds": []int{7}, "http": map[string]any{"url": "http://x"}}, "notificationIds.0"},
		{map[string]any{"name": "x", "type": "http", "tcp": map[string]any{"host": "a", "port": 1}, "http": map[string]any{"url": "http://x"}}, "tcp"},
		{map[string]any{"name": "x", "type": "tcp"}, "tcp"},
		{map[string]any{"name": "x", "type": "tcp", "tcp": map[string]any{"host": "http://a", "port": 1}}, "tcp.host"},
		{map[string]any{"name": "x", "type": "ping", "ping": map[string]any{"host": "a/b"}}, "ping.host"},
		{map[string]any{"name": "x", "type": "dns", "dns": map[string]any{"host": "a.com", "recordType": "A", "resolver": "1.1.1.1"}}, "dns.resolver"},
		{map[string]any{"name": "x", "type": "push", "push": map[string]any{}, "http": map[string]any{"url": "http://x"}}, "http"},
		{map[string]any{"name": "", "type": "http", "http": map[string]any{"url": "http://x"}}, "name"}, // schema rule
	} {
		if got := fields(tc.body); !got[tc.want] {
			t.Errorf("%v: fields %v, want %q", tc.body, got, tc.want)
		}
	}

	var m Monitor
	c.do("POST", "/monitors", map[string]any{"name": "x", "type": "http", "http": map[string]any{"url": "http://127.0.0.1:1"}}, &m)
	var p Problem
	if res := c.do("PUT", "/monitors/"+itoa(m.Id), map[string]any{"name": "x", "type": "tcp", "tcp": map[string]any{"host": "a", "port": 1}}, &p); res.StatusCode != 422 {
		t.Errorf("type change = %d, want 422", res.StatusCode)
	}
	if res := c.do("PUT", "/monitors/999", map[string]any{"name": "x", "type": "http", "http": map[string]any{"url": "http://x"}}, nil); res.StatusCode != 404 {
		t.Errorf("put missing = %d, want 404", res.StatusCode)
	}
}

func TestMetricMonitor(t *testing.T) {
	c := loggedIn(t)
	exporter := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("gpu_temp{gpu=\"0\"} 70\ngpu_temp{gpu=\"1\"} 80\n"))
	}))
	defer exporter.Close()
	in := func(change map[string]any) map[string]any {
		cfg := map[string]any{"url": exporter.URL, "metric": "gpu_temp", "op": "gt", "threshold": 85}
		for k, v := range change {
			if v == "omit" {
				delete(cfg, k)
			} else {
				cfg[k] = v
			}
		}
		return map[string]any{"name": "gpu", "type": "metric", "retries": 0, "metric": cfg}
	}
	for _, tc := range []struct {
		change map[string]any
		field  string // start of the reported field
	}{
		{map[string]any{"url": "ftp://x"}, "metric.url"},
		{map[string]any{"url": "https://http://x/"}, "metric.url"},
		{map[string]any{"metric": "gpu-temp"}, "metric.metric"},
		{map[string]any{"metric": ""}, "metric.metric"},
		{map[string]any{"labels": map[string]any{"a:b": "0"}}, "metric.labels"},
		{map[string]any{"labels": map[string]any{"": ""}}, "metric.labels"},
		{map[string]any{"labels": map[string]any{strings.Repeat("a", 201): "0"}}, "metric.labels"},
		{map[string]any{"labels": map[string]any{"gpu": strings.Repeat("0", 501)}}, "metric.labels.gpu"},
		{map[string]any{"labels": map[string]any{"gpu": "0\n"}}, "metric.labels.gpu"},
		{map[string]any{"labels": map[string]any{"gpu": "\u0085"}}, "metric.labels.gpu"},
		{map[string]any{"aggregate": "p99"}, "metric.aggregate"},
		{map[string]any{"op": "ge"}, "metric.op"},
		{map[string]any{"threshold": "omit"}, "metric.threshold"},
		{map[string]any{"threshold": nil}, "metric.threshold"},
	} {
		var p Problem
		if res := c.do("POST", "/monitors", in(tc.change), &p); res.StatusCode != 422 || p.Errors == nil || len(*p.Errors) == 0 || !strings.HasPrefix((*p.Errors)[0].Field, tc.field) {
			t.Errorf("%v = %d %+v, want 422 for %s", tc.change, res.StatusCode, p.Errors, tc.field)
		}
	}
	wrong := in(nil)
	wrong["type"], wrong["push"] = "push", map[string]any{}
	if res := c.do("POST", "/monitors", wrong, nil); res.StatusCode != 422 {
		t.Errorf("metric config with type push = %d, want 422", res.StatusCode)
	}

	var m, put Monitor
	if res := c.do("POST", "/monitors", in(map[string]any{"threshold": 0}), &put); res.StatusCode != 201 || put.Metric.Threshold != 0 {
		t.Errorf("threshold 0 = %d, want 201", res.StatusCode)
	}
	longest := map[string]any{strings.Repeat("a", 200): strings.Repeat("é", 500)}
	if res := c.do("POST", "/monitors", in(map[string]any{"labels": longest}), nil); res.StatusCode != 201 {
		t.Errorf("longest label = %d, want 201", res.StatusCode)
	}
	if res := c.do("POST", "/monitors", in(nil), &m); res.StatusCode != 201 {
		t.Fatalf("create = %d", res.StatusCode)
	}
	status := func(want MonitorStatus) func() bool {
		return func() bool { got, _ := c.monitor(m.Id); return got.Status == want }
	}
	waitFor(t, "80 is not above 85", status(Up))
	if res := c.do("PUT", "/monitors/"+itoa(m.Id), in(map[string]any{"threshold": 79.5, "labels": map[string]any{"gpu": "1"}}), &put); res.StatusCode != 200 || put.Metric.Threshold != 79.5 || (*put.Metric.Labels)["gpu"] != "1" {
		t.Fatalf("update = %d %+v", res.StatusCode, put.Metric)
	}
	waitFor(t, "80 is above 79.5", status(Down))
}

func TestDiskMonitor(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("disk monitors need Linux or macOS")
	}
	c := loggedIn(t)
	alerts := make(chan string, 4)
	receiver := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		alerts <- string(b)
	}))
	defer receiver.Close()
	if res := c.do("POST", "/notifications", map[string]any{"name": "hook", "type": "webhook", "isDefault": true, "webhook": map[string]any{"url": receiver.URL}}, nil); res.StatusCode != 201 {
		t.Fatalf("create channel = %d", res.StatusCode)
	}

	const dir = "/" // a temp dir can be a nearly empty tmpfs
	in := func(path, threshold any) map[string]any {
		return map[string]any{"name": "disk", "type": "disk", "retries": 0, "disk": map[string]any{"path": path, "threshold": threshold}}
	}
	for _, tc := range []struct {
		path, threshold any
		field           string
	}{
		{"", 85, "disk.path"},
		{"data", 85, "disk.path"},
		{"./data", 85, "disk.path"},
		{"/a\x00b", 85, "disk.path"},
		{"/a\nb", 85, "disk.path"},
		{"/" + strings.Repeat("a", 4096), 85, "disk.path"},
		{dir, 0, "disk.threshold"},
		{dir, 100, "disk.threshold"},
		{dir, 85.5, "disk.threshold"},
		{dir, nil, "disk.threshold"},
	} {
		var p Problem
		if res := c.do("POST", "/monitors", in(tc.path, tc.threshold), &p); res.StatusCode != 422 || p.Errors == nil || len(*p.Errors) == 0 || (*p.Errors)[0].Field != tc.field {
			t.Errorf("%.20q %v = %d %+v, want 422 for %s", tc.path, tc.threshold, res.StatusCode, p.Errors, tc.field)
		}
	}

	var up, down Monitor
	if res := c.do("POST", "/monitors", in(dir, 99), &up); res.StatusCode != 201 || *up.Disk.Path != dir || up.Disk.Threshold != 99 {
		t.Fatalf("create = %d %+v", res.StatusCode, up.Disk)
	}
	waitFor(t, "a result", func() bool { m, _ := c.monitor(up.Id); return m.Status != Pending })
	if m, _ := c.monitor(up.Id); m.Status != Up {
		t.Skipf("/ is more than 99%% full: %s", m.Status)
	}
	if res := c.do("POST", "/monitors", in(dir, 1), &down); res.StatusCode != 201 {
		t.Fatalf("create = %d", res.StatusCode)
	}
	waitFor(t, "a result", func() bool { m, _ := c.monitor(down.Id); return m.Status != Pending })
	if m, _ := c.monitor(down.Id); m.Status == Up {
		t.Skip("/ is at most 1% full")
	}
	select {
	case body := <-alerts:
		if !strings.Contains(body, `"target":"/ \u003c= 1%"`) || !strings.Contains(body, "% full (limit 1%)") {
			t.Errorf("alert = %s", body)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no alert")
	}
}

// Which edits start a monitor over: the ones that change what is checked or how it is judged.
func TestCheckSettings(t *testing.T) {
	two := int64(2)
	base := monitorFields{name: "a", interval: 60, timeout: 10, retries: 1, tags: `[]`, config: `{"url":"https://a","certExpiryAlert":true}`}
	for name, tc := range map[string]struct {
		edit  func(*monitorFields)
		reset bool
	}{
		"name":            {func(f *monitorFields) { f.name = "b" }, false},
		"tags":            {func(f *monitorFields) { f.tags = `["x"]` }, false},
		"resendEvery":     {func(f *monitorFields) { f.resendEvery = 5 }, false},
		"certExpiryAlert": {func(f *monitorFields) { f.config = `{"url":"https://a"}` }, false},
		"domainExpiryAlert": {func(f *monitorFields) {
			f.config = `{"domainExpiryAlert":true,"url":"https://a","certExpiryAlert":true}`
		}, false},
		"interval":      {func(f *monitorFields) { f.interval = 30 }, true},
		"retryInterval": {func(f *monitorFields) { f.retryInterval = &two }, true},
		"timeout":       {func(f *monitorFields) { f.timeout = 5 }, true},
		"retries":       {func(f *monitorFields) { f.retries = 2 }, true},
		"upsideDown":    {func(f *monitorFields) { f.upsideDown = 1 }, true},
		"url":           {func(f *monitorFields) { f.config = `{"url":"https://b","certExpiryAlert":true}` }, true},
		"ignoreTls":     {func(f *monitorFields) { f.config = `{"url":"https://a","ignoreTls":true,"certExpiryAlert":true}` }, true},
	} {
		f := base
		tc.edit(&f)
		if got := f.checkSettings() != base.checkSettings(); got != tc.reset {
			t.Errorf("%s: reset = %v, want %v", name, got, tc.reset)
		}
	}
	for _, tc := range [][2]string{
		{`{"host":"a","port":1}`, `{"host":"a","port":2}`}, {`{"host":"a","port":1}`, `{"host":"b","port":1}`},
		{`{"containers":["a"]}`, `{"containers":["b"]}`},
	} {
		if (monitorFields{config: tc[0]}).checkSettings() == (monitorFields{config: tc[1]}).checkSettings() {
			t.Errorf("%s to %s: no reset", tc[0], tc[1])
		}
	}
}
