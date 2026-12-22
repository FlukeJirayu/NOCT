package stats

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/monitor"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func ptr[T any](v T) *T { return &v }

func open(t *testing.T, path string) *store.Store {
	t.Helper()
	st, err := store.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// run writes beats through a fresh Writer and flushes it.
func run(st *store.Store, beats ...Beat) {
	w := NewWriter(st, quiet, nil)
	go w.Run()
	for _, b := range beats {
		w.Add(b)
	}
	w.Close()
}

// Restarting in the middle of a bucket adds to it instead of overwriting it.
func TestRestartMidBucketKeepsRollup(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "t.db")
	st := open(t, path)
	m, err := st.CreateMonitor(ctx, store.CreateMonitorParams{Name: "x", Type: "http", IntervalS: 60, TimeoutS: 10, Status: "pending", Tags: "[]", Config: "{}"})
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 12, 21, 10, 20, 0, 0, time.UTC) // start of a 10m bucket
	beat := func(min int, s monitor.Status, ms *int) Beat {
		return Beat{MonitorID: m.ID, Time: base.Add(time.Duration(min) * time.Minute), Status: s, ResponseMs: ms}
	}

	run(st, beat(0, monitor.Up, ptr(100)), beat(1, monitor.Up, ptr(300)), beat(2, monitor.Down, nil))
	_ = st.Close()

	st = open(t, path) // restart
	defer func() { _ = st.Close() }()
	// The nil-time up beat (upsideDown on a failed connection) must not wipe the stats.
	run(st, beat(3, monitor.Up, ptr(200)), beat(4, monitor.Pending, ptr(900)), beat(5, monitor.Up, nil))

	rows, err := st.ListRollup10m(ctx, store.ListRollup10mParams{MonitorID: m.ID, Bucket: 0, Bucket_2: 1 << 62, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("10m rows = %d, want 1", len(rows))
	}
	r := rows[0]
	if r.Bucket != base.UnixMilli() || r.Up != 4 || r.Down != 2 || r.AvgMs == nil || *r.AvgMs != 200 || *r.MinMs != 100 || *r.MaxMs != 300 {
		t.Errorf("10m row = %+v avg=%v min=%v max=%v, want up 4 down 2 avg 200 min 100 max 300", r, *r.AvgMs, *r.MinMs, *r.MaxMs)
	}
	hours, err := st.ListRollup1h(ctx, store.ListRollup1hParams{MonitorID: m.ID, Bucket: 0, Bucket_2: 1 << 62, Limit: 10})
	if err != nil || len(hours) != 1 || hours[0].Bucket != base.Truncate(time.Hour).UnixMilli() || hours[0].Up+hours[0].Down != 6 {
		t.Errorf("1h rows = %+v err %v", hours, err)
	}
}

