package scheduler

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

const interval = time.Minute

func every(int64) time.Duration { return interval }

// recorder is a fake job that logs when each id ran.
type recorder struct {
	mu   sync.Mutex
	runs map[int64][]time.Time
}

func (r *recorder) add(id int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.runs == nil {
		r.runs = map[int64][]time.Time{}
	}
	r.runs[id] = append(r.runs[id], time.Now())
}

func (r *recorder) count(id int64) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.runs[id])
}

// start runs s until the test's bubble ends.
func start(t *testing.T, s *Scheduler) context.Context {
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return ctx
}

// 100 monitors loaded at boot fire spread over the interval, then keep their slot.
func TestSpreadAndNoDrift(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rec := &recorder{}
		var active, peak atomic.Int32
		job := func(ctx context.Context, id int64) time.Duration {
			if n := active.Add(1); n > peak.Load() {
				peak.Store(n)
			}
			defer active.Add(-1)
			rec.add(id)
			time.Sleep(2 * time.Second) // slow check must not push later rounds back
			return interval
		}
		const workers = 10
		s := New(job, workers, every, quiet)
		ctx := start(t, s)
		t0 := time.Now()
		for id := range int64(100) {
			s.Set(ctx, id, Jitter(interval))
		}
		time.Sleep(3*interval + 15*time.Second) // room for runs queued behind a busy pool
		synctest.Wait()

		// First runs: each quarter of the first minute holds some, none holds most.
		slices := make([]int, 4)
		for id := range int64(100) {
			runs := rec.runs[id]
			if len(runs) < 3 {
				t.Fatalf("monitor %d ran %d times in 3 intervals", id, len(runs))
			}
			first := runs[0].Sub(t0)
			slices[min(first/(interval/4), 3)]++ // a full pool can push a late slot past 60s
			for k, at := range runs {
				// Runs start in first + k*interval unless the pool was full at that moment.
				if want := runs[0].Add(time.Duration(k) * interval); at.Before(want) || at.Sub(want) > 10*time.Second {
					t.Errorf("monitor %d run %d at +%v, want +%v", id, k, at.Sub(t0), want.Sub(t0))
				}
			}
		}
		for i, n := range slices {
			if n < 5 || n > 50 {
				t.Errorf("first runs per 15s slice = %v, slice %d is not spread", slices, i)
				break
			}
		}
		if peak.Load() > workers {
			t.Errorf("peak concurrency %d > %d workers", peak.Load(), workers)
		}
	})
}

// A 10s check still runs exactly every interval, not every interval + 10s.
func TestNextDueCountsFromPreviousDue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rec := &recorder{}
		s := New(func(_ context.Context, id int64) time.Duration {
			rec.add(id)
			time.Sleep(10 * time.Second)
			return interval
		}, 1, every, quiet)
		ctx := start(t, s)
		t0 := time.Now()
		s.Set(ctx, 1, 0)
		time.Sleep(2*interval + time.Second)
		synctest.Wait()
		for k, at := range rec.runs[1] {
			if got := at.Sub(t0); got != time.Duration(k)*interval {
				t.Errorf("run %d at +%v, want +%v", k, got, time.Duration(k)*interval)
			}
		}
	})
}

// A panicking checker does not kill the loop, and that monitor runs again.
func TestPanicRecovered(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rec := &recorder{}
		s := New(func(_ context.Context, id int64) time.Duration {
			rec.add(id)
			if id == 1 {
				panic("boom")
			}
			return interval
		}, 2, every, quiet)
		ctx := start(t, s)
		s.Set(ctx, 1, 0)
		s.Set(ctx, 2, 0)
		time.Sleep(2*interval + time.Second)
		synctest.Wait()
		if rec.count(1) != 3 || rec.count(2) != 3 {
			t.Errorf("runs = %d (panics) and %d, want 3 each", rec.count(1), rec.count(2))
		}
	})
}

