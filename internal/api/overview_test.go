package api

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strconv"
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
	d.exec("INSERT INTO heartbeats_10m VALUES (?, ?, ?, ?, 0, ?, NULL, NULL, 0)", id, floorMs(at, 10*time.Minute), up, down, avgMs)
}

func (d overviewDB) exec(q string, args ...any) {
	d.t.Helper()
	if _, err := d.W.ExecContext(context.Background(), q, args...); err != nil {
		d.t.Fatal(err)
	}
}

// hour fills the 1h bucket that holds at, which 7d and 30d are read from.
func (d overviewDB) hour(id int64, at time.Time, up, down int, avgMs any) {
	d.t.Helper()
	d.exec("INSERT INTO heartbeats_1h VALUES (?, ?, ?, ?, 0, ?, NULL, NULL, 0)", id, floorMs(at, time.Hour), up, down, avgMs)
}

// outage adds an incident; a zero end means that it is ongoing.
func (d overviewDB) outage(id int64, start, end time.Time) {
	d.t.Helper()
	var ended any
	if !end.IsZero() {
		ended = end.UnixMilli()
	}
	d.exec("INSERT INTO incidents (monitor_id, started_at, ended_at, alerts_recorded) VALUES (?, ?, ?, 1)", id, start.UnixMilli(), ended)
}

func (d overviewDB) get() Overview {
	d.t.Helper()
	return d.getRange(OverviewRangeN24h)
}

func (d overviewDB) getRange(rng OverviewRange) Overview {
	d.t.Helper()
	o, err := overview(context.Background(), store.New(d.R), rng, overviewNow)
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
	wantJSON(t, "dataFrom", o.DataFrom, "null")
	if len(o.Points) != 24 {
		t.Fatalf("points = %d, want 24", len(o.Points))
	}
	wantJSON(t, "first point", o.Points[0], `{"avgResponseMs":null,"outages":0,"partial":false,"time":"2026-03-09T13:00:00Z","uptime":null}`)
	wantJSON(t, "last point", o.Points[23], `{"avgResponseMs":null,"outages":0,"partial":true,"time":"2026-03-10T12:00:00Z","uptime":null}`)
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

	d.beats(healthy, overviewNow.Add(-48*time.Hour), 10, 0, 120)
	o = d.get()
	wantJSON(t, "current", o.Current, `{"avgResponseMs":120,"uptime":10}`)
	wantJSON(t, "change", o.Change, `{"avgResponseMs":0,"uptime":0}`)
}

// A drop too small to show is 0, not -0.
func TestOverviewTinyChange(t *testing.T) {
	d := newOverviewDB(t)
	id := d.monitor("web", "http")
	d.beats(id, overviewNow.Add(-2*time.Hour), 999_999, 1, 100)
	d.beats(id, overviewNow.Add(-48*time.Hour), 10, 0, 100.4)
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
				d.exec("INSERT INTO heartbeats_1h VALUES (?, ?, ?, ?, 0, NULL, NULL, NULL, 0)", id, floorMs(at, time.Hour), up, down)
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
	d.beats(id, overviewNow.Add(-48*time.Hour), 99_996, 4, nil)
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
	now, before := overviewNow.Add(-2*time.Hour), overviewNow.Add(-48*time.Hour)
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
		d.exec("INSERT INTO heartbeats_1h VALUES (?, ?, ?, ?, 0, NULL, NULL, NULL, 0)", id, floorMs(overviewNow.AddDate(0, 0, -20), time.Hour), up, 1-up/100)
	}
	d.exec("INSERT INTO heartbeats_1h VALUES (?, ?, 0, 100, 0, NULL, NULL, NULL, 0)", often, floorMs(overviewNow.AddDate(0, 0, -31), time.Hour))
	if _, err := d.DeleteMonitor(context.Background(), gone); err != nil {
		t.Fatal(err)
	}

	o := d.get()
	wantJSON(t, "current", o.Current, `{"avgResponseMs":1800,"uptime":75}`)  // 100, 50, 100, 50; 100, 300, 5000
	wantJSON(t, "change", o.Change, `{"avgResponseMs":-100,"uptime":16.67}`) // 0, -50, +100; -100, -100
	wantJSON(t, "slowest", o.Slowest, `{"avgResponseMs":5000,"id":4,"name":"new"}`)
	wantJSON(t, "uptime30d", o.Uptime30d, "75") // 100 and 50
	// A point counts every monitor in its hour, the new one too: 100, 50, 100 and 0 percent.
	wantJSON(t, "point", o.Points[21], `{"avgResponseMs":200,"outages":0,"partial":false,"time":"2026-03-10T10:00:00Z","uptime":62.5}`)
}

