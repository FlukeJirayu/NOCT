package api

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/store"
)

// overviewNow is not on an hour or 10 minute edge: the windows split at 12:30 the day before.
var overviewNow = time.Date(2026, 3, 10, 12, 34, 56, 0, time.UTC)

type overviewDB struct {
	t *testing.T
	*store.Store
}

func newOverviewDB(t *testing.T) overviewDB {
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return overviewDB{t, st}
}

func (d overviewDB) monitor(name, typ string) int64 {
	d.t.Helper()
	m, err := d.CreateMonitor(context.Background(), store.CreateMonitorParams{Name: name, Type: typ, IntervalS: 60, TimeoutS: 10, Status: "up", Tags: "[]", Config: "{}"})
	if err != nil {
		d.t.Fatal(err)
	}
	return m.ID
}

// beats fills the 10m bucket that holds at. avgMs is nil or a number.
func (d overviewDB) beats(id int64, at time.Time, up, down int, avgMs any) {
	d.t.Helper()
	d.exec("INSERT INTO heartbeats_10m VALUES (?, ?, ?, ?, 0, ?, NULL, NULL)", id, floorMs(at, 10*time.Minute), up, down, avgMs)
}

func (d overviewDB) exec(q string, args ...any) {
	d.t.Helper()
	if _, err := d.W.ExecContext(context.Background(), q, args...); err != nil {
		d.t.Fatal(err)
	}
}

func (d overviewDB) get() Overview {
	d.t.Helper()
	o, err := overview(context.Background(), store.New(d.R), overviewNow)
	if err != nil {
		d.t.Fatal(err)
	}
	return o
}

func wantJSON(t *testing.T, what string, got any, want string) {
	t.Helper()
	b, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != want {
		t.Errorf("%s = %s, want %s", what, b, want)
	}
}

const noTotals = `{"avgResponseMs":null,"uptime":null}`

func TestOverviewEmpty(t *testing.T) {
	o := newOverviewDB(t).get()
	wantJSON(t, "current", o.Current, noTotals)
	wantJSON(t, "change", o.Change, noTotals)
	wantJSON(t, "uptime30d", o.Uptime30d, "null")
	wantJSON(t, "slowest", o.Slowest, "null")
	if len(o.Points) != 24 {
		t.Fatalf("points = %d, want 24", len(o.Points))
	}
	wantJSON(t, "first point", o.Points[0], `{"avgResponseMs":null,"time":"2026-03-09T13:00:00Z","uptime":null}`)
	wantJSON(t, "last point", o.Points[23], `{"avgResponseMs":null,"time":"2026-03-10T12:00:00Z","uptime":null}`)
}

// New monitors that are down must show in the headline, with or without a monitor to compare.
func TestOverviewNewMonitorsDown(t *testing.T) {
	d := newOverviewDB(t)
	healthy := d.monitor("healthy", "http")
	d.beats(healthy, overviewNow.Add(-2*time.Hour), 10, 0, 120)
	for range 9 {
		d.beats(d.monitor("new", "http"), overviewNow.Add(-2*time.Hour), 0, 10, nil)
	}
	o := d.get()
	wantJSON(t, "current", o.Current, `{"avgResponseMs":120,"uptime":10}`)
	wantJSON(t, "change", o.Change, noTotals)

	d.beats(healthy, overviewNow.Add(-30*time.Hour), 10, 0, 120)
	o = d.get()
	wantJSON(t, "current", o.Current, `{"avgResponseMs":120,"uptime":10}`)
	wantJSON(t, "change", o.Change, `{"avgResponseMs":0,"uptime":0}`)
}

// A drop too small to show is 0, not -0.
func TestOverviewTinyChange(t *testing.T) {
	d := newOverviewDB(t)
	id := d.monitor("web", "http")
	d.beats(id, overviewNow.Add(-2*time.Hour), 999_999, 1, 100)
	d.beats(id, overviewNow.Add(-30*time.Hour), 10, 0, 100.4)
	wantJSON(t, "change", d.get().Change, `{"avgResponseMs":0,"uptime":0}`)
}

// One failed check among many monitors must not round up to 100, nor one success down to 0.
func TestOverviewKeepsFailuresVisible(t *testing.T) {
	for _, c := range []struct {
		name                             string
		oddUp, oddDown, restUp, restDown int
		want                             string
	}{
		{"one failure", 1439, 1, 1440, 0, "99.99"},
		{"one success", 1, 1439, 0, 1440, "0.01"},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := newOverviewDB(t)
			at := overviewNow.Add(-2 * time.Hour)
			for i := range 20 {
				up, down := c.restUp, c.restDown
				if i == 0 {
					up, down = c.oddUp, c.oddDown
				}
				id := d.monitor("web", "tcp")
				d.beats(id, at, up, down, nil)
				d.exec("INSERT INTO heartbeats_1h VALUES (?, ?, ?, ?, 0, NULL, NULL, NULL)", id, floorMs(at, time.Hour), up, down)
			}
			o := d.get()
			for what, got := range map[string]*float32{"current": o.Current.Uptime, "point": o.Points[21].Uptime, "30 d": o.Uptime30d} {
				wantJSON(t, what, got, c.want)
			}
		})
	}
}