func TestSetAndRemove(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rec := &recorder{}
		release := make(chan struct{})
		s := New(func(_ context.Context, id int64) time.Duration {
			rec.add(id)
			if id == 3 {
				<-release
			}
			return interval
		}, 1, every, quiet)
		ctx := start(t, s)

		s.Set(ctx, 1, 10*time.Second)
		s.Remove(ctx, 1)
		s.Set(ctx, 2, 30*time.Second)
		s.Set(ctx, 2, 5*time.Second) // replaces the 30s schedule
		time.Sleep(20 * time.Second)
		synctest.Wait()
		if rec.count(1) != 0 || rec.count(2) != 1 {
			t.Fatalf("runs: removed=%d rescheduled=%d, want 0 and 1", rec.count(1), rec.count(2))
		}

		// Saturate the only worker, then remove and re-set while it is busy: commands still go through.
		s.Set(ctx, 3, 0)
		synctest.Wait()
		s.Remove(ctx, 2)
		s.Remove(ctx, 3) // running: finishes, is not rescheduled
		s.Set(ctx, 4, 0) // queued until the worker frees up
		close(release)
		time.Sleep(3 * interval)
		synctest.Wait()
		if rec.count(2) != 1 || rec.count(3) != 1 || rec.count(4) != 4 {
			t.Errorf("runs: 2=%d 3=%d 4=%d, want 1 1 4", rec.count(2), rec.count(3), rec.count(4))
		}
	})
}

// Removing an id that is due right now, with idle workers, must not crash the loop.
func TestRemoveDueItem(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rec := &recorder{}
		s := New(func(_ context.Context, id int64) time.Duration { rec.add(id); return interval }, 4, every, quiet)
		ctx := start(t, s)
		for id := range int64(500) {
			s.Set(ctx, id, 0)
			s.Remove(ctx, id)
		}
		s.Set(ctx, 1000, 0)
		time.Sleep(time.Second)
		synctest.Wait()
		if rec.count(1000) != 1 {
			t.Errorf("scheduler stopped after remove: runs = %d", rec.count(1000))
		}
	})
}

// Set during a run (resume, edit) queues the new schedule after the run; checks never overlap.
func TestSetWhileRunning(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rec := &recorder{}
		var active atomic.Int32
		s := New(func(_ context.Context, id int64) time.Duration {
			if active.Add(1) > 1 {
				t.Error("two checks of one monitor overlapped")
			}
			defer active.Add(-1)
			rec.add(id)
			time.Sleep(10 * time.Second)
			return interval
		}, 4, every, quiet)
		ctx := start(t, s)
		t0 := time.Now()
		s.Set(ctx, 1, 0)
		time.Sleep(time.Second)
		s.Set(ctx, 1, 0) // asks for an immediate run while one is in progress
		time.Sleep(15 * time.Second)
		synctest.Wait()
		runs := rec.runs[1]
		if len(runs) != 2 || runs[1].Sub(t0) != 10*time.Second {
			t.Errorf("runs at %v, want second run right after the first ends (+10s)", runs)
		}
	})
}

// A Set during a check that takes longer than the interval runs the job once when the check ends,
// and then a whole interval later.
func TestSetDuringLongCheckRunsOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rec := &recorder{}
		s := New(func(_ context.Context, id int64) time.Duration {
			rec.add(id)
			if rec.count(id) == 1 {
				time.Sleep(2 * interval)
			}
			return interval
		}, 1, every, quiet)
		ctx := start(t, s)
		s.Set(ctx, 1, 0)
		time.Sleep(time.Second)
		s.Set(ctx, 1, 0)
		time.Sleep(3*interval - 2*time.Second) // a second before the next round
		synctest.Wait()
		if n := rec.count(1); n != 2 {
			t.Errorf("ran %d times, want the long check and one after it", n)
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if n := rec.count(1); n != 3 {
			t.Errorf("ran %d times after another interval, want 3", n)
		}
	})
}

// A check cut short by shutdown is not rescheduled, and Run waits for it.
func TestShutdownWaitsForJobs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var finished atomic.Bool
		s := New(func(ctx context.Context, _ int64) time.Duration {
			<-ctx.Done()
			time.Sleep(time.Second) // cleanup after cancel
			finished.Store(true)
			return interval
		}, 1, every, quiet)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { s.Run(ctx); close(done) }()
		s.Set(ctx, 1, 0)
		synctest.Wait()
		cancel()
		<-done
		if !finished.Load() {
			t.Error("Run returned before the job finished")
		}
	})
}