// Uptime can be compared while response time cannot: the monitor was down the day before.
func TestOverviewPairsEachNumber(t *testing.T) {
	d := newOverviewDB(t)
	id := d.monitor("web", "http")
	d.beats(id, overviewNow.Add(-time.Hour), 10, 0, 80)
	d.beats(id, overviewNow.Add(-48*time.Hour), 0, 10, nil)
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
		d.exec("INSERT INTO heartbeats_1h VALUES (?, ?, ?, ?, 0, NULL, NULL, NULL, 0)", id, time.Date(2026, 2, 8, h, 0, 0, 0, time.UTC).UnixMilli(), up, 1-up)
	}
	o := d.get()
	wantJSON(t, "uptime30d", o.Uptime30d, "100")
	wantJSON(t, "change", o.Change, `{"avgResponseMs":380,"uptime":-20}`) // from 20 ms and 100 %
	wantJSON(t, "current", o.Current, `{"avgResponseMs":400,"uptime":80}`)
	for i, want := range map[int]string{
		0:  `{"avgResponseMs":100,"outages":0,"partial":false,"time":"2026-03-09T13:00:00Z","uptime":50}`,
		1:  `{"avgResponseMs":200,"outages":0,"partial":false,"time":"2026-03-09T14:00:00Z","uptime":100}`,
		2:  `{"avgResponseMs":null,"outages":0,"partial":false,"time":"2026-03-09T15:00:00Z","uptime":null}`,
		23: `{"avgResponseMs":300,"outages":0,"partial":true,"time":"2026-03-10T12:00:00Z","uptime":100}`,
	} {
		wantJSON(t, "point", o.Points[i], want)
	}
}

// The previous window of 7d and 30d is older than what the 10m table keeps for 30d, so both are read
// from the 1h table. Every edge has a row on each side.
func TestOverviewLongRanges(t *testing.T) {
	at := func(month time.Month, day, hour int) time.Time {
		return time.Date(2026, month, day, hour, 0, 0, 0, time.UTC)
	}
	for _, c := range []struct {
		rng                                   OverviewRange
		previous, current, second             time.Time // the first bucket of each
		wantBucket, wantPoints                int
		wantFirst, wantSecond, wantLast, gaps string
	}{
		{OverviewRangeN7d, at(2, 24, 12), at(3, 3, 12), at(3, 3, 18), 21600, 29,
			`{"avgResponseMs":100,"outages":0,"partial":false,"time":"2026-03-03T12:00:00Z","uptime":50}`,
			`{"avgResponseMs":200,"outages":0,"partial":false,"time":"2026-03-03T18:00:00Z","uptime":100}`,
			`{"avgResponseMs":600,"outages":0,"partial":true,"time":"2026-03-10T12:00:00Z","uptime":100}`,
			`{"avgResponseMs":null,"outages":0,"partial":false,"time":"2026-03-04T00:00:00Z","uptime":null}`},
		{OverviewRangeN30d, at(1, 9, 12), at(2, 8, 12), at(2, 9, 0), 86400, 31,
			`{"avgResponseMs":100,"outages":0,"partial":true,"time":"2026-02-08T00:00:00Z","uptime":50}`,
			`{"avgResponseMs":200,"outages":0,"partial":false,"time":"2026-02-09T00:00:00Z","uptime":100}`,
			`{"avgResponseMs":600,"outages":0,"partial":true,"time":"2026-03-10T00:00:00Z","uptime":100}`,
			`{"avgResponseMs":null,"outages":0,"partial":false,"time":"2026-02-10T00:00:00Z","uptime":null}`},
	} {
		t.Run(string(c.rng), func(t *testing.T) {
			d := newOverviewDB(t)
			id := d.monitor("web", "http")
			d.beats(id, overviewNow.Add(-time.Hour), 0, 1000, nil) // 10m rows must not be read
			d.hour(id, c.previous.Add(-time.Hour), 0, 1000, nil)   // before both windows
			d.hour(id, c.previous, 1, 0, 40)
			d.hour(id, c.current.Add(-time.Hour), 1, 0, 60)
			d.hour(id, c.current, 1, 1, 100)
			d.hour(id, c.second, 1, 0, 200)
			d.hour(id, overviewNow, 1, 0, 600) // the hour in progress
			o := d.getRange(c.rng)
			wantJSON(t, "range", o.Range, `"`+string(c.rng)+`"`)
			wantJSON(t, "previous", o.Previous, `{"avgResponseMs":50,"uptime":100}`)
			wantJSON(t, "current", o.Current, `{"avgResponseMs":300,"uptime":75}`)
			wantJSON(t, "change", o.Change, `{"avgResponseMs":250,"uptime":-25}`)
			wantJSON(t, "slowest", o.Slowest, `{"avgResponseMs":300,"id":1,"name":"web"}`)
			if o.BucketSeconds != c.wantBucket || len(o.Points) != c.wantPoints {
				t.Fatalf("%d points of %d s, want %d of %d", len(o.Points), o.BucketSeconds, c.wantPoints, c.wantBucket)
			}
			wantJSON(t, "first point", o.Points[0], c.wantFirst)
			wantJSON(t, "second point", o.Points[1], c.wantSecond)
			wantJSON(t, "gap", o.Points[2], c.gaps)
			wantJSON(t, "last point", o.Points[c.wantPoints-1], c.wantLast)
		})
	}
}

