package runner

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/check"
	"github.com/FlukeJirayu/NOCT/internal/notify"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

// The oracle below is written from what the README promises, over plain intervals of time and
// the list of checks that the target saw. It shares no code with the engine, the runner or the
// maintenance package.

// probed is one check as the target saw it.
type probed struct {
	start, end time.Time
	ok, cut    bool // cut: Noct stopped during it
}

// planned is one version of a window: what was stored from one moment to another.
type planned struct {
	from, to   time.Time // to is zero while it is stored
	start, end time.Time // one-time; or, with daily set, the first occurrence
	daily      bool
	target     string
	tag        string
	ids        []int64
}

type subject struct {
	row     store.Monitor
	checks  []probed
	paused  []time.Time // pause, resume, pause, ...
	edited  []time.Time // other check settings: the monitor starts over
	tagged  []tagging
	outages []span // when the target does not answer
}

type tagging struct {
	from time.Time
	tag  string
}
type span struct{ from, to time.Time }

func (p planned) edges(until time.Time) []time.Time {
	e := []time.Time{p.from, p.start, p.end}
	if !p.to.IsZero() {
		e = append(e, p.to)
	}
	for d := 24 * time.Hour; p.daily && p.start.Add(d).Before(until); d += 24 * time.Hour {
		e = append(e, p.start.Add(d), p.end.Add(d))
	}
	return e
}

func (p planned) activeAt(t time.Time) bool {
	if t.Before(p.from) || !p.to.IsZero() && !t.Before(p.to) || t.Before(p.start) {
		return false
	}
	since := t.Sub(p.start)
	if p.daily {
		since %= 24 * time.Hour
	}
	return since < p.end.Sub(p.start)
}

func (m *subject) tagAt(t time.Time) (tag string) {
	for _, g := range m.tagged {
		if !g.from.After(t) {
			tag = g.tag
		}
	}
	return tag
}

func (m *subject) covered(plan []planned, t time.Time) bool {
	return slices.ContainsFunc(plan, func(p planned) bool {
		return p.activeAt(t) && (p.target == "all" || p.target == "tag" && m.tagAt(t) == p.tag || p.target == "monitors" && slices.Contains(p.ids, m.row.ID))
	})
}

type expected struct {
	alerts, incidents []string
	status            string
	up, down, planned int
	ends              []time.Time // when maintenance ended
}

func (p planned) String() string {
	return fmt.Sprintf("%s to %s daily=%v %s %s %v", stamp(p.start), stamp(p.end), p.daily, p.target, p.tag, p.ids)
}

func stamp(t time.Time) string { return t.UTC().Format("01-02 15:04:05.000") }

// expect replays the checks of m up to now.
func (m *subject) expect(plan []planned, now time.Time) expected {
	var x expected
	type event struct {
		at    time.Time
		kind  int // 0 window ended, 1 pause or resume, 2 check done, 3 edited
		check probed
	}
	var events []event
	var at []time.Time
	for _, p := range plan {
		at = append(at, p.edges(now)...)
	}
	for _, g := range m.tagged {
		at = append(at, g.from)
	}
	for _, e := range at {
		if !e.After(now) && m.covered(plan, e.Add(-1)) && !m.covered(plan, e) {
			events = append(events, event{at: e})
			x.ends = append(x.ends, e)
		}
	}
	for _, p := range m.paused {
		events = append(events, event{at: p, kind: 1})
	}
	for _, e := range m.edited {
		events = append(events, event{at: e, kind: 3})
	}
	for _, c := range m.checks {
		if !c.cut {
			events = append(events, event{at: c.end, kind: 2, check: c})
		}
	}
	slices.SortStableFunc(events, func(a, b event) int { return cmp.Or(a.at.Compare(b.at), cmp.Compare(a.kind, b.kind)) })

	var paused, told bool // told: the user has had a down alert and nothing after it
	var failures, sinceAlert int
	last := "" // the last check: "", "pass" or "fail"
	var interrupted, openedAt time.Time
	for _, e := range events {
		switch e.kind {
		case 0:
			failures, sinceAlert, interrupted = 0, 0, e.at
		case 1, 3:
			if e.kind == 1 {
				paused = !paused
			}
			if told {
				x.incidents = append(x.incidents, stamp(openedAt)+map[int]string{1: " paused", 3: " edited"}[e.kind])
			}
			told, failures, sinceAlert, last, interrupted = false, 0, 0, "", e.at
		case 2:
			c := e.check
			if c.start.Before(interrupted) || paused {
				continue // the window ended, or somebody paused or resumed, during the check
			}
			inside := m.covered(plan, c.end)
			alert := func(kind string) { x.alerts = append(x.alerts, kind+" "+stamp(c.start)) }
			switch {
			case inside:
				x.planned++
			case c.ok:
				x.up++
			default:
				x.down++
			}
			if c.ok {
				if told {
					alert("monitor.up")
					x.incidents = append(x.incidents, stamp(openedAt)+" recovered "+stamp(c.start))
				}
				told, failures, sinceAlert, last = false, 0, 0, "pass"
				continue
			}
			last = "fail"
			if inside {
				continue
			}
			failures++
			if !told {
				if failures > int(m.row.Retries) {
					told, sinceAlert, openedAt = true, 0, c.start
					alert("monitor.down")
				}
			} else if sinceAlert++; m.row.ResendEvery > 0 && sinceAlert == int(m.row.ResendEvery) {
				alert("monitor.still_down")
				sinceAlert = 0
			}
		}
	}
	if told {
		x.incidents = append(x.incidents, stamp(openedAt)+" open")
	}
	switch {
	case paused:
		x.status = "paused"
	case last == "pass":
		x.status = "up"
	case last == "fail" && m.covered(plan, now):
		x.status = "maintenance"
	case told:
		x.status = "down"
	default:
		x.status = "pending"
	}
	return x
}