// A change has no floor: +0.004 points is 0, not 0.01.
func TestOverviewTinyGain(t *testing.T) {
	d := newOverviewDB(t)
	id := d.monitor("web", "tcp")
	d.beats(id, overviewNow.Add(-2*time.Hour), 100_000, 0, nil)
	d.beats(id, overviewNow.Add(-30*time.Hour), 99_996, 4, nil)
	wantJSON(t, "change", d.get().Change, `{"avgResponseMs":null,"uptime":0}`)
}

func TestOverviewSlowestTie(t *testing.T) {
	d := newOverviewDB(t)
	for _, name := range []string{"first", "second"} {
		d.beats(d.monitor(name, "http"), overviewNow.Add(-2*time.Hour), 1, 0, 100)
	}
	wantJSON(t, "slowest", d.get().Slowest, `{"avgResponseMs":100,"id":1,"name":"first"}`)
}

func TestOverviewAveragesPerMonitor(t *testing.T) {
	d := newOverviewDB(t)
	now, before := overviewNow.Add(-2*time.Hour), overviewNow.Add(-30*time.Hour)
	often, rare, tcp := d.monitor("often", "http"), d.monitor("rare", "http"), d.monitor("tcp", "tcp")
	d.beats(often, now, 600, 0, 100)
	d.beats(rare, now, 1, 1, 300)
	d.beats(tcp, now, 10, 0, 9000) // counts for uptime, not for response time
	d.beats(often, before, 600, 0, 200)
	d.beats(rare, before, 2, 0, 400)
	d.beats(tcp, before, 0, 10, nil)

	fresh := d.monitor("new", "http") // current window only: not in change
	d.beats(fresh, now, 0, 5, nil)
	d.beats(fresh, overviewNow.Add(-time.Hour), 5, 0, 5000)
	old := d.monitor("paused", "http") // previous window only: in nothing
	d.beats(old, before, 0, 10, nil)
	gone := d.monitor("gone", "http")
	d.beats(gone, now, 0, 10, 99999)
	d.beats(gone, before, 0, 10, 99999)
	for id, up := range map[int64]int{often: 100, rare: 1, gone: 0} {
		d.exec("INSERT INTO heartbeats_1h VALUES (?, ?, ?, ?, 0, NULL, NULL, NULL)", id, floorMs(overviewNow.AddDate(0, 0, -20), time.Hour), up, 1-up/100)
	}
	d.exec("INSERT INTO heartbeats_1h VALUES (?, ?, 0, 100, 0, NULL, NULL, NULL)", often, floorMs(overviewNow.AddDate(0, 0, -31), time.Hour))
	if _, err := d.DeleteMonitor(context.Background(), gone); err != nil {
		t.Fatal(err)
	}

	o := d.get()
	wantJSON(t, "current", o.Current, `{"avgResponseMs":1800,"uptime":75}`)  // 100, 50, 100, 50; 100, 300, 5000
	wantJSON(t, "change", o.Change, `{"avgResponseMs":-100,"uptime":16.67}`) // 0, -50, +100; -100, -100
	wantJSON(t, "slowest", o.Slowest, `{"avgResponseMs":5000,"id":4,"name":"new"}`)
	wantJSON(t, "uptime30d", o.Uptime30d, "75") // 100 and 50
	// A point counts every monitor in its hour, the new one too: 100, 50, 100 and 0 percent.
	wantJSON(t, "point", o.Points[21], `{"avgResponseMs":200,"time":"2026-03-10T10:00:00Z","uptime":62.5}`)
}

// Uptime can be compared while response time cannot: the monitor was down the day before.
func TestOverviewPairsEachNumber(t *testing.T) {
	d := newOverviewDB(t)
	id := d.monitor("web", "http")
	d.beats(id, overviewNow.Add(-time.Hour), 10, 0, 80)
	d.beats(id, overviewNow.Add(-30*time.Hour), 0, 10, nil)
	o := d.get()
	wantJSON(t, "current", o.Current, `{"avgResponseMs":80,"uptime":100}`)
	wantJSON(t, "change", o.Change, `{"avgResponseMs":null,"uptime":100}`)
}

