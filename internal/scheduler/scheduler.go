// Package scheduler runs one job per monitor on its own interval with a bounded worker pool.
// It knows nothing about monitors: the job decides when it should run next.
package scheduler

import (
	"container/heap"
	"context"
	"log/slog"
	"math/rand/v2"
	"sync"
	"time"
)

// Job checks one monitor and returns the delay until its next run. ctx is cancelled on shutdown.
type Job func(ctx context.Context, id int64) (next time.Duration)

type Scheduler struct {
	job      Job
	workers  int
	fallback func(id int64) time.Duration // next delay after a panic
	log      *slog.Logger

	cmds chan command
}

// New makes a scheduler. fallback gives the delay used when job panics for id.
func New(job Job, workers int, fallback func(id int64) time.Duration, log *slog.Logger) *Scheduler {
	return &Scheduler{job: job, workers: workers, fallback: fallback, log: log, cmds: make(chan command)}
}

// Jitter spreads first runs over one interval so monitors loaded at boot do not fire together.
func Jitter(interval time.Duration) time.Duration { return rand.N(interval) }

// Set schedules id to run after delay, replacing any earlier schedule. A run already in
// progress for id finishes, but its returned delay is ignored.
func (s *Scheduler) Set(ctx context.Context, id int64, delay time.Duration) {
	s.send(ctx, command{id: id, delay: delay})
}

// Remove stops scheduling id. A run in progress finishes and is not rescheduled.
func (s *Scheduler) Remove(ctx context.Context, id int64) { s.send(ctx, command{id: id, remove: true}) }

func (s *Scheduler) send(ctx context.Context, c command) {
	select {
	case s.cmds <- c:
	case <-ctx.Done():
	}
}

type command struct {
	id     int64
	delay  time.Duration
	remove bool
}

type item struct {
	id  int64
	gen uint64
	due time.Time
}

type result struct {
	item
	next time.Duration
	ok   bool // false when the job was cut short by shutdown
}

// entry is the live schedule of one id. An id is either in the heap or running, never both,
// so checks of one monitor never overlap.
type entry struct {
	gen     uint64
	running bool
	pending *item // a Set that arrived while running; queued when the run returns
}

// Run blocks until ctx is cancelled, then waits for running jobs to return.
func (s *Scheduler) Run(ctx context.Context) {
	work := make(chan item)
	done := make(chan result, s.workers) // buffered so a worker never blocks the loop
	var wg sync.WaitGroup
	for range s.workers {
		wg.Go(func() {
			for it := range work {
				done <- s.run(ctx, it)
			}
		})
	}
	defer wg.Wait()
	defer close(work)

	entries := map[int64]*entry{}
	q := &queue{}
	var gen uint64
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	idle := s.workers

	for {
		// Dispatch inside the select so commands and results are served while workers are busy.
		var dispatch chan item
		var head item
		wait := time.Hour
		if q.Len() > 0 {
			head = (*q)[0]
			if d := time.Until(head.due); d <= 0 && idle > 0 {
				dispatch = work
			} else if d > 0 {
				wait = d
			}
		}
		timer.Reset(wait)

		select {
		case <-ctx.Done():
			return

		case <-timer.C:

		case dispatch <- head:
			heap.Pop(q)
			idle--
			entries[head.id].running = true

		case c := <-s.cmds:
			gen++
			e := entries[c.id]
			switch {
			case c.remove && e != nil && e.running:
				e.gen, e.pending = gen, nil // stale result is dropped when it returns
			case c.remove:
				delete(entries, c.id)
			default:
				it := item{id: c.id, gen: gen, due: time.Now().Add(c.delay)}
				if e == nil {
					e = &entry{}
					entries[c.id] = e
				}
				e.gen = gen
				if e.running {
					e.pending = &it
				} else {
					heap.Push(q, it)
				}
			}

		case r := <-done:
			idle++
			e := entries[r.id]
			e.running = false
			switch {
			case e.pending != nil:
				if now := time.Now(); e.pending.due.Before(now) {
					e.pending.due = now // the round starts now, or the one after it would come at once
				}
				heap.Push(q, *e.pending)
				e.pending = nil
			case e.gen != r.gen: // removed while running
				delete(entries, r.id)
			case r.ok:
				// Next due counts from the previous due, not from when the check ended, so
				// rounds do not drift. Never burst to catch up after a long check or a sleep.
				due := r.due.Add(r.next)
				if now := time.Now(); due.Before(now) {
					due = now
				}
				heap.Push(q, item{id: r.id, gen: r.gen, due: due})
			}
		}
		// Must run on every path: dispatch assumes the head has a live entry.
		q.dropStale(entries)
	}
}

func (s *Scheduler) run(ctx context.Context, it item) (r result) {
	r = result{item: it}
	defer func() {
		if p := recover(); p != nil {
			s.log.Error("check panicked", "monitor", it.id, "panic", p)
			r.next, r.ok = s.fallback(it.id), true
		}
	}()
	r.next = s.job(ctx, it.id)
	r.ok = ctx.Err() == nil
	return r
}

// queue is a min-heap on due time.
type queue []item

func (q queue) Len() int           { return len(q) }
func (q queue) Less(i, j int) bool { return q[i].due.Before(q[j].due) }
func (q queue) Swap(i, j int)      { q[i], q[j] = q[j], q[i] }
func (q *queue) Push(x any)        { *q = append(*q, x.(item)) }
func (q *queue) Pop() any {
	old := *q
	it := old[len(old)-1]
	*q = old[:len(old)-1]
	return it
}

// dropStale pops heap heads left behind by Set or Remove, so the timer never wakes for them.
func (q *queue) dropStale(entries map[int64]*entry) {
	for q.Len() > 0 {
		h := (*q)[0]
		if e := entries[h.id]; e != nil && e.gen == h.gen {
			return
		}
		heap.Pop(q)
	}
}