// A monitor that is 3 days old counts over those 3 days, and has nothing to be compared with.
func TestOverviewYoungMonitor(t *testing.T) {
	d := newOverviewDB(t)
	id := d.monitor("young", "http")
	for h := range 72 {
		d.hour(id, overviewNow.Add(-time.Duration(h)*time.Hour), 3, 1, 80)
	}
	o := d.getRange(OverviewRangeN30d)
	wantJSON(t, "current", o.Current, `{"avgResponseMs":80,"uptime":75}`)
	wantJSON(t, "previous", o.Previous, noTotals)
	wantJSON(t, "change", o.Change, noTotals)
	wantJSON(t, "outages", o.Outages, `{"comparable":null,"count":0,"longestSeconds":null,"monitors":0,"ongoing":0}`)
	wantJSON(t, "day 4 ago", o.Points[26].Uptime, "null")
	wantJSON(t, "today", o.Points[30].Uptime, "75")
	wantJSON(t, "dataFrom", o.DataFrom, `"2026-03-07T13:00:00Z"`)
}

// Hours of a pause have no rows, or rows without up or down: neither changes the uptime.
func TestOverviewPaused(t *testing.T) {
	d := newOverviewDB(t)
	id := d.monitor("web", "http")
	d.hour(id, overviewNow.AddDate(0, 0, -5), 3, 1, 80)
	d.exec("INSERT INTO heartbeats_1h VALUES (?, ?, 0, 0, 60, NULL, NULL, NULL, 0)", id, floorMs(overviewNow.AddDate(0, 0, -3), time.Hour))
	o := d.getRange(OverviewRangeN7d)
	wantJSON(t, "current", o.Current, `{"avgResponseMs":80,"uptime":75}`)
	for _, p := range o.Points[9:] {
		wantJSON(t, "paused "+p.Time.String(), p.Uptime, "null")
	}
}

