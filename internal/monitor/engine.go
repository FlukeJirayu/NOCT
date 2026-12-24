// Package monitor decides a monitor's status after each check.
// Everything here is pure: callers load State (stats.LoadState), call Next, and persist the Outcome.
package monitor

import "time"

type Status string

const (
	Up          Status = "up"
	Down        Status = "down"
	Pending     Status = "pending"
	Maintenance Status = "maintenance" // the last check failed inside a maintenance window
	Paused      Status = "paused"
	// Unknown is the status of a check, never of a monitor: Docker could not be reached.
	Unknown Status = "unknown"
)

// State is what the engine needs between checks. After a restart it is rebuilt from
// monitors.status, the latest status_changes row and the latest heartbeat.
type State struct {
	Status Status
	// LastConfirmed is Up or Down, or "" (null) after create, resume or a resetting PUT.
	LastConfirmed Status
	Retries       int // consecutive failures; keeps counting while down
	DownCount     int // checks since the last down alert, for resendEveryChecks
	// Failed: the last check failed. The counters cannot say so after a maintenance window, which
	// clears them.
	Failed bool
}

// Config is the part of a monitor's settings the engine reads.
type Config struct {
	Retries           int // failures tolerated before down
	ResendEveryChecks int // 0 = never re-alert
	UpsideDown        bool
}

// Result of one check.
type Result struct {
	OK bool
	// SkipRetries makes a failure go down at once (push with status=down).
	SkipRetries bool
	// Maintenance: a maintenance window covers the check.
	Maintenance bool
}

type Alert string

const (
	NoAlert   Alert = ""
	AlertDown Alert = "monitor.down"
	AlertUp   Alert = "monitor.up"
	// AlertStillDown is the resendEveryChecks reminder.
	AlertStillDown Alert = "monitor.still_down"
)

// Outcome tells the caller what to persist and send.
type Outcome struct {
	State State
	// StatusChanged: update monitors.status and publish monitor.updated.
	StatusChanged bool
	// Change, when non-nil, is the status_changes row to insert.
	Change *Change
	Alert  Alert
}

type Change struct {
	Status   Status
	Previous Status // "" when there is none
}

// Next applies one check result. It must not be called for paused monitors.
func Next(st State, cfg Config, res Result) Outcome {
	ok := res.OK != cfg.UpsideDown // invert before deciding

	next := st
	next.Failed = !ok
	switch {
	case ok:
		next.Status, next.Retries = Up, 0
	case res.Maintenance:
		// Expected, so nothing is counted, recorded or sent, whatever came before.
		next = State{Status: Maintenance, LastConfirmed: st.LastConfirmed, Failed: true}
		return Outcome{State: next, StatusChanged: st.Status != Maintenance}
	// Already down stays down: there is no down -> pending edge.
	case !res.SkipRetries && st.Status != Down && st.Retries < cfg.Retries:
		next.Status, next.Retries = Pending, st.Retries+1
	default:
		next.Status, next.Retries = Down, st.Retries+1
	}

	out := Outcome{State: next, StatusChanged: next.Status != st.Status}
	switch {
	case next.Status == Pending:
		// Not confirmed: nothing recorded or sent, down counter untouched.
	case next.Status != st.LastConfirmed:
		// The one rule: a new confirmed status is recorded and alerted,
		// except the first confirmed up.
		prev := st.LastConfirmed
		if prev == "" {
			prev = st.Status // e.g. pending after a resume
		}
		if prev == Maintenance {
			prev = Pending // status_changes never says maintenance: a window records nothing
		}
		out.Change = &Change{Status: next.Status, Previous: prev}
		if st.LastConfirmed != "" || next.Status == Down {
			out.Alert = map[Status]Alert{Up: AlertUp, Down: AlertDown}[next.Status]
		}
		out.State.LastConfirmed = next.Status
		out.State.DownCount = 0
	case next.Status == Down:
		out.State.DownCount = st.DownCount + 1
		if cfg.ResendEveryChecks > 0 && out.State.DownCount >= cfg.ResendEveryChecks {
			out.Alert = AlertStillDown
			out.State.DownCount = 0
		}
	default: // up again, same as last confirmed
		out.State.DownCount = 0
	}
	return out
}

// StartMaintenance is for a maintenance window that starts to cover the monitor. A monitor that
// is failing shows maintenance at once; LastConfirmed stays, so an outage that was alerted before
// the window goes on, and the check that ends it sends the recovery alert.
func StartMaintenance(st State) State {
	if st.Failed {
		st.Status = Maintenance
	}
	st.Retries, st.DownCount = 0, 0
	return st
}

// EndMaintenance is for the end of the last window that covers the monitor. Whatever failed in
// the window does not count: the monitor needs its usual failures after the end to go down. An
// outage from before the window was alerted already, so that monitor is simply down again.
func EndMaintenance(st State) State {
	if st.Status == Maintenance {
		st.Status = Pending
		if st.LastConfirmed == Down {
			st.Status = Down
		}
	}
	st.Retries, st.DownCount = 0, 0
	return st
}

// Pause stops checks: status becomes paused and the confirmed status is forgotten.
func Pause(st State) Outcome { return reset(st, Paused) }

// Reset is for resume and for a PUT that changes check settings: back to pending with
// fresh counters. A paused monitor edited by PUT stays paused; do not call Reset for it.
func Reset(st State) Outcome { return reset(st, Pending) }

// Always records a row, even pending -> pending: after a restart that row is the only sign
// the counters and lastConfirmed were cleared.
func reset(st State, to Status) Outcome {
	prev := st.Status
	if prev == Maintenance { // as in Next, but an outage from before the window ends here
		prev = Pending
		if st.LastConfirmed == Down {
			prev = Down
		}
	}
	return Outcome{
		State:         State{Status: to},
		StatusChanged: st.Status != to,
		Change:        &Change{Status: to, Previous: prev},
	}
}

// Interval is the delay before the next check: retryInterval while pending, if set.
func (st State) Interval(interval, retryInterval time.Duration) time.Duration {
	if st.Status == Pending && retryInterval > 0 {
		return retryInterval
	}
	return interval
}
