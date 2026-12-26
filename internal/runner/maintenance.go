package runner

import (
	"context"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/maintenance"
	"github.com/FlukeJirayu/NOCT/internal/monitor"
	"github.com/FlukeJirayu/NOCT/internal/stats"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

// What a maintenance window means for a monitor that it covers. A check is inside a window when
// one covers the monitor at the moment the result arrives; a check that was running when the
// last window ended is thrown away and made again.
//
//	M1 A failure inside a window shows as maintenance, sends nothing and records no change. A
//	   pass shows as up.
//	M2 A check inside a window counts as neither up nor down.
//	M3 No incident starts inside a window. One that is open when the window starts stays open and
//	   sends no reminder. A pass inside the window ends it and sends the recovery alert, because
//	   the down alert was sent.
//	M4 At the end of the last window every active monitor is checked at once, with fresh
//	   counters. Failures inside the window do not count, so a monitor that still fails goes down
//	   after its usual retries. An incident from before the window goes on without another alert.
//	   A push monitor gets one full interval for its next signal instead.
//	M5 Which windows cover a monitor is read from the stored windows and the clock, so a restart
//	   changes nothing. After a start, a window that was active since the last check counts as
//	   just ended, and M4 applies.
//	M6 Only monitor.down, monitor.up and monitor.still_down go through here, for every type of
//	   monitor, memory too. Certificate and domain alerts are about dates, not about the work. What a
//	   window means for docker.unreachable is R6 of dockerWatch.
//	M7 Windows are a union. A change to a window applies before the request that made it returns.
//	   A paused monitor is not in maintenance.
//	M8 The windows ask only for the id and tags of a monitor, never for who created it.
//	M9 The alert is decided with the status, at the check. The queue sends what is in it: an
//	   alert queued before the window started is about a failure before the window.

// recheckWindows bounds how late a window starts or ends after the clock was set or the machine
// slept.
const recheckWindows = time.Minute

func (r *Runner) loadWindows(ctx context.Context) ([]maintenance.Window, error) {
	return maintenance.Load(ctx, store.New(r.st.R), func(id int64, err error) {
		r.log.Error("maintenance window ignored", "window", id, "err", err)
	})
}

// Windows returns the maintenance windows in effect. Do not change them.
func (r *Runner) Windows() []maintenance.Window {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.windows
}

// ReloadMaintenance applies the stored windows. Call it after every change to them; on return
// every monitor follows them, in the database too unless it is failing.
func (r *Runner) ReloadMaintenance(ctx context.Context) error {
	r.reload.Lock()
	defer r.reload.Unlock()
	r.syncAll()                                               // up to now the old windows apply
	windows, err := r.loadWindows(context.WithoutCancel(ctx)) // they are already saved
	if err != nil {
		return err
	}
	r.mu.Lock()
	r.windows = windows
	r.mu.Unlock()
	r.syncAll()
	r.wake()       // the next edge may be another
	_ = r.w.Sync() // on an error the writer retries
	return nil
}

func (r *Runner) wake() {
	select {
	case r.poke <- struct{}{}:
	default:
	}
}

// watchWindows starts and ends windows on time until ctx ends.
func (r *Runner) watchWindows() {
	t := time.NewTimer(0)
	defer t.Stop()
	for {
		select {
		case <-r.ctx.Done():
			return
		case <-t.C:
		case <-r.poke:
		}
		r.syncAll()
		r.mu.Lock()
		ids := make([]int64, 0, len(r.flipped))
		for id := range r.flipped {
			ids = append(ids, id)
		}
		clear(r.flipped)
		windows := r.windows
		r.mu.Unlock()
		if len(ids) > 0 {
			_ = r.w.Sync() // on an error the writer retries, and publishes the status itself
			if r.OnMaintenance != nil {
				r.OnMaintenance(ids)
			}
		}
		wait := recheckWindows
		if edge := maintenance.NextEdge(windows, time.Now()); !edge.IsZero() {
			wait = min(wait, time.Until(edge))
		}
		t.Reset(wait)
	}
}

func (r *Runner) syncAll() {
	r.mu.Lock()
	all := make([]*live, 0, len(r.live))
	for _, l := range r.live {
		all = append(all, l)
	}
	r.mu.Unlock()
	for _, l := range all {
		l.mu.Lock()
		if r.get(l.row.ID) == l { // else deleted while we waited for the lock
			r.sync(l)
		}
		l.mu.Unlock()
	}
}

// sync brings l up to date with the windows. Everything that reads or changes the state of a
// monitor calls it first, so no result can be judged by a window that has ended or not by one
// that has started. It reports whether a window ended, and then the next check is scheduled.
// Call with l.mu held.
func (r *Runner) sync(l *live) (ended bool) {
	windows, now := r.Windows(), time.Now()
	from := l.synced
	l.synced = now
	if l.state.Status == monitor.Paused {
		l.inWindow = false
		return false
	}
	active := maintenance.Active(windows, l.row.ID, l.tags, now)
	was := l.inWindow
	if was == active && (was || !maintenance.Touched(windows, l.row.ID, l.tags, from, now)) {
		return false
	}
	l.inWindow = active
	if l.docker { // the channels count from the first check after the end, see recordDocker
		r.dockerMu.Lock()
		if active {
			r.docker.covered(l.row.ID, true)
		} else {
			r.docker.uncounted(l.row.ID)
		}
		r.dockerMu.Unlock()
	}
	state := monitor.EndMaintenance(l.state)
	if active {
		state = monitor.StartMaintenance(l.state)
	}
	if state != l.state {
		l.state = state
		r.w.Add(stats.Beat{MonitorID: l.row.ID, Time: now, Status: state.Status, StatusChanged: true, StatusOnly: true})
	}
	r.mu.Lock()
	r.flipped[l.row.ID] = true
	r.mu.Unlock()
	r.wake()
	if !active {
		l.gen++
		l.lastPush = now
		delay := time.Duration(0)
		if l.row.Type == "push" {
			delay = interval(l.row) + pushGrace + time.Millisecond // when a missing signal shows
		}
		r.schedule(l.row.ID, delay)
	}
	return !active
}
