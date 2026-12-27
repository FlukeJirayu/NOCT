package api

import (
	"context"
	"database/sql"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/docker"
	"github.com/FlukeJirayu/NOCT/internal/monitor"
	"github.com/FlukeJirayu/NOCT/internal/stats"
)

var (
	metaLine   = regexp.MustCompile(`^# (HELP|TYPE) ([a-zA-Z_:][a-zA-Z0-9_:]*) (.+)$`)
	sampleLine = regexp.MustCompile(`^(([a-zA-Z_:][a-zA-Z0-9_:]*)(?:\{[a-zA-Z_]\w*="(?:[^"\\]|\\[\\"n])*"(?:,[a-zA-Z_]\w*="(?:[^"\\]|\\[\\"n])*")*\})?) (\S+)$`)
)

// parseMetrics checks every line against the Prometheus text format and returns the value of
// each series, keyed as written: name{labels}.
func parseMetrics(t *testing.T, body string) map[string]float64 {
	t.Helper()
	if !strings.HasSuffix(body, "\n") {
		t.Error("the last line has no newline")
	}
	out, help, family := map[string]float64{}, "", ""
	seen := map[string]bool{}
	for line := range strings.Lines(body) {
		line = strings.TrimSuffix(line, "\n")
		if m := metaLine.FindStringSubmatch(line); m != nil {
			switch {
			case m[1] == "HELP" && !seen[m[2]]:
				help, seen[m[2]] = m[2], true
			case m[1] == "TYPE" && m[2] == help && (m[3] == "counter") == strings.HasSuffix(m[2], "_total") && (m[3] == "counter" || m[3] == "gauge"):
				family = m[2]
			default:
				t.Errorf("bad or repeated header: %s", line)
			}
			continue
		}
		m := sampleLine.FindStringSubmatch(line)
		if m == nil || m[2] != family || m[2] != help {
			t.Errorf("bad line, or a sample outside its family: %s", line)
			continue
		}
		v, err := strconv.ParseFloat(m[3], 64)
		if _, dup := out[m[1]]; err != nil || dup {
			t.Errorf("bad value or repeated series: %s", line)
		}
		out[m[1]] = v
	}
	return out
}

// scraper returns a function that reads /metrics with an API key.
func scraper(t *testing.T, c *client) func() map[string]float64 {
	t.Helper()
	k := newKey(t, c, map[string]any{"name": "prometheus"})
	return func() map[string]float64 {
		t.Helper()
		req, _ := http.NewRequest("GET", c.srv.URL+"/metrics", nil)
		req.Header.Set("Authorization", "Bearer "+k.Token)
		res, err := c.srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		b, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != 200 {
			t.Fatalf("metrics = %d %v", res.StatusCode, err)
		}
		return parseMetrics(t, string(b))
	}
}

func (c *client) server() *Server {
	s, _ := testServers.Load(c.srv.URL)
	return s.(*Server)
}

func expectMetrics(t *testing.T, when string, got, want map[string]float64) {
	t.Helper()
	for name, v := range want {
		if g, ok := got[name]; !ok || g != v {
			t.Errorf("%s: %s = %v (present %t), want %v", when, name, g, ok, v)
		}
	}
}

const (
	queuedSeries = "noct_notifications_queued"
	sentSeries   = `noct_notifications_total{result="sent"}`
	failedSeries = `noct_notifications_total{result="failed"}`
)

