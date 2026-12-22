package runner

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/check"
	"github.com/FlukeJirayu/NOCT/internal/stats"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

// A check that is still running when the monitor is paused must leave no trace.
func TestPauseDuringCheckDropsResult(t *testing.T) {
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

	paused := make(chan error)
	go func() { paused <- r.Pause(ctx, row.ID) }()
	time.Sleep(50 * time.Millisecond) // let Pause reach the lock it shares with the check
	close(release)
	if err := <-paused; err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond) // the released check takes the lock and decides; nothing to wait on
	w.Sync()

	q := store.New(st.R)
	if _, err := q.LatestHeartbeat(ctx, row.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("heartbeat written for a dropped check: err=%v", err)
	}
	m, _ := q.GetMonitor(ctx, row.ID)
	c, err := q.LatestStatusChange(ctx, row.ID)
	if m.Status != "paused" || err != nil || c.Status != "paused" {
		t.Errorf("status %q, change %+v err %v, want paused", m.Status, c, err)
	}
}