func TestOverviewEdges(t *testing.T) {
	d := newOverviewDB(t)
	id := d.monitor("web", "http")
	at := func(day, hour, minute int) time.Time {
		return time.Date(2026, 3, day, hour, minute, 0, 0, time.UTC)
	}
	d.beats(id, at(8, 12, 20), 0, 1000, nil) // before both windows
	d.beats(id, at(8, 12, 30), 1, 0, 10)     // first of previous
	d.beats(id, at(9, 12, 20), 1, 0, 30)     // last of previous
	d.beats(id, at(9, 12, 30), 1, 0, 1000)   // first of current, before the first point
	d.beats(id, at(9, 13, 0), 1, 0, 100)     // first point
	d.beats(id, at(9, 13, 50), 0, 1, nil)
	d.beats(id, at(9, 14, 0), 1, 0, 200) // second point
	d.beats(id, at(10, 12, 30), 1, 0, 300)
	for h, up := range map[int]int{11: 0, 12: 1} { // the 30 days start at 12:00
		d.exec("INSERT INTO heartbeats_1h VALUES (?, ?, ?, ?, 0, NULL, NULL, NULL)", id, time.Date(2026, 2, 8, h, 0, 0, 0, time.UTC).UnixMilli(), up, 1-up)
	}
	o := d.get()
	wantJSON(t, "uptime30d", o.Uptime30d, "100")
	wantJSON(t, "change", o.Change, `{"avgResponseMs":380,"uptime":-20}`) // from 20 ms and 100 %
	wantJSON(t, "current", o.Current, `{"avgResponseMs":400,"uptime":80}`)
	for i, want := range map[int]string{
		0:  `{"avgResponseMs":100,"time":"2026-03-09T13:00:00Z","uptime":50}`,
		1:  `{"avgResponseMs":200,"time":"2026-03-09T14:00:00Z","uptime":100}`,
		2:  `{"avgResponseMs":null,"time":"2026-03-09T15:00:00Z","uptime":null}`,
		23: `{"avgResponseMs":300,"time":"2026-03-10T12:00:00Z","uptime":100}`,
	} {
		wantJSON(t, "point", o.Points[i], want)
	}
}

func TestOverviewEndpoint(t *testing.T) {
	c := loggedIn(t)
	if code := newClient(t, c.srv).do("GET", "/overview", nil, nil).StatusCode; code != 401 {
		t.Errorf("without login = %d, want 401", code)
	}
	var m Monitor
	c.do("POST", "/monitors", map[string]any{"name": "p", "type": "push", "intervalSeconds": 86400, "push": map[string]any{}}, &m)
	now := time.Now()
	for _, r := range []struct {
		ago      time.Duration
		up, down int
	}{{2 * time.Hour, 2, 1}, {30 * time.Hour, 1, 1}} {
		if _, err := c.store().W.ExecContext(context.Background(), "INSERT INTO heartbeats_10m VALUES (?, ?, ?, ?, 0, NULL, NULL, NULL)", m.Id, floorMs(now.Add(-r.ago), 10*time.Minute), r.up, r.down); err != nil {
			t.Fatal(err)
		}
	}
	var o Overview
	if code := c.do("GET", "/overview", nil, &o).StatusCode; code != 200 {
		t.Fatalf("overview = %d", code)
	}
	wantJSON(t, "current", o.Current, `{"avgResponseMs":null,"uptime":66.67}`) // as uptime24h
	wantJSON(t, "change", o.Change, `{"avgResponseMs":null,"uptime":16.67}`)
	if len(o.Points) != 24 {
		t.Errorf("points = %d, want 24", len(o.Points))
	}
}

func TestOverviewFullMonth(t *testing.T) {
	d := newOverviewDB(t)
	for range 10 {
		d.monitor("m", "http")
	}
	for table, step := range map[string]time.Duration{"heartbeats_10m": 10 * time.Minute, "heartbeats_1h": time.Hour} {
		d.exec(`WITH RECURSIVE b(t) AS (SELECT ? UNION ALL SELECT t - ? FROM b WHERE t > ?)
			INSERT INTO `+table+` SELECT m.id, b.t, 9, 1, 0, m.id, m.id, m.id FROM monitors m CROSS JOIN b`,
			floorMs(overviewNow, step), step.Milliseconds(), overviewNow.AddDate(0, 0, -30).UnixMilli())
	}
	best := time.Hour
	var o Overview
	for range 5 {
		start := time.Now()
		o = d.get()
		best = min(best, time.Since(start))
	}
	// Only logged: -race makes it about 40 times slower.
	t.Logf("10 monitors x 30 days: best of 5 = %v", best)
	wantJSON(t, "current", o.Current, `{"avgResponseMs":6,"uptime":90}`)
	wantJSON(t, "change", o.Change, `{"avgResponseMs":0,"uptime":0}`)
	wantJSON(t, "uptime30d", o.Uptime30d, "90")
	wantJSON(t, "slowest", o.Slowest, `{"avgResponseMs":10,"id":10,"name":"m"}`)
}
