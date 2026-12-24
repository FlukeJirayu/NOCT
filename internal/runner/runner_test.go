package runner

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/check"
	"github.com/FlukeJirayu/NOCT/internal/stats"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

// A check that is still running when the monitor is paused must leave no trace.
func TestPauseDuringCheckDropsResult(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		st, err := store.Open(ctx, filepath.Join(t.TempDir(), "t.db"))
		if err != nil {
			t.Fatal(err)
		}
		log := slog.New(slog.NewTextHandler(io.Discard, nil))
		w := stats.NewWriter(st, log, nil)
		go w.Run()

		started, release := make(chan struct{}), make(chan struct{})
		fake := func(context.Context, check.Config, time.Duration) check.Result {
			close(started)
			<-release
			return check.Result{} // a failure, which would be recorded if not dropped
		}
		r := New(ctx, st, w, fake, log)
		if err := r.Start(); err != nil {
			t.Fatal(err)
		}
		defer func() { cancel(); r.Wait(); w.Close(); _ = st.Close() }()

		row, err := st.CreateMonitor(ctx, store.CreateMonitorParams{Name: "x", Type: "http", IntervalS: 60, TimeoutS: 10, Status: "pending", Tags: "[]", Config: `{"url":"http://x"}`})
		if err != nil {
			t.Fatal(err)
		}
		if err := r.Added(row); err != nil {
			t.Fatal(err)
		}
		<-started

		if err := r.Pause(ctx, row.ID); err != nil { // does not wait for the check in flight
			t.Fatal(err)
		}
		close(release)
		synctest.Wait() // the released check has decided and the scheduler is idle
		if err := w.Sync(); err != nil {
			t.Fatal(err)
		}

		q := store.New(st.R)
		if _, err := q.LatestHeartbeat(ctx, row.ID); !errors.Is(err, sql.ErrNoRows) {
			t.Errorf("heartbeat written for a dropped check: err=%v", err)
		}
		m, _ := q.GetMonitor(ctx, row.ID)
		c, err := q.LatestStatusChange(ctx, row.ID)
		if m.Status != "paused" || err != nil || c.Status != "paused" {
			t.Errorf("status %q, change %+v err %v, want paused", m.Status, c, err)
		}
	})
}

// While a beat waits for a failing database, a pause is refused: the beat would otherwise be
// retried after it and overwrite paused.
func TestPauseRefusedWhileBeatPending(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	w := stats.NewWriter(st, log, nil)
	go w.Run()
	r := New(ctx, st, w, nil, log) // push monitors are never probed
	if err := r.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); r.Wait(); w.Close(); _ = st.Close() }()
	row, err := st.CreateMonitor(ctx, store.CreateMonitorParams{Name: "p", Type: "push", IntervalS: 60, TimeoutS: 10, Status: "pending", Tags: "[]", Config: "{}"})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Added(row); err != nil {
		t.Fatal(err)
	}
	// Only heartbeats fail, so the pause's own writes would succeed.
	if _, err := st.W.ExecContext(ctx, "CREATE TRIGGER fail BEFORE INSERT ON heartbeats_raw BEGIN SELECT RAISE(ABORT, 'x'); END"); err != nil {
		t.Fatal(err)
	}
	if err := r.Push(row.ID, true, "OK", nil); err != nil {
		t.Fatal(err)
	}
	if err := r.Pause(ctx, row.ID); !errors.Is(err, stats.ErrPending) {
		t.Errorf("pause while failing: %v, want ErrPending", err)
	}
	if _, err := st.W.ExecContext(ctx, "DROP TRIGGER fail"); err != nil {
		t.Fatal(err)
	}
	if err := r.Pause(ctx, row.ID); err != nil {
		t.Fatal(err)
	}
	if err := w.Sync(); err != nil {
		t.Fatal(err)
	}
	if m, err := st.GetMonitor(ctx, row.ID); err != nil || m.Status != "paused" {
		t.Errorf("status %q err %v, want paused", m.Status, err)
	}
	if _, err := st.LatestHeartbeat(ctx, row.ID); err != nil {
		t.Errorf("pending beat lost: %v", err)
	}
}

// Imported monitors are first checked over a while, not all at the same moment.
func TestAddedWithinSpreadsFirstChecks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		st, err := store.Open(ctx, filepath.Join(t.TempDir(), "t.db"))
		if err != nil {
			t.Fatal(err)
		}
		log := slog.New(slog.NewTextHandler(io.Discard, nil))
		w := stats.NewWriter(st, log, nil)
		go w.Run()
		var checks atomic.Int32
		r := New(ctx, st, w, func(context.Context, check.Config, time.Duration) check.Result {
			checks.Add(1)
			return check.Result{OK: true}
		}, log)
		if err := r.Start(); err != nil {
			t.Fatal(err)
		}
		defer func() { cancel(); r.Wait(); w.Close(); _ = st.Close() }()
		const n = 200
		for range n {
			row, err := st.CreateMonitor(ctx, store.CreateMonitorParams{Name: "x", Type: "http", IntervalS: 3600, TimeoutS: 10, Status: "pending", Tags: "[]", Config: `{"url":"http://x"}`})
			if err != nil {
				t.Fatal(err)
			}
			if err := r.AddedWithin(row, time.Minute); err != nil {
				t.Fatal(err)
			}
		}
		time.Sleep(30 * time.Second)
		synctest.Wait()
		if got := checks.Load(); got < n/4 || got > n*3/4 {
			t.Errorf("%d of %d checked after half the time", got, n)
		}
		time.Sleep(30 * time.Second)
		synctest.Wait()
		if got := checks.Load(); got != n {
			t.Errorf("%d of %d checked after a minute", got, n)
		}
	})
}
