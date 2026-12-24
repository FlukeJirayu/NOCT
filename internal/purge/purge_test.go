package purge

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/monitor"
	"github.com/FlukeJirayu/NOCT/internal/stats"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func setup(t *testing.T) (*store.Store, func(name string) int64) {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st, func(name string) int64 {
		m, err := st.CreateMonitor(context.Background(), store.CreateMonitorParams{Name: name, Type: "http", IntervalS: 60, TimeoutS: 10, Status: "up", Tags: "[]", Config: "{}"})
		if err != nil {
			t.Fatal(err)
		}
		return m.ID
	}
}

func count(t *testing.T, st *store.Store, table string, id int64) (n int) {
	t.Helper()
	if err := st.R.QueryRow("SELECT count(*) FROM "+table+" WHERE monitor_id = ?", id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestRetentionAndDeleted(t *testing.T) {
	ctx := context.Background()
	st, create := setup(t)
	live, gone := create("live"), create("gone")
	day := 24 * time.Hour
	ago := func(d time.Duration) int64 { return time.Now().Add(-d).UnixMilli() }
	for _, id := range []int64{live, gone} {
		for _, q := range []struct {
			sql string
			at  int64
		}{
			{"INSERT INTO heartbeats_raw VALUES (?, ?, 'up', 1, NULL, 0, 0)", ago(8 * day)},
			{"INSERT INTO heartbeats_raw VALUES (?, ?, 'up', 1, NULL, 0, 0)", ago(day)},
			{"INSERT INTO heartbeats_10m VALUES (?, ?, 1, 0, 0, 1, 1, 1, 0)", ago(31 * day)},
			{"INSERT INTO heartbeats_10m VALUES (?, ?, 1, 0, 0, 1, 1, 1, 0)", ago(29 * day)},
			{"INSERT INTO heartbeats_1h VALUES (?, ?, 1, 0, 0, 1, 1, 1, 0)", ago(367 * day)},
			{"INSERT INTO heartbeats_1h VALUES (?, ?, 1, 0, 0, 1, 1, 1, 0)", ago(300 * day)},
			{"INSERT INTO status_changes VALUES (?, ?, 'up', NULL, NULL)", ago(800 * day)},
			{"INSERT INTO incidents (monitor_id, started_at, alerts_recorded) VALUES (?, ?, 1)", ago(800 * day)}, // ongoing
			{"INSERT INTO incidents (monitor_id, started_at, ended_at, alerts_recorded) VALUES (?1, ?2 - 1000000, ?2, 1)", ago(367 * day)},
			{"INSERT INTO incidents (monitor_id, started_at, ended_at, alerts_recorded) VALUES (?1, 1, ?2, 1)", ago(365 * day)}, // counts from its end
			{"INSERT INTO incident_notifications SELECT id, 1, id, 'n', 'webhook', 'sent' FROM incidents WHERE monitor_id = ?1 AND ended_at < ?2", ago(366 * day)},
		} {
			if _, err := st.W.ExecContext(ctx, q.sql, id, q.at); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := st.DeleteMonitor(ctx, gone); err != nil {
		t.Fatal(err)
	}

	j := New(st, quiet)
	if _, err := j.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	for table, want := range map[string]int{"heartbeats_raw": 1, "heartbeats_10m": 1, "heartbeats_1h": 1, "status_changes": 1, "incidents": 2} {
		if got := count(t, st, table, live); got != want {
			t.Errorf("live %s = %d, want %d", table, got, want)
		}
		if got := count(t, st, table, gone); got != 0 {
			t.Errorf("deleted monitor %s = %d, want 0", table, got)
		}
	}
	var links int
	if err := st.R.QueryRow("SELECT count(*) FROM incident_notifications").Scan(&links); err != nil || links != 0 {
		t.Errorf("%d channels of purged incidents left (%v)", links, err)
	}
	if n, err := j.Pass(ctx); err != nil || n != 0 {
		t.Errorf("second pass = %d, %v; want nothing left", n, err)
	}
}

// Purging a deleted monitor with 1 million heartbeats does not hold up the
// heartbeat writer of the monitors still running. It measures real time, so it needs a quiet
// machine: PURGE_1M=1 go test -run Million ./internal/purge
func TestPurgeMillionDoesNotBlockWriter(t *testing.T) {
	if os.Getenv("PURGE_1M") == "" {
		t.Skip("set PURGE_1M=1 to measure latency; TestPurgeLetsWriterIn covers the default suite")
	}
	maxBatch, maxWrite, _ := purgeWhileWriting(t, 1_000_000)
	if maxBatch > 100*time.Millisecond || maxWrite > 250*time.Millisecond {
		t.Errorf("longest batch %v, longest beat commit %v; want under 100ms and 250ms", maxBatch, maxWrite)
	}
}

// The purge lets the writer in between small batches. On the fake clock SQL takes no time and
// only pauses do, so the result does not depend on how fast the machine is.
func TestPurgeLetsWriterIn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const rows = 20_000
		_, maxWrite, beats := purgeWhileWriting(t, rows)
		if maxWrite != 0 {
			t.Errorf("a beat waited %v: the purge held the write connection during a pause", maxWrite)
		}
		if beats < rows/2000 {
			t.Errorf("%d beats committed while purging %d rows, want at least one per 2000", beats, rows)
		}
	})
}

// purgeWhileWriting purges a deleted monitor's rows while a live monitor writes a beat every
// 20ms. It returns the longest delete batch, the longest beat commit and the beats committed.
func purgeWhileWriting(t *testing.T, rows int) (maxBatch, maxWrite time.Duration, beats int) {
	t.Helper()
	ctx := context.Background()
	st, create := setup(t)
	gone, live := create("gone"), create("live")
	start := time.Now().Add(-6 * 24 * time.Hour).UnixMilli()
	if _, err := st.W.ExecContext(ctx, `WITH RECURSIVE c(x) AS (SELECT 0 UNION ALL SELECT x + 1 FROM c WHERE x < ? - 1)
		INSERT INTO heartbeats_raw SELECT ?, ? + x * 30, 'up', 120, 'HTTP 200', 0, 0 FROM c`, rows, gone, start); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DeleteMonitor(ctx, gone); err != nil {
		t.Fatal(err)
	}

	w := stats.NewWriter(st, quiet, nil)
	go w.Run()
	defer w.Close()
	stop := make(chan struct{})
	worst := make(chan time.Duration)
	go func() { // a running monitor: one beat every 20ms, each waited until committed
		var max time.Duration
		for {
			select {
			case <-stop:
				worst <- max
				return
			case <-time.After(20 * time.Millisecond):
			}
			t0 := time.Now()
			w.Add(stats.Beat{MonitorID: live, Time: time.Now(), Status: monitor.Up})
			if err := w.Sync(); err != nil {
				t.Error(err)
			}
			if d := time.Since(t0); d > max {
				max = d
			}
		}
	}()

	j := New(st, quiet)
	t0 := time.Now()
	n, err := j.Pass(ctx)
	took := time.Since(t0)
	close(stop)
	maxWrite = <-worst
	if err != nil || n != int64(rows) {
		t.Fatalf("pass = %d rows, %v", n, err)
	}
	t.Logf("purged %d rows in %v, longest batch %v, longest beat commit %v", n, took.Round(time.Millisecond), j.MaxBatch, maxWrite)
	if beats = count(t, st, "heartbeats_raw", live); beats == 0 {
		t.Error("live monitor beats were not written during the purge")
	}
	var free int
	if err := st.R.QueryRow("PRAGMA freelist_count").Scan(&free); err != nil || free > vacuumPages {
		t.Errorf("freelist_count after purge = %d (%v), want freed pages returned", free, err)
	}
	return j.MaxBatch, maxWrite, beats
}

func TestMemoryRetention(t *testing.T) {
	ctx := context.Background()
	st, _ := setup(t)
	day := 24 * time.Hour
	ago := func(d time.Duration) int64 { return time.Now().Add(-d).UnixMilli() }
	ids := map[string]int64{}
	for name, ages := range map[string][]time.Duration{"web": {31 * day, 29 * day, 8 * day, day}, "removed": {31 * day}} {
		id, err := st.UpsertMemorySeries(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		ids[name] = id
		for _, a := range ages {
			if err := st.InsertMemoryRaw(ctx, store.InsertMemoryRawParams{SeriesID: id, Time: ago(a), UsedBytes: 1}); err != nil {
				t.Fatal(err)
			}
			if err := st.UpsertMemory10m(ctx, store.UpsertMemory10mParams{SeriesID: id, Bucket: ago(a), Used: 1}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if n, err := New(st, quiet).Pass(ctx); err != nil || n != 3+1+1+1 {
		t.Errorf("purged %d rows, %v; want 6", n, err)
	}
	for q, want := range map[string]int{"SELECT count(*) FROM memory_raw": 1, "SELECT count(*) FROM memory_10m": 3, "SELECT count(*) FROM memory_series": 1} {
		var n int
		if err := st.R.QueryRow(q).Scan(&n); err != nil || n != want {
			t.Errorf("%s = %d %v, want %d", q, n, err, want)
		}
	}
	if id, err := st.GetMemorySeries(ctx, "web"); err != nil || id != ids["web"] {
		t.Errorf("web series = %d %v", id, err)
	}
}

func TestMaintenanceRetention(t *testing.T) {
	ctx := context.Background()
	st, _ := setup(t)
	ago := func(days int) *int64 { return new(time.Now().Add(-time.Duration(days) * 24 * time.Hour).UnixMilli()) }
	for _, w := range []store.CreateMaintenanceWindowParams{
		{Name: "old", Target: "all", Kind: "once", StartsAt: ago(400), EndsAt: ago(367)},
		{Name: "recent", Target: "all", Kind: "once", StartsAt: ago(400), EndsAt: ago(365)},
		{Name: "weekly", Target: "all", Kind: "weekly", Days: new(`["sun"]`), StartTime: new("01:00"), DurationMin: new(int64(5)), Zone: new("UTC"), EndDate: new("2020-01-01")},
	} {
		if _, err := st.CreateMaintenanceWindow(ctx, w); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := New(st, quiet).Pass(ctx); err != nil || n != 1 {
		t.Errorf("purged %d (%v), want 1", n, err)
	}
	rows, err := st.ListMaintenanceWindows(ctx)
	if err != nil || len(rows) != 2 || rows[0].Name != "recent" || rows[1].Name != "weekly" {
		t.Errorf("left = %+v (%v)", rows, err)
	}
}