// The queue shows an alert its destination refuses, and is empty again once it is delivered.
func TestMetricsNotificationQueue(t *testing.T) {
	var broken atomic.Bool
	var calls atomic.Int32
	broken.Store(true)
	dest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		if broken.Load() {
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	t.Cleanup(dest.Close)

	c := loggedIn(t)
	scrape := scraper(t, c)
	expectMetrics(t, "at the start", scrape(), map[string]float64{queuedSeries: 0, sentSeries: 0, failedSeries: 0})

	if res := c.do("POST", "/notifications", map[string]any{"name": "hook", "type": "webhook", "isDefault": true, "webhook": map[string]any{"url": dest.URL}}, nil); res.StatusCode != 201 {
		t.Fatalf("create channel = %d", res.StatusCode)
	}
	var m Monitor
	if res := c.do("POST", "/monitors", map[string]any{"name": "backup", "type": "push", "intervalSeconds": 3600, "notificationIds": []int64{1}, "push": map[string]any{}}, &m); res.StatusCode != 201 {
		t.Fatalf("create monitor = %d", res.StatusCode)
	}
	res, err := http.Get(*m.Push.Url + "?status=down")
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()

	attempts := func() (n int64) {
		_ = c.store().R.QueryRow("SELECT COALESCE(MAX(attempts), 0) FROM notify_jobs").Scan(&n)
		return n
	}
	waitFor(t, "a refused attempt", func() bool { return attempts() == 1 })
	expectMetrics(t, "destination broken", scrape(), map[string]float64{queuedSeries: 1, sentSeries: 0, failedSeries: 0})

	broken.Store(false)
	if _, err := c.store().W.Exec("UPDATE notify_jobs SET next_attempt_at = 0"); err != nil { // skip the backoff
		t.Fatal(err)
	}
	waitFor(t, "an empty queue", func() bool { return scrape()[queuedSeries] == 0 })
	expectMetrics(t, "delivered", scrape(), map[string]float64{queuedSeries: 0, sentSeries: 1, failedSeries: 0})
	if n := calls.Load(); n != 2 {
		t.Errorf("destination called %d times, want 2", n)
	}
}

func TestMetricsWriteFailures(t *testing.T) {
	const failures, writable = "noct_heartbeat_write_failures_total", "noct_database_writable"
	c := loggedIn(t)
	scrape, s := scraper(t, c), c.server()
	var m Monitor
	c.do("POST", "/monitors", map[string]any{"name": "backup", "type": "push", "intervalSeconds": 3600, "push": map[string]any{}}, &m)
	s.probeWrite(context.Background())
	expectMetrics(t, "before", scrape(), map[string]float64{failures: 0, writable: 1})

	if _, err := s.Store.W.Exec("PRAGMA query_only = 1"); err != nil {
		t.Fatal(err)
	}
	res, err := http.Get(*m.Push.Url)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	waitFor(t, "a failed write", func() bool { return scrape()[failures] > 0 })
	s.probeWrite(context.Background())
	expectMetrics(t, "read-only", scrape(), map[string]float64{writable: 0})

	if _, err := s.Store.W.Exec("PRAGMA query_only = 0"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the kept result", func() bool { got, _ := c.monitor(m.Id); return got.Status == Up })
	s.probeWrite(context.Background())
	after := scrape()
	expectMetrics(t, "writable again", after, map[string]float64{writable: 1})
	if after[failures] < 1 {
		t.Errorf("%s fell to %v", failures, after[failures])
	}
}

func TestMetricsDocker(t *testing.T) {
	const up, failures = "noct_docker_up", "noct_docker_request_failures_total"
	off := scraper(t, loggedIn(t))()
	for _, name := range []string{up, failures} {
		if _, ok := off[name]; ok {
			t.Errorf("%s present without DOCKER_HOST", name)
		}
	}

	var broken atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if broken.Load() {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		_, _ = io.WriteString(w, "[]")
	}))
	t.Cleanup(srv.Close)
	dc, err := docker.New(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	c := newClient(t, newTestServerDocker(t, "", false, dc))
	c.do("POST", "/auth/setup", admin, nil)
	scrape, s := scraper(t, c), c.server()
	if _, ok := scrape()[up]; ok {
		t.Errorf("%s present before the first read", up)
	}
	for _, step := range []struct {
		broken       bool
		up, failures float64
	}{{false, 1, 0}, {true, 0, 1}, {false, 1, 1}} {
		broken.Store(step.broken)
		_ = s.Memory.Sample(context.Background(), time.Now())
		expectMetrics(t, "broken "+strconv.FormatBool(step.broken), scrape(), map[string]float64{up: step.up, failures: step.failures})
	}
}

// A database that cannot be written must not hold up the scrape that reports it: the
// request's own write, the key's last use, gives up early.
func TestMetricsAnswersWhileDatabaseIsBusy(t *testing.T) {
	for name, hold := range map[string]func(*testing.T, *Server) *sql.Conn{
		"write connection held": func(t *testing.T, s *Server) *sql.Conn {
			conn, err := s.Store.W.Conn(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			return conn
		},
		"locked by another process": func(t *testing.T, s *Server) *sql.Conn {
			var path string
			if err := s.Store.R.QueryRow("SELECT file FROM pragma_database_list WHERE name = 'main'").Scan(&path); err != nil {
				t.Fatal(err)
			}
			db, err := sql.Open("sqlite", "file:"+path)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = db.Close() })
			conn, err := db.Conn(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if _, err := conn.ExecContext(context.Background(), "BEGIN IMMEDIATE"); err != nil {
				t.Fatal(err)
			}
			return conn
		},
	} {
		t.Run(name, func(t *testing.T) {
			alone(t) // the scrape has a time limit
			c := loggedIn(t)
			scrape, s := scraper(t, c), c.server()
			c.srv.Client().Timeout = 15 * time.Second // fail instead of hanging
			conn := hold(t, s)
			defer func() { _ = conn.Close() }()
			s.lastWrite.Store(&time.Time{}) // as probeWrite leaves it after a failure
			start := time.Now()
			expectMetrics(t, name, scrape(), map[string]float64{"noct_database_writable": 0})
			took := time.Since(start)
			t.Logf("scrape took %s", took)
			if took > 3*time.Second {
				t.Errorf("scrape took %s, want about 1s", took)
			}
		})
	}
}

// While Docker is unreachable a docker monitor is neither up nor down, so it has no
// noct_monitor_up. The API keeps its last status, and says unknown in the latest check.
func TestDockerOutageInMetrics(t *testing.T) {
	var down atomic.Bool
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if down.Load() {
			w.WriteHeader(502)
			return
		}
		_, _ = io.WriteString(w, `{"Name":"/web","State":{"Status":"running"}}`)
	}))
	defer engine.Close()
	dc, _ := docker.New("tcp://" + strings.TrimPrefix(engine.URL, "http://"))
	c := newClient(t, newTestServerDocker(t, "", false, dc))
	c.do("POST", "/auth/setup", admin, nil)
	k := newKey(t, c, map[string]any{"name": "prometheus"})
	c.do("POST", "/monitors", map[string]any{"name": "site", "type": "push", "intervalSeconds": 60, "push": map[string]any{}}, nil)
	body := map[string]any{"name": "web", "type": "docker", "intervalSeconds": 20, "docker": map[string]any{"containers": []string{"web"}}}
	if res := c.do("POST", "/monitors", body, nil); res.StatusCode != 201 {
		t.Fatalf("create monitor = %d", res.StatusCode)
	}
	latest := func() (status, check MonitorStatus) {
		var list struct{ Items []MonitorSummary }
		c.do("GET", "/monitors", nil, &list)
		m := list.Items[1]
		if len(m.Recent) == 0 {
			return m.Status, ""
		}
		return m.Status, m.Recent[len(m.Recent)-1].Status
	}
	wait := func(want MonitorStatus) {
		t.Helper()
		for range 100 {
			if _, check := latest(); check == want {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("no check with status %s", want)
	}
	metrics := func() map[string]float64 {
		req, _ := http.NewRequest("GET", c.srv.URL+"/metrics", nil)
		req.Header.Set("Authorization", "Bearer "+k.Token)
		res, err := c.srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		b, _ := io.ReadAll(res.Body)
		return parseMetrics(t, string(b))
	}
	const web, site = `noct_monitor_up{id="2",name="web",type="docker"}`, `noct_monitor_up{id="1",name="site",type="push"}`
	wait(Up)
	if v, ok := metrics()[web]; !ok || v != 1 {
		t.Errorf("before the outage: %v %v, want 1", v, ok)
	}

	down.Store(true)
	s, _ := testServers.Load(c.srv.URL)
	s.(*Server).Writer.Add(stats.Beat{MonitorID: 2, Time: time.Now(), Status: monitor.Unknown, Message: "Docker unreachable"})
	wait(Unknown)
	if status, _ := latest(); status != Up {
		t.Errorf("status during the outage = %s, want the last known one", status)
	}
	m := metrics()
	if v, ok := m[web]; ok {
		t.Errorf("noct_monitor_up is %v during the outage, want no series", v)
	}
	if _, ok := m[site]; !ok {
		t.Error("another monitor lost its noct_monitor_up")
	}
}
