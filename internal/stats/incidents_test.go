package stats

import (
	"context"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/monitor"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

type incidentDB struct {
	t    *testing.T
	path string
	*store.Store
	state map[int64]monitor.State
}

func (d *incidentDB) monitor(name string) int64 {
	d.t.Helper()
	m, err := d.CreateMonitor(context.Background(), store.CreateMonitorParams{Name: name, Type: "http", IntervalS: 60, TimeoutS: 10, Status: "pending", Tags: "[]", Config: "{}"})
	if err != nil {
		d.t.Fatal(err)
	}
	return m.ID
}

// check runs one check result through the engine and the writer, as the runner does.
func (d *incidentDB) check(id int64, at int64, ok bool, msg string) {
	out := monitor.Next(d.state[id], monitor.Config{}, monitor.Result{OK: ok})
	d.state[id] = out.State
	run(d.Store, Beat{MonitorID: id, Time: time.UnixMilli(at), Status: out.State.Status, Message: msg, StatusChanged: out.StatusChanged, Change: out.Change, Alert: out.Alert})
}

// apply writes a pause or reset, as the runner does.
func (d *incidentDB) apply(id int64, at int64, out monitor.Outcome) {
	d.t.Helper()
	if err := InsertChange(context.Background(), d.Queries, id, time.UnixMilli(at), *out.Change, nil); err != nil {
		d.t.Fatal(err)
	}
	d.state[id] = out.State
}

func (d *incidentDB) restart(id int64) {
	d.t.Helper()
	_ = d.Close()
	d.Store = open(d.t, d.path)
	m, err := d.GetMonitor(context.Background(), id)
	if err != nil {
		d.t.Fatal(err)
	}
	if d.state[id], err = LoadState(context.Background(), d.Queries, m); err != nil {
		d.t.Fatal(err)
	}
}

// want compares the incidents, newest first, as "name start-end reason cause".
func (d *incidentDB) want(want ...string) {
	d.t.Helper()
	rows, err := d.ListIncidents(context.Background(), store.ListIncidentsParams{BeforeAt: math.MaxInt64, BeforeID: math.MaxInt64, AnyState: 1, Max: 100})
	if err != nil {
		d.t.Fatal(err)
	}
	got := make([]string, len(rows))
	for i, r := range rows {
		end := ""
		if r.EndedAt != nil {
			end = fmt.Sprint(*r.EndedAt)
			if r.EndReason != nil {
				end += " " + *r.EndReason
			}
		}
		got[i] = fmt.Sprintf("%s %d-%s %s", r.MonitorName, r.StartedAt, end, *r.Cause)
	}
	if g, w := strings.Join(got, "\n"), strings.Join(want, "\n"); g != w {
		d.t.Errorf("incidents:\n%s\nwant:\n%s", g, w)
	}
}

func TestIncidents(t *testing.T) {
	for name, tc := range map[string]struct {
		do   func(d *incidentDB, a, b int64)
		want []string
	}{
		"flapping": {func(d *incidentDB, a, _ int64) {
			for i := range int64(3) {
				d.check(a, 100+20*i, false, fmt.Sprint("fail ", i))
				d.check(a, 110+20*i, true, "")
			}
		}, []string{"a 140-150 recovered fail 2", "a 120-130 recovered fail 1", "a 100-110 recovered fail 0"}},
		"ongoing keeps its first cause": {func(d *incidentDB, a, _ int64) {
			d.check(a, 100, false, "first")
			d.check(a, 200, false, "second")
		}, []string{"a 100- first"}},
		"paused during an outage": {func(d *incidentDB, a, _ int64) {
			d.check(a, 100, false, "x")
			d.apply(a, 150, monitor.Pause(d.state[a]))
			d.apply(a, 160, monitor.Reset(d.state[a]))
			d.check(a, 170, false, "still broken")
		}, []string{"a 170- still broken", "a 100-150 paused x"}},
		"settings changed during an outage": {func(d *incidentDB, a, _ int64) {
			d.check(a, 100, false, "x")
			d.apply(a, 150, monitor.Reset(d.state[a]))
			d.check(a, 160, true, "")
		}, []string{"a 100-150 edited x"}},
		"status added later ends it": {func(d *incidentDB, a, _ int64) {
			d.check(a, 100, false, "x")
			d.apply(a, 150, monitor.Outcome{Change: &monitor.Change{Status: "new"}})
		}, []string{"a 100-150 x"}},
		"restart mid-outage": {func(d *incidentDB, a, _ int64) {
			d.check(a, 100, false, "x")
			d.restart(a)
			d.check(a, 200, false, "y")
			d.restart(a)
			d.check(a, 300, true, "")
		}, []string{"a 100-300 recovered x"}},
		"two monitors interleaved": {func(d *incidentDB, a, b int64) {
			d.check(a, 100, false, "x")
			d.check(b, 110, false, "y")
			d.check(a, 120, true, "")
			d.check(a, 130, false, "z")
			d.check(b, 140, true, "")
		}, []string{"a 130- z", "b 110-140 recovered y", "a 100-120 recovered x"}},
		"identical timestamps": {func(d *incidentDB, a, b int64) {
			d.check(a, 100, false, "x")
			d.check(b, 100, false, "y")
			d.check(a, 100, true, "")
			d.check(a, 100, false, "z")
		}, []string{"a 100- z", "b 100- y", "a 100-100 recovered x"}},
		"monitor deleted": {func(d *incidentDB, a, b int64) {
			d.check(a, 100, false, "x")
			d.check(b, 110, false, "y")
			if _, err := d.DeleteMonitor(context.Background(), a); err != nil {
				d.t.Fatal(err)
			}
		}, []string{"b 110- y"}},
		// The writer can lose the change back to up when the database fails for long.
		"down twice": {func(d *incidentDB, a, _ int64) {
			d.check(a, 100, false, "x")
			d.state[a] = monitor.State{Status: monitor.Up, LastConfirmed: monitor.Up}
			d.check(a, 200, false, "y")
		}, []string{"a 100- x"}},
		"clock set back": {func(d *incidentDB, a, _ int64) {
			d.check(a, 100, false, "x")
			d.check(a, 50, true, "")
		}, []string{"a 100-100 recovered x"}},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "t.db")
			d := &incidentDB{t: t, path: path, Store: open(t, path), state: map[int64]monitor.State{}}
			defer func() { _ = d.Close() }()
			tc.do(d, d.monitor("a"), d.monitor("b"))
			d.want(tc.want...)
		})
	}
}