func TestMaintenanceRandomPlays(t *testing.T) {
	t.Parallel()
	// Two that once failed: a window that starts right after another. Then 15 others, about a second
	// each with -race; PLAYS=2000 looks harder, and SEED=100000 elsewhere.
	seeds := []uint64{100742, 103683}
	plays, base := 15, uint64(0)
	if n, err := strconv.Atoi(os.Getenv("PLAYS")); err == nil {
		plays = n
	}
	if n, err := strconv.ParseUint(os.Getenv("SEED"), 10, 64); err == nil {
		base = n
	}
	for i := range plays {
		seeds = append(seeds, base+uint64(i))
	}
	begin := time.Now()
	var checks, alerts, ends int
	for _, seed := range seeds {
		dir := t.TempDir()
		synctest.Test(t, func(t *testing.T) {
			c, a, e := play(t, seed, filepath.Join(dir, "t.db"))
			checks, alerts, ends = checks+c, alerts+a, ends+e
		})
		if t.Failed() {
			t.Fatalf("SEED=%d", seed)
		}
	}
	t.Logf("%d plays, %d checks, %d alerts, %d ends of maintenance in %v", len(seeds), checks, alerts, ends, time.Since(begin).Round(time.Millisecond))
}

func play(t *testing.T, seed uint64, path string) (nChecks, nAlerts, nEnds int) {
	ctx := context.Background()
	rng := rand.New(rand.NewPCG(seed, 7))
	start := time.Now()
	length := 90 * time.Minute
	if rng.IntN(6) == 0 {
		length = 50 * time.Hour // for the daily windows
	}
	span1 := func(from, to int) time.Duration { return time.Duration(from+rng.IntN(to-from)) * time.Second }

	// A check ends 137 µs off the time it started and every action happens at its own number of
	// µs off the millisecond, so no two things that matter happen at once: either order is right.
	const maxLatency = 3 * time.Second
	var mu sync.Mutex
	latencies := rand.New(rand.NewPCG(seed, 8)) // guarded by mu, unlike rng
	subjects := map[int64]*subject{}
	probe := func(ctx context.Context, cfg check.Config, _ time.Duration) check.Result {
		mu.Lock()
		m := subjects[int64(cfg.TCP.Port)]
		at := time.Now()
		ok := !slices.ContainsFunc(m.outages, func(s span) bool { return !at.Before(s.from) && at.Before(s.to) })
		latency := time.Duration(latencies.IntN(int(maxLatency/time.Millisecond)))*time.Millisecond + 137*time.Microsecond
		mu.Unlock()
		cut := false
		select {
		case <-time.After(latency):
		case <-ctx.Done():
			cut = true
		}
		mu.Lock()
		m.checks = append(m.checks, probed{start: at, end: time.Now(), ok: ok, cut: cut})
		mu.Unlock()
		return check.Result{OK: ok, ResponseMs: new(int(latency / time.Millisecond))}
	}

	st, r, w, stop := bootWith(t, path, probe)
	channel, err := st.CreateNotification(ctx, store.CreateNotificationParams{Name: "d", Type: "discord", Config: "{}"})
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(err)
	tags := []string{"a", "b"}
	var ids []int64
	time.Sleep(500 * time.Microsecond)
	for i := range 1 + rng.IntN(3) {
		tag := tags[rng.IntN(2)]
		p := store.CreateMonitorParams{Name: fmt.Sprint(i), Type: "tcp", IntervalS: int64(20 + rng.IntN(100)), TimeoutS: 10, Status: "pending",
			Retries: int64(rng.IntN(3)), ResendEvery: int64(rng.IntN(3)), Tags: `["` + tag + `"]`, Config: fmt.Sprintf(`{"host":"h","port":%d}`, i+1)}
		if length > 2*time.Hour {
			p.IntervalS *= 20
		}
		if rng.IntN(2) == 0 {
			p.RetryIntervalS = new(int64(10 + rng.IntN(20)))
		}
		row, err := st.CreateMonitor(ctx, p)
		must(err)
		must(st.AddMonitorNotification(ctx, store.AddMonitorNotificationParams{MonitorID: row.ID, NotificationID: channel.ID}))
		m := &subject{row: row, tagged: []tagging{{start, tag}}}
		for at := start.Add(span1(0, int(length/time.Second)/4)); at.Before(start.Add(length)); at = at.Add(span1(30, int(length/time.Second)/4)) {
			down := span1(10, int(length/time.Second)/4)
			m.outages = append(m.outages, span{at, at.Add(down)})
			at = at.Add(down)
		}
		mu.Lock()
		subjects[row.ID] = m // the first ids are 1, 2, 3, as are the ports
		mu.Unlock()
		must(r.Added(row))
		ids = append(ids, row.ID)
	}

	var plan []planned
	current := map[int64]int{} // window id to its version in plan
	var script []string
	note := func(format string, args ...any) {
		script = append(script, stamp(time.Now())+" "+fmt.Sprintf(format, args...))
	}
	type fields struct {
		planned
		row store.MaintenanceWindow
	}
	draw := func() fields {
		now := time.Now()
		p := planned{from: now, target: []string{"all", "tag", "monitors"}[rng.IntN(3)]}
		f := fields{row: store.MaintenanceWindow{Name: "w", Target: p.target}}
		switch p.target {
		case "tag":
			p.tag = tags[rng.IntN(2)]
			f.row.Tag = &p.tag
		case "monitors":
			p.ids = slices.DeleteFunc(slices.Clone(ids), func(int64) bool { return rng.IntN(2) == 0 })
		}
		if rng.IntN(4) == 0 {
			p.daily = true
			p.start = now.UTC().Truncate(time.Minute).Add(time.Duration(1+rng.IntN(20)) * time.Minute)
			minutes := 1 + rng.IntN(25)
			p.end = p.start.Add(time.Duration(minutes) * time.Minute)
			f.row.Kind, f.row.Zone, f.row.DurationMin = "weekly", new("UTC"), new(int64(minutes))
			f.row.StartTime = new(p.start.Format("15:04"))
			f.row.Days = new(`["mon","tue","wed","thu","fri","sat","sun"]`)
		} else {
			p.start = now.Truncate(time.Millisecond).Add(time.Duration(rng.IntN(3)) * span1(0, 900)) // or at once
			p.end = p.start.Add(span1(1, 1500))
			f.row.Kind, f.row.StartsAt, f.row.EndsAt = "once", new(p.start.UnixMilli()), new(p.end.UnixMilli())
		}
		f.planned = p
		return f
	}
	link := func(id int64, monitors []int64) {
		must(st.ClearMaintenanceMonitors(ctx, id))
		for _, m := range monitors {
			must(st.AddMaintenanceMonitor(ctx, store.AddMaintenanceMonitorParams{WindowID: id, MonitorID: m}))
		}
	}
	pick := func() (int64, bool) {
		var list []int64
		for id := range current {
			list = append(list, id)
		}
		if len(list) == 0 {
			return 0, false
		}
		slices.Sort(list)
		return list[rng.IntN(len(list))], true
	}

	verify := func() {
		t.Helper()
		synctest.Wait()
		must(w.Sync())
		now := time.Now()
		nChecks, nAlerts, nEnds = 0, 0, 0
		for _, id := range ids {
			m := subjects[id]
			mu.Lock()
			want := m.expect(plan, now)
			nChecks += len(m.checks)
			mu.Unlock()
			nAlerts += len(want.alerts)
			nEnds += len(want.ends)
			got := expected{alerts: query(t, st, `SELECT payload FROM notify_jobs WHERE json_extract(payload, '$.monitor.id') = ? ORDER BY id`, id)}
			for i, p := range got.alerts {
				var e notify.Event
				must(json.Unmarshal([]byte(p), &e))
				got.alerts[i] = e.Event + " " + stamp(e.Time)
			}
			for _, i := range query(t, st, `SELECT json_array(started_at, ended_at, end_reason) FROM incidents WHERE monitor_id = ? ORDER BY started_at`, id) {
				var v []any
				must(json.Unmarshal([]byte(i), &v))
				s := stamp(time.UnixMilli(int64(v[0].(float64))))
				switch {
				case v[1] == nil:
					s += " open"
				case v[2] == "recovered":
					s += " recovered " + stamp(time.UnixMilli(int64(v[1].(float64))))
				default:
					s += " " + v[2].(string)
				}
				got.incidents = append(got.incidents, s)
			}
			got.status = query(t, st, "SELECT status FROM monitors WHERE id = ?", id)[0]
			fail := func(what string, got, want any) {
				t.Errorf("seed %d, monitor %d at %s: %s\n got %v\nwant %v\n%s", seed, id, stamp(now), what, got, want, strings.Join(script, "\n"))
			}
			if !slices.Equal(got.alerts, want.alerts) {
				fail("alerts", got.alerts, want.alerts)
			}
			if !slices.Equal(got.incidents, want.incidents) {
				fail("incidents", got.incidents, want.incidents)
			}
			if got.status != want.status {
				fail("status", got.status, want.status)
			}
			for _, table := range []string{"heartbeats_10m", "heartbeats_1h"} {
				counts := query(t, st, "SELECT coalesce(sum(up), 0) || ' ' || coalesce(sum(down), 0) || ' ' || coalesce(sum(maintenance), 0) FROM "+table+" WHERE monitor_id = ?", id)[0]
				if w := fmt.Sprintln(want.up, want.down, want.planned); counts != strings.TrimSpace(w) {
					fail(table, counts, w)
				}
			}
			if t.Failed() {
				t.FailNow()
			}
		}
	}

	stopped := []span{} // when Noct was not running
	for i := 1; time.Since(start) < length; i++ {
		time.Sleep(time.Until(time.Now().Truncate(time.Millisecond).Add(span1(1, int(length/time.Second)/12) + time.Duration(500+i)*time.Microsecond)))
		verify()
		now := time.Now()
		switch rng.IntN(10) {
		case 0, 1, 2: // a new window
			f := draw()
			row, err := st.CreateMaintenanceWindow(ctx, store.CreateMaintenanceWindowParams{Name: "w", Target: f.row.Target, Tag: f.row.Tag, Kind: f.row.Kind,
				StartsAt: f.row.StartsAt, EndsAt: f.row.EndsAt, Days: f.row.Days, StartTime: f.row.StartTime, DurationMin: f.row.DurationMin, Zone: f.row.Zone})
			must(err)
			link(row.ID, f.ids)
			current[row.ID] = len(plan)
			plan = append(plan, f.planned)
			note("create %d %v", row.ID, f.planned)
			must(r.ReloadMaintenance(ctx))
		case 3: // edit
			if id, ok := pick(); ok {
				f := draw()
				_, err := st.UpdateMaintenanceWindow(ctx, store.UpdateMaintenanceWindowParams{ID: id, Name: "w", Target: f.row.Target, Tag: f.row.Tag, Kind: f.row.Kind,
					StartsAt: f.row.StartsAt, EndsAt: f.row.EndsAt, Days: f.row.Days, StartTime: f.row.StartTime, DurationMin: f.row.DurationMin, Zone: f.row.Zone})
				must(err)
				link(id, f.ids)
				plan[current[id]].to = now
				current[id] = len(plan)
				plan = append(plan, f.planned)
				note("edit %d %v", id, f.planned)
				must(r.ReloadMaintenance(ctx))
			}
		case 4: // end now
			if id, ok := pick(); ok && plan[current[id]].activeAt(now) {
				p := plan[current[id]]
				must(st.EndMaintenanceWindow(ctx, store.EndMaintenanceWindowParams{At: now.UnixMilli(), ID: id}))
				plan[current[id]].to = now
				if p.daily {
					for !p.start.After(now) {
						p.start, p.end = p.start.Add(24*time.Hour), p.end.Add(24*time.Hour)
					}
					p.from = now
					current[id] = len(plan)
					plan = append(plan, p)
				} else {
					delete(current, id)
				}
				note("end %d", id)
				must(r.ReloadMaintenance(ctx))
			}
		case 5: // delete
			if id, ok := pick(); ok {
				_, err := st.DeleteMaintenanceWindow(ctx, id)
				must(err)
				plan[current[id]].to = now
				delete(current, id)
				note("delete %d", id)
				must(r.ReloadMaintenance(ctx))
			}
		case 6: // pause or resume
			id := ids[rng.IntN(len(ids))]
			m := subjects[id]
			note("pause or resume %d", id)
			if len(m.paused)%2 == 0 {
				must(r.Pause(ctx, id))
			} else {
				must(r.Resume(ctx, id))
			}
			mu.Lock()
			m.paused = append(m.paused, now)
			mu.Unlock()
		case 7: // another tag
			m := subjects[ids[rng.IntN(len(ids))]]
			g := tagging{now, tags[rng.IntN(2)]}
			row := m.row
			row.Tags = `["` + g.tag + `"]`
			note("tag %d %s", row.ID, g.tag)
			mu.Lock()
			m.tagged = append(m.tagged, g)
			mu.Unlock()
			_, err := st.W.Exec("UPDATE monitors SET tags = ? WHERE id = ?", row.Tags, row.ID)
			must(err)
			must(r.Updated(ctx, row, false))
		case 8: // edit the check settings, which does nothing to a paused monitor
			m := subjects[ids[rng.IntN(len(ids))]]
			if len(m.paused)%2 == 0 {
				note("edit monitor %d", m.row.ID)
				mu.Lock()
				m.edited = append(m.edited, now)
				row := m.row
				row.Tags = `["` + m.tagAt(now) + `"]`
				mu.Unlock()
				must(r.Updated(ctx, row, true))
			}
		case 9: // restart
			stop()
			down := time.Duration(rng.IntN(3)) * span1(0, 1200)
			time.Sleep(down)
			note("restart after %v", down)
			st, r, w, stop = bootWith(t, path, probe)
			stopped = append(stopped, span{now, time.Now()})
		}
		verify()
	}
	defer stop()

	// Promptly: a check starts as soon as maintenance ends, or Noct is back, or the check that
	// was running then is over.
	for _, id := range ids {
		m := subjects[id]
		for _, e := range m.expect(plan, time.Now()).ends {
			from, limit := e, maxLatency+time.Millisecond
			for _, s := range stopped {
				if !from.Before(s.from) && !from.After(s.to) {
					from = s.to
				}
			}
			paused := 0
			for _, p := range m.paused {
				if !p.After(from) {
					paused++
				} else if p.Sub(from) < limit {
					paused = 1 // or is about to be
					break
				}
			}
			soon := slices.ContainsFunc(stopped, func(s span) bool { return s.from.After(e) && s.from.Sub(e) < limit })
			if paused%2 == 1 || soon || m.covered(plan, from) || // or Noct came back inside another window
				time.Since(from) < limit {
				continue
			}
			if !slices.ContainsFunc(m.checks, func(c probed) bool { return !c.start.Before(from) && c.start.Sub(from) < limit }) {
				t.Errorf("seed %d, monitor %d: no check right after maintenance ended at %s\n%s", seed, id, stamp(e), strings.Join(script, "\n"))
			}
		}
	}
	return nChecks, nAlerts, nEnds
}

func query(t *testing.T, st *store.Store, sql string, id int64) []string {
	t.Helper()
	rows, err := st.R.Query(sql, id)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}
