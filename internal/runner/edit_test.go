package runner

import (
	"context"
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/check"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

// A check that began before an edit of the check settings must not be judged by the new ones.
// Here the target answers, and the edit turns the monitor upside down: taken by the new settings,
// that answer would be an outage, with its alert, of a target that the monitor no longer has.
//
// No clock orders two goroutines that want the same lock, so this is no synctest: it lines up
// the edit and the end of the check behind the monitor's lock, with real goroutines, many times.
func TestEditDuringCheckDropsResult(t *testing.T) {
	type target struct {
		calls                           int
		started, release, again, closed chan struct{}
	}
	var targets sync.Map // by URL
	probe := func(ctx context.Context, cfg check.Config, _ time.Duration) check.Result {
		v, _ := targets.Load(cfg.HTTP.URL)
		tg := v.(*target)
		tg.calls++ // the checks of one monitor never overlap
		if tg.calls == 1 {
			close(tg.started)
			<-tg.release
			return check.Result{OK: true}
		}
		if tg.calls == 2 {
			close(tg.again)
		}
		select { // the checks after the edit say nothing here
		case <-tg.closed:
		case <-ctx.Done():
		}
		return check.Result{OK: true}
	}
	st, r, w, stop := bootWith(t, filepath.Join(t.TempDir(), "t.db"), probe)
	defer stop()
	ctx := context.Background()
	for i := range 30 {
		url := fmt.Sprint("http://x/", i)
		tg := &target{started: make(chan struct{}), release: make(chan struct{}), again: make(chan struct{}), closed: make(chan struct{})}
		targets.Store(url, tg)
		row, err := st.CreateMonitor(ctx, store.CreateMonitorParams{Name: "x", Type: "http", IntervalS: 60, TimeoutS: 10, Status: "pending", Tags: "[]", Config: `{"url":"` + url + `"}`})
		if err != nil {
			t.Fatal(err)
		}
		if err := r.Added(row); err != nil {
			t.Fatal(err)
		}
		<-tg.started

		// The edit waits for the monitor, and the check that ended waits behind it.
		l := r.get(row.ID)
		l.mu.Lock()
		row.UpsideDown = 1
		edited := make(chan error, 1)
		go func() { edited <- r.Updated(ctx, row, true) }()
		time.Sleep(2 * time.Millisecond)
		close(tg.release)
		time.Sleep(2 * time.Millisecond)
		l.mu.Unlock()
		// A runner with many monitors: its lock is often taken, by other checks.
		for busy := true; busy; {
			select {
			case err := <-edited:
				if err != nil {
					t.Fatal(err)
				}
				busy = false
			default:
				r.mu.Lock()
				for range 20 {
					runtime.Gosched()
				}
				r.mu.Unlock()
				runtime.Gosched()
			}
		}
		<-tg.again // the first check is over, whatever became of it
		if err := w.Sync(); err != nil {
			t.Fatal(err)
		}
		// Up is a check that ended before the edit. Nothing is one that was dropped.
		if got := query(t, st, "SELECT status FROM heartbeats_raw WHERE monitor_id = ?", row.ID); slices.Contains(got, "down") {
			t.Fatalf("round %d: heartbeats %v: the answer of the old target counted as a failure", i, got)
		}
		r.Remove(row.ID)
		close(tg.closed)
	}
}