func TestBeatWritesStatusAndChange(t *testing.T) {
	ctx := context.Background()
	st := open(t, filepath.Join(t.TempDir(), "t.db"))
	defer func() { _ = st.Close() }()
	m, err := st.CreateMonitor(ctx, store.CreateMonitorParams{Name: "x", Type: "http", IntervalS: 60, TimeoutS: 10, Status: "up", Tags: "[]", Config: "{}"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	run(st, Beat{
		MonitorID: m.ID, Time: now, Status: monitor.Down, Message: "HTTP 503 - Service Unavailable", Retries: 2,
		StatusChanged: true, Change: &monitor.Change{Status: monitor.Down, Previous: monitor.Up},
	})

	got, _ := st.GetMonitor(ctx, m.ID)
	c, err := st.LatestStatusChange(ctx, m.ID)
	if err != nil || got.Status != "down" || c.Status != "down" || *c.PreviousStatus != "up" || *c.Message != "HTTP 503 - Service Unavailable" {
		t.Errorf("monitor status %q, change %+v err %v", got.Status, c, err)
	}
	hb, err := st.LatestHeartbeat(ctx, m.ID)
	if err != nil || hb.Retries != 2 || hb.ResponseMs != nil || hb.Time != now.UnixMilli() {
		t.Errorf("heartbeat %+v err %v", hb, err)
	}
}

// Beats are flushed by the 1s ticker without waiting for 100 of them.
func TestFlushOnTick(t *testing.T) {
	ctx := context.Background()
	st := open(t, filepath.Join(t.TempDir(), "t.db"))
	defer func() { _ = st.Close() }()
	m, _ := st.CreateMonitor(ctx, store.CreateMonitorParams{Name: "x", Type: "http", IntervalS: 60, TimeoutS: 10, Status: "up", Tags: "[]", Config: "{}"})
	w := NewWriter(st, quiet, nil)
	go w.Run()
	defer w.Close()
	w.Add(Beat{MonitorID: m.ID, Time: time.Now(), Status: monitor.Up, ResponseMs: ptr(5)})
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := store.New(st.R).LatestHeartbeat(ctx, m.ID); err == nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Error("beat not written within 3s")
}

// State after restart.
func TestLoadState(t *testing.T) {
	ctx := context.Background()
	st := open(t, filepath.Join(t.TempDir(), "t.db"))
	defer func() { _ = st.Close() }()
	mk := func(status string) store.Monitor {
		m, err := st.CreateMonitor(ctx, store.CreateMonitorParams{Name: "x", Type: "http", IntervalS: 60, TimeoutS: 10, Status: status, Tags: "[]", Config: "{}"})
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	t0 := time.Now().Add(-time.Hour)
	at := func(s int) time.Time { return t0.Add(time.Duration(s) * time.Second) }

	fresh := mk("pending")

	// Failing within retries, then a PUT reset it while pending.
	resetPending := mk("pending")
	run(st,
		Beat{MonitorID: resetPending.ID, Time: at(0), Status: monitor.Up, Change: &monitor.Change{Status: monitor.Up, Previous: monitor.Pending}},
		Beat{MonitorID: resetPending.ID, Time: at(60), Status: monitor.Pending, Retries: 1, StatusChanged: true},
	)
	if err := InsertChange(ctx, st.Queries, resetPending.ID, at(70), *monitor.Reset(monitor.State{Status: monitor.Pending, LastConfirmed: monitor.Up, Retries: 1}).Change, nil); err != nil {
		t.Fatal(err)
	}

	down := mk("down")
	run(st,
		Beat{MonitorID: down.ID, Time: at(0), Status: monitor.Down, Retries: 3, StatusChanged: true, Change: &monitor.Change{Status: monitor.Down, Previous: monitor.Up}},
		Beat{MonitorID: down.ID, Time: at(60), Status: monitor.Down, Retries: 4, DownCount: 1},
	)

	// Was down, then paused and resumed: counters and lastConfirmed are cleared.
	resumed := mk("pending")
	run(st, Beat{MonitorID: resumed.ID, Time: at(0), Status: monitor.Down, Retries: 5, DownCount: 2, Change: &monitor.Change{Status: monitor.Down, Previous: monitor.Up}})
	if err := InsertChange(ctx, st.Queries, resumed.ID, at(10), monitor.Change{Status: monitor.Paused, Previous: monitor.Down}, nil); err != nil {
		t.Fatal(err)
	}
	if err := InsertChange(ctx, st.Queries, resumed.ID, at(20), monitor.Change{Status: monitor.Pending, Previous: monitor.Paused}, nil); err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		name string
		m    store.Monitor
		want monitor.State
	}{
		{"never checked", fresh, monitor.State{Status: monitor.Pending}},
		{"down, counters from latest beat", down, monitor.State{Status: monitor.Down, LastConfirmed: monitor.Down, Retries: 4, DownCount: 1}},
		{"resumed after the last beat", resumed, monitor.State{Status: monitor.Pending}},
		{"reset while pending", resetPending, monitor.State{Status: monitor.Pending}},
	} {
		got, err := LoadState(ctx, st.Queries, c.m)
		if err != nil || got != c.want {
			t.Errorf("%s: %+v err %v, want %+v", c.name, got, err, c.want)
		}
	}
}