func TestOverviewOutages(t *testing.T) {
	const h = time.Hour
	for _, c := range []struct {
		rng    OverviewRange
		length time.Duration
	}{{OverviewRangeN24h, day}, {OverviewRangeN7d, 7 * day}, {OverviewRangeN30d, 30 * day}} {
		t.Run(string(c.rng), func(t *testing.T) {
			d := newOverviewDB(t)
			a, b, gone := d.monitor("a", "http"), d.monitor("b", "http"), d.monitor("gone", "http")
			from, before := overviewNow.Add(-c.length), overviewNow.Add(-2*c.length)
			d.outage(a, before.Add(-3*h), before.Add(-1)) // over before both windows
			d.outage(a, before.Add(-h), before.Add(h))    // previous, over its start
			d.outage(a, from.Add(-9*h), from.Add(2*h))    // over the edge: once in each, 2 h of it here
			d.outage(a, overviewNow.Add(-5*h), overviewNow.Add(-4*h))
			d.outage(gone, from.Add(-9*h), time.Time{})
			if _, err := d.DeleteMonitor(context.Background(), gone); err != nil {
				t.Fatal(err)
			}
			o := d.getRange(c.rng)
			wantJSON(t, "outages", o.Outages, `{"comparable":null,"count":2,"longestSeconds":7200,"monitors":1,"ongoing":0}`)

			// a has data in both windows, and b, where one is still going on, is new.
			for _, at := range []time.Time{before, overviewNow} {
				d.beats(a, at, 1, 0, nil)
				d.hour(a, at, 1, 0, nil)
			}
			d.beats(b, overviewNow, 1, 0, nil)
			d.hour(b, overviewNow, 1, 0, nil)
			d.outage(b, overviewNow.Add(-3*h), time.Time{})
			o = d.getRange(c.rng)
			wantJSON(t, "outages", o.Outages, `{"comparable":{"count":2,"previousCount":2},"count":3,"longestSeconds":10800,"monitors":2,"ongoing":1}`)
			last := o.Points[len(o.Points)-1]
			if last.Outages == 0 || o.Points[0].Outages != 1 {
				t.Errorf("outages in the first and last point = %d, %d", o.Points[0].Outages, last.Outages)
			}
			if c.rng == OverviewRangeN24h { // 07:34 to 08:34, and from 09:34 on
				for i, want := range map[int]int{17: 0, 18: 1, 19: 1, 20: 1, 23: 1} {
					if o.Points[i].Outages != want {
						t.Errorf("outages in point %d = %d, want %d", i, o.Points[i].Outages, want)
					}
				}
			}

			// One that has lasted since before both windows is as long as the window.
			d.exec("UPDATE incidents SET started_at = ? WHERE ended_at IS NULL AND monitor_id = ?", before.Add(-h).UnixMilli(), b)
			o = d.getRange(c.rng)
			wantJSON(t, "longest", o.Outages.LongestSeconds, strconv.Itoa(int(c.length.Seconds())))
			d.beats(b, before, 1, 0, nil)
			d.hour(b, before, 1, 0, nil)
			wantJSON(t, "comparable", d.getRange(c.rng).Outages.Comparable, `{"count":3,"previousCount":3}`)
			for i, p := range o.Points {
				if p.Outages == 0 {
					t.Errorf("no outage in point %d", i)
				}
			}
		})
	}
}

// An outage that ends on an edge is in the window that starts there, as in GET /incidents?from=. One
// that starts there is not in the window before.
func TestOverviewOutageOnEdge(t *testing.T) {
	d := newOverviewDB(t)
	id := d.monitor("web", "http")
	from, before := overviewNow.Add(-day), overviewNow.Add(-2*day)
	d.beats(id, before, 1, 0, nil)
	d.beats(id, overviewNow, 1, 0, nil)
	count := func(want string) {
		t.Helper()
		wantJSON(t, "comparable", d.get().Outages.Comparable, want)
	}
	d.outage(id, before.Add(-time.Hour), before)
	count(`{"count":0,"previousCount":1}`)
	d.outage(id, from.Add(-time.Hour), from)
	count(`{"count":1,"previousCount":2}`)
	d.outage(id, from, from.Add(time.Minute))
	count(`{"count":2,"previousCount":2}`)
}

