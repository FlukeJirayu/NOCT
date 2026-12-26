// Package runner connects the scheduler, the checkers, the status engine and the heartbeat
// writer, and owns every monitor's live state.
package runner

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/check"
	"github.com/FlukeJirayu/NOCT/internal/maintenance"
	"github.com/FlukeJirayu/NOCT/internal/monitor"
	"github.com/FlukeJirayu/NOCT/internal/notify"
	"github.com/FlukeJirayu/NOCT/internal/scheduler"
	"github.com/FlukeJirayu/NOCT/internal/stats"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

// DockerAPI answers the questions of the Docker watch. Neither changes anything.
type DockerAPI interface {
	// Answers reports whether Docker is there.
	Answers(ctx context.Context) bool
	// Asks reports what a check with cfg would find now, see check.Docker.Asks.
	Asks(ctx context.Context, cfg check.DockerConfig, timeout time.Duration) check.Result
	// Hears sets what to call whenever Docker answers about a container.
	Hears(func())
}

// Probe checks one monitor once. Tests swap it to avoid the network.
type Probe func(ctx context.Context, cfg check.Config, timeout time.Duration) check.Result

// ErrNotFound: no active monitor for a push (unknown, deleted or paused).
var ErrNotFound = errors.New("monitor not found or paused")

// pushGrace is the slack on a push monitor's window.
const pushGrace = time.Second

type Runner struct {
	// Docker is what the Docker watch asks, nil if Docker is not configured. Set it before
	// Start.
	Docker DockerAPI

	st    *store.Store
	w     *stats.Writer
	sched *scheduler.Scheduler
	// dockerSched runs the docker monitors on workers of their own, so that a Docker that hangs
	// holds up nothing else, although every check of it may take its whole timeout.
	dockerSched *scheduler.Scheduler
	probe       Probe
	log         *slog.Logger
	ctx         context.Context // server lifetime; never a request context

	// OnMaintenance, if set before Start, hears which monitors a maintenance window started or
	// stopped covering, once that is in the database.
	OnMaintenance func(ids []int64)

	mu        sync.Mutex
	live      map[int64]*live
	lastCheck time.Time            // when a check last completed, for any monitor
	windows   []maintenance.Window // replaced as a whole, never changed
	flipped   map[int64]bool       // not yet given to OnMaintenance

	reload sync.Mutex    // held from reading the windows to setting them
	poke   chan struct{} // wakes watchWindows

	// dockerMu is held until the beat is queued, so the writer sees the alerts in the order they
	// were decided. Lock it after live.mu and before mu.
	dockerMu     sync.Mutex
	docker       dockerWatch
	dockerReason string         // why the latest check got no answer
	dockerAsking bool           // askDocker is running
	dockerDone   sync.WaitGroup // waits for askDocker

	done chan struct{} // closed when the schedulers and watchWindows have stopped
}

// live is one monitor's settings and engine state. Checks run unlocked; gen changes on every
// pause, resume, reset or delete so a check that was in flight is thrown away.
type live struct {
	docker bool // is a docker monitor; never changes
	mu     sync.Mutex
	row    store.Monitor
	cfg    check.Config
	state  monitor.State
	gen    uint64
	// lastPush is the last signal of a push monitor. It starts at load, resume or reset time,
	// so a server that was down does not mark every push monitor down on start.
	lastPush time.Time
	// due is when the next check should start, zero while none is scheduled. Guarded by
	// Runner.mu, not mu, which stays locked while the writer is stuck.
	due time.Time

	tags []string
	// inWindow: a maintenance window covers this monitor, as of synced. See sync.
	inWindow bool
	synced   time.Time

	// catchUp: the Docker watch asked for a check now, see askMonitor, and no check has begun
	// since.
	catchUp bool
}

const workers = 50 // concurrent checks, and as many of docker monitors

// stallAfter is how late a check may be before Stalled. A check may take its timeout, at
// most 60 s, and the rest is slack.
const stallAfter = 3 * time.Minute

// New makes a runner that lives until ctx ends. Call Start before any other method.
func New(ctx context.Context, st *store.Store, w *stats.Writer, probe Probe, log *slog.Logger) *Runner {
	r := &Runner{ctx: ctx, st: st, w: w, probe: probe, log: log, live: map[int64]*live{}, flipped: map[int64]bool{}, poke: make(chan struct{}, 1), done: make(chan struct{})}
	r.sched = scheduler.New(r.run, workers, r.fallback, log)
	r.dockerSched = scheduler.New(r.run, workers, r.fallback, log)
	return r
}

// Start loads every monitor and schedules the active ones with jitter.
func (r *Runner) Start() error {
	ctx := r.ctx
	rows, err := store.New(r.st.R).ListMonitors(ctx)
	if err != nil {
		return err
	}
	if r.windows, err = r.loadWindows(ctx); err != nil {
		return err
	}
	if err := r.loadDocker(ctx); err != nil {
		return err
	}
	if r.Docker != nil {
		r.Docker.Hears(r.dockerHeard)
	}
	watched := make(chan struct{})
	defer func() {
		go func() { r.watchWindows(); close(watched) }()
	}()
	go func() {
		var wg sync.WaitGroup
		wg.Go(func() { r.dockerSched.Run(ctx) })
		r.sched.Run(ctx)
		wg.Wait()
		<-watched
		close(r.done)
	}()
	for _, row := range rows {
		state, err := stats.LoadState(ctx, store.New(r.st.R), row)
		if err != nil {
			return err
		}
		l, err := newLive(row, state)
		if err != nil {
			r.log.Error("monitor config", "monitor", row.ID, "err", err)
			continue
		}
		// As of the last check, so that the first sync sees a window that ended while Noct was
		// not running.
		l.inWindow = state.Status == monitor.Maintenance
		unknown := false
		if beat, err := store.New(r.st.R).LatestHeartbeat(ctx, row.ID); err == nil {
			l.synced = time.UnixMilli(beat.Time)
			unknown = beat.Status == string(monitor.Unknown)
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		r.mu.Lock()
		r.live[row.ID] = l
		r.mu.Unlock()
		if state.Status != monitor.Paused {
			delay := scheduler.Jitter(interval(row))
			if row.Type == "push" {
				delay = interval(row) // a full window from now, see live.lastPush
			}
			l.mu.Lock()
			r.addDocker(l)
			// The watch that asked Docker about a monitor without an answer, to have it checked
			// as soon as there is one, did not outlive the restart: a check now takes its place.
			// A maintenance window that ended meanwhile asks for that check itself, see sync.
			early := l.docker && r.Docker != nil && (unknown || state.Status == monitor.Down)
			ended := early && r.sync(l)
			l.mu.Unlock()
			if early {
				delay = 0
			}
			if !ended {
				r.schedule(row.ID, delay)
			}
		}
	}
	return nil
}

// Wait returns after ctx ends and in-flight checks finish. Close the writer after it.
func (r *Runner) Wait() {
	<-r.done
	r.dockerDone.Wait() // no check is left that could start it
}

func newLive(row store.Monitor, state monitor.State) (*live, error) {
	cfg, err := check.Decode(row.Type, row.Config)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	l := &live{docker: row.Type == "docker", row: row, cfg: cfg, state: state, lastPush: now, synced: now}
	return l, json.Unmarshal([]byte(row.Tags), &l.tags)
}

// firstDelay is when a new, resumed or reset monitor is first checked: at once, except push,
// which waits one window for its first signal.
func firstDelay(row store.Monitor) time.Duration {
	if row.Type == "push" {
		return interval(row)
	}
	return 0
}

func interval(row store.Monitor) time.Duration { return time.Duration(row.IntervalS) * time.Second }

func (r *Runner) get(id int64) *live {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.live[id]
}

func (r *Runner) fallback(id int64) time.Duration {
	if l := r.get(id); l != nil {
		l.mu.Lock()
		defer l.mu.Unlock()
		return interval(l.row)
	}
	return time.Minute
}

// schedule sets the next check of a loaded monitor.
func (r *Runner) schedule(id int64, delay time.Duration) {
	r.mu.Lock()
	l := r.live[id]
	if l != nil {
		l.due = time.Now().Add(delay)
	}
	r.mu.Unlock()
	if l != nil {
		r.scheduler(l).Set(r.ctx, id, delay)
	}
}

func (r *Runner) scheduler(l *live) *scheduler.Scheduler {
	if l.docker {
		return r.dockerSched
	}
	return r.sched
}

// run is job plus the bookkeeping for Stalled. A check that panics does not count as completed.
func (r *Runner) run(ctx context.Context, id int64) time.Duration {
	next := r.job(ctx, id)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lastCheck = time.Now()
	if l := r.live[id]; l != nil && !l.due.IsZero() { // zero: paused during the check
		l.due = r.lastCheck.Add(next)
	}
	return next
}

// Stalled reports that checking has stopped: a monitor is long overdue and no check of any
// monitor has completed in the meantime. One slow monitor, or a full worker pool that still
// makes progress, is not a stall.
func (r *Runner) Stalled() bool {
	limit := time.Now().Add(-stallAfter)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.lastCheck.After(limit) {
		return false
	}
	for _, l := range r.live {
		if !l.due.IsZero() && l.due.Before(limit) {
			return true
		}
	}
	return false
}

func (r *Runner) job(ctx context.Context, id int64) time.Duration {
	l := r.get(id)
	if l == nil {
		return time.Minute // deleted; the scheduler already dropped it
	}
	l.mu.Lock()
	if l.state.Status == monitor.Paused || r.get(id) != l { // while this waited for the lock
		defer l.mu.Unlock()
		return l.retryAware()
	}
	if r.sync(l) { // a window just ended, and that check is on its way: two would be two failures
		defer l.mu.Unlock()
		return l.retryAware()
	}
	row, cfg, gen := l.row, l.cfg, l.gen
	if row.Type == "push" {
		defer l.mu.Unlock()
		if time.Since(l.lastPush) <= interval(row)+pushGrace {
			return l.retryAware() // a signal arrived in time; nothing to record
		}
		return r.record(l, time.Now(), check.Result{Message: "No heartbeat in the time window"}, false)
	}
	caught := false
	if l.docker {
		caught, l.catchUp = l.catchUp, false
		r.dockerMu.Lock()
		r.docker.begins(id, time.Now())
		r.dockerMu.Unlock()
	}
	l.mu.Unlock()

	start := time.Now()
	res := func() check.Result {
		defer func() { // the scheduler takes the panic; the watch must not wait for this check
			if p := recover(); p != nil {
				if l.docker {
					r.dockerMu.Lock()
					r.docker.dropped(id)
					r.dockerMu.Unlock()
				}
				panic(p)
			}
		}()
		return r.probe(ctx, cfg, time.Duration(row.TimeoutS)*time.Second)
	}()

	l.mu.Lock()
	defer l.mu.Unlock()
	gone := r.get(id) != l // deleted: from then on nothing is recorded or told about it, as in Push
	if !gone {
		r.sync(l)
	}
	// Shutdown, a pause/reset/delete or the end of a maintenance window during the check:
	// record nothing (no false down).
	if ctx.Err() != nil || gone || l.gen != gen {
		if l.docker {
			r.dockerMu.Lock()
			r.docker.dropped(id)
			r.dockerMu.Unlock()
		}
		return l.retryAware()
	}
	if res.Docker == 0 {
		return r.record(l, start, res, false)
	}
	next := r.recordDocker(l, start, res)
	if caught {
		// This check is the one that the watch asked for, whether it began for that reason or
		// was due anyway. The scheduler may still hold the request: without this the monitor
		// would be checked twice in a row.
		r.schedule(id, next)
	}
	return next
}

// retryAware is the next delay for l's current state. Call with l.mu held.
func (l *live) retryAware() time.Duration { return l.delay(l.state.Status) }

func (l *live) delay(status monitor.Status) time.Duration {
	every := interval(l.row)
	retry := every
	if l.row.RetryIntervalS != nil {
		retry = time.Duration(*l.row.RetryIntervalS) * time.Second
	}
	return monitor.State{Status: status}.Interval(every, retry)
}

// record runs the engine on one result and queues the beat; it returns the next delay.
// skipRetries makes a failure confirm at once (push with status=down). Call with l.mu held, after
// sync.
func (r *Runner) record(l *live, at time.Time, res check.Result, skipRetries bool) time.Duration {
	out := monitor.Next(l.state, monitor.Config{
		Retries: int(l.row.Retries), ResendEveryChecks: int(l.row.ResendEvery), UpsideDown: l.row.UpsideDown != 0,
	}, monitor.Result{OK: res.OK, SkipRetries: skipRetries, Maintenance: l.inWindow})
	l.state = out.State
	r.w.Add(stats.Beat{
		MonitorID: l.row.ID, Time: at, Status: out.State.Status, ResponseMs: res.ResponseMs, Message: res.Message,
		Retries: out.State.Retries, DownCount: out.State.DownCount,
		StatusChanged: out.StatusChanged, Change: out.Change,
		Alert: out.Alert, Subject: notify.Monitor{ID: l.row.ID, Name: l.row.Name, Type: l.row.Type, Target: l.cfg.Target()},
		Cert: res.Cert, CertAlert: l.cfg.HTTP != nil && l.cfg.HTTP.CertExpiryAlert, Maintenance: l.inWindow,
	})
	return l.retryAware()
}

// Push records a signal for a push monitor. ErrNotFound covers an unknown,
// deleted, paused or non-push id alike, so callers answer the same 404 for all of them.
func (r *Runner) Push(id int64, up bool, msg string, responseMs *int) error {
	l := r.get(id)
	if l == nil {
		return ErrNotFound
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if r.get(id) != l || l.row.Type != "push" || l.state.Status == monitor.Paused {
		return ErrNotFound
	}
	r.sync(l)
	now := time.Now()
	l.lastPush = now
	r.record(l, now, check.Result{OK: up, Message: msg, ResponseMs: responseMs}, !up)
	return nil
}

// Added schedules a new monitor for an immediate first check, unless it is paused.
func (r *Runner) Added(row store.Monitor) error { return r.AddedWithin(row, 0) }

// AddedWithin is Added with the first check at a random moment within spread, so that many new
// monitors do not all hit the same host at once.
func (r *Runner) AddedWithin(row store.Monitor, spread time.Duration) error {
	l, err := newLive(row, monitor.State{Status: monitor.Status(row.Status)})
	if err != nil {
		return err
	}
	r.mu.Lock()
	r.live[row.ID] = l
	r.mu.Unlock()
	if l.state.Status != monitor.Paused {
		delay := firstDelay(row)
		if delay == 0 && spread > 0 {
			delay = scheduler.Jitter(spread)
		}
		l.mu.Lock()
		r.addDocker(l)
		l.mu.Unlock()
		r.schedule(row.ID, delay)
	}
	return nil
}

// stop takes l out of the scheduler and commits its queued beats; an error means some are
// still waiting to be written. Call with l.mu held.
func (r *Runner) stop(id int64, l *live) error {
	l.gen++
	r.forgetDocker(id) // before the rest, or the watch could schedule it again
	r.mu.Lock()
	l.due = time.Time{}
	r.mu.Unlock()
	r.scheduler(l).Remove(r.ctx, id)
	return r.w.Sync()
}

// Pause stops checks and records paused. No-op if already paused.
func (r *Runner) Pause(ctx context.Context, id int64) error {
	return r.transition(ctx, id, func(l *live) (monitor.Outcome, bool) {
		return monitor.Pause(l.state), l.state.Status != monitor.Paused
	}, false)
}

// Resume resets to pending and checks at once. No-op unless paused.
func (r *Runner) Resume(ctx context.Context, id int64) error {
	return r.transition(ctx, id, func(l *live) (monitor.Outcome, bool) {
		return monitor.Reset(l.state), l.state.Status == monitor.Paused
	}, true)
}

// Updated takes new settings. reset (check settings changed) puts an active monitor back to
// pending with fresh counters; a paused monitor only keeps the new settings.
func (r *Runner) Updated(ctx context.Context, row store.Monitor, reset bool) error {
	l := r.get(row.ID)
	if l == nil {
		return fmt.Errorf("monitor %d not loaded", row.ID)
	}
	fresh, err := newLive(row, monitor.State{})
	if err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	r.sync(l) // with the old tags: the new ones say nothing about the time before
	l.row, l.cfg, l.tags = row, fresh.cfg, fresh.tags
	r.sync(l)
	if !reset {
		return nil
	}
	// Without letting go of the lock: a check that ends in between would pass for one of the new
	// settings. And decided under it: a pause that lands first must stay paused.
	return r.transitionLocked(ctx, row.ID, l, func(l *live) (monitor.Outcome, bool) {
		return monitor.Reset(l.state), l.state.Status != monitor.Paused
	}, true)
}

// transition applies a pause or reset: stop, write status and status_changes, reschedule.
func (r *Runner) transition(ctx context.Context, id int64, apply func(*live) (monitor.Outcome, bool), schedule bool) error {
	l := r.get(id)
	if l == nil {
		return fmt.Errorf("monitor %d not loaded", id)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return r.transitionLocked(ctx, id, l, apply, schedule)
}

// transitionLocked is transition for a caller that holds l.mu.
func (r *Runner) transitionLocked(ctx context.Context, id int64, l *live, apply func(*live) (monitor.Outcome, bool), schedule bool) error {
	if r.get(id) != l { // deleted while we waited for the lock
		return nil
	}
	out, ok := apply(l)
	if !ok {
		return nil
	}
	err := r.stop(id, l)
	ctx = context.WithoutCancel(ctx) // the row is already saved; a client hang-up must not skip this
	now := time.Now()
	if err == nil { // else a beat retried later would overwrite the new status
		err = r.st.Tx(ctx, func(q *store.Queries) error {
			if err := q.SetMonitorStatus(ctx, store.SetMonitorStatusParams{Status: string(out.State.Status), ID: id}); err != nil {
				return err
			}
			return stats.InsertChange(ctx, q, id, now, *out.Change, nil)
		})
	}
	if err != nil {
		if l.state.Status != monitor.Paused {
			r.addDocker(l)
			r.schedule(id, 0) // keep checking; the transition did not happen
		}
		return err
	}
	l.state = out.State
	l.inWindow, l.synced = false, now // the next sync starts over
	l.row.Status = string(out.State.Status)
	if schedule {
		l.lastPush = now // a resumed or reset push monitor gets a fresh window
		r.addDocker(l)
		r.schedule(id, firstDelay(l.row))
	}
	return nil
}

// Remove stops a monitor before its row is deleted. Its queued beats are committed first.
func (r *Runner) Remove(id int64) {
	r.mu.Lock()
	l := r.live[id]
	delete(r.live, id)
	r.mu.Unlock()
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	// Beats still waiting may land after the row is gone: they queue no alert, and the purge
	// job removes their rows.
	_ = r.stop(id, l)
}