// A monitor counts in the change only with data from the first bucket of the previous window: the
// single bad hour of a younger one must not look like the 30 days before.
func TestOverviewChangeNeedsWholePrevious(t *testing.T) {
	since := time.Date(2026, 1, 9, 12, 0, 0, 0, time.UTC) // of the window before the last 30 days
	for _, c := range []struct {
		name   string
		oldest time.Time
		want   bool
	}{
		{"30 days and 2 hours", overviewNow.Add(-30*day - 2*time.Hour), false},
		{"40 days", overviewNow.Add(-40 * day), false},
		{"first hour after the first bucket", since.Add(day), false},
		{"last hour of the first bucket", since.Add(day - time.Hour), true},
		{"70 days", overviewNow.Add(-70 * day), true},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := newOverviewDB(t)
			id := d.monitor("web", "http")
			d.hour(id, c.oldest, 1, 1, 900)
			if c.oldest.Before(since) {
				d.hour(id, since, 1, 1, 900)
			}
			d.hour(id, overviewNow, 1, 0, 100)
			// New monitors with outages of their own.
			for range 9 {
				fresh := d.monitor("new", "http")
				d.hour(fresh, overviewNow, 0, 1, nil)
				d.outage(fresh, overviewNow.Add(-time.Hour), overviewNow)
			}
			o := d.getRange(OverviewRangeN30d)
			change, comparable := noTotals, "null"
			if c.want {
				change, comparable = `{"avgResponseMs":-800,"uptime":50}`, `{"count":0,"previousCount":0}`
			}
			wantJSON(t, "previous", o.Previous, `{"avgResponseMs":900,"uptime":50}`)
			wantJSON(t, "change", o.Change, change)
			wantJSON(t, "comparable", o.Outages.Comparable, comparable)
			wantJSON(t, "count", o.Outages.Count, "9")
		})
	}
}

// After the clock was set back an outage can start in the future.
func TestOverviewOutageAhead(t *testing.T) {
	d := newOverviewDB(t)
	d.outage(d.monitor("web", "http"), overviewNow.Add(3*time.Hour), time.Time{})
	o := d.get()
	wantJSON(t, "outages", o.Outages, `{"comparable":null,"count":1,"longestSeconds":0,"monitors":1,"ongoing":1}`)
	wantJSON(t, "last point", o.Points[23].Outages, "1")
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
	}{{2 * time.Hour, 2, 1}, {47*time.Hour + 30*time.Minute, 1, 1}} {
		if _, err := c.store().W.ExecContext(context.Background(), "INSERT INTO heartbeats_10m VALUES (?, ?, ?, ?, 0, NULL, NULL, NULL, 0)", m.Id, floorMs(now.Add(-r.ago), 10*time.Minute), r.up, r.down); err != nil {
			t.Fatal(err)
		}
	}
	var o Overview
	if code := c.do("GET", "/overview", nil, &o).StatusCode; code != 200 {
		t.Fatalf("overview = %d", code)
	}
	wantJSON(t, "current", o.Current, `{"avgResponseMs":null,"uptime":66.67}`) // as uptime24h
	wantJSON(t, "change", o.Change, `{"avgResponseMs":null,"uptime":16.67}`)
	if o.Range != OverviewRangeN24h || len(o.Points) != 24 {
		t.Errorf("default range = %s with %d points, want 24h with 24", o.Range, len(o.Points))
	}
	if code := c.do("GET", "/overview?range=30d", nil, &o).StatusCode; code != 200 || o.Range != OverviewRangeN30d {
		t.Errorf("30d = %d, %s", code, o.Range)
	}
	for _, bad := range []string{"1y", "", "7d&range=30d"} {
		if code := c.do("GET", "/overview?range="+bad, nil, nil).StatusCode; code != 422 {
			t.Errorf("range %q = %d, want 422", bad, code)
		}
	}
}

func TestOverviewFullMonth(t *testing.T) {
	d := newOverviewDB(t)
	for range 10 {
		d.monitor("m", "http")
	}
	for table, step := range map[string]time.Duration{"heartbeats_10m": 10 * time.Minute, "heartbeats_1h": time.Hour} {
		d.exec(`WITH RECURSIVE b(t) AS (SELECT ? UNION ALL SELECT t - ? FROM b WHERE t > ?)
			INSERT INTO `+table+` SELECT m.id, b.t, 9, 1, 0, m.id, m.id, m.id, 0 FROM monitors m CROSS JOIN b`,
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
