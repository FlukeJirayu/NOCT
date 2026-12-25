package monitor

import (
	"testing"
	"time"
)

type step struct {
	res        Result
	wantStatus Status
	wantAlert  Alert
	wantChange Status // "" = no status_changes row
	wantPrev   Status // checked only when wantChange is set
}

var (
	pass = Result{OK: true}
	fail = Result{OK: false}
)

// Each case is one scenario, run as a sequence of checks.
func TestNext(t *testing.T) {
	cases := []struct {
		name  string
		cfg   Config
		start State
		steps []step
	}{
		{
			name:  "row 1: first confirmed result is down, retries 0",
			cfg:   Config{Retries: 0},
			start: State{Status: Pending},
			steps: []step{{fail, Down, AlertDown, Down, Pending}},
		},
		{
			name:  "row 1: first confirmed result is down after retries",
			cfg:   Config{Retries: 1},
			start: State{Status: Pending},
			steps: []step{
				{fail, Pending, NoAlert, "", ""},
				{fail, Down, AlertDown, Down, Pending},
			},
		},
		{
			name:  "row 2: first confirmed result is up: recorded, not alerted",
			cfg:   Config{Retries: 1},
			start: State{Status: Pending},
			steps: []step{{pass, Up, NoAlert, Up, Pending}},
		},
		{
			name:  "row 3: up to down through pending",
			cfg:   Config{Retries: 2},
			start: State{Status: Up, LastConfirmed: Up},
			steps: []step{
				{fail, Pending, NoAlert, "", ""},
				{fail, Pending, NoAlert, "", ""},
				{fail, Down, AlertDown, Down, Up}, // previous is the confirmed up, not pending
			},
		},
		{
			name:  "row 3: up to down directly when retries is 0",
			cfg:   Config{Retries: 0},
			start: State{Status: Up, LastConfirmed: Up},
			steps: []step{{fail, Down, AlertDown, Down, Up}},
		},
		{
			name:  "row 4: down to up",
			cfg:   Config{Retries: 1},
			start: State{Status: Down, LastConfirmed: Down, Retries: 4, DownCount: 2},
			steps: []step{{pass, Up, AlertUp, Up, Down}},
		},
		{
			name:  "row 5: failure that recovers within retries is silent",
			cfg:   Config{Retries: 2},
			start: State{Status: Up, LastConfirmed: Up},
			steps: []step{
				{fail, Pending, NoAlert, "", ""},
				{pass, Up, NoAlert, "", ""},
			},
		},
		{
			name:  "row 6: still down re-alerts every N checks",
			cfg:   Config{Retries: 0, ResendEveryChecks: 3},
			start: State{Status: Up, LastConfirmed: Up},
			steps: []step{
				{fail, Down, AlertDown, Down, Up},
				{fail, Down, NoAlert, "", ""},
				{fail, Down, NoAlert, "", ""},
				{fail, Down, AlertStillDown, "", ""},
				{fail, Down, NoAlert, "", ""},
				{fail, Down, NoAlert, "", ""},
				{fail, Down, AlertStillDown, "", ""},
			},
		},
		{
			name:  "row 6: resendEveryChecks 0 never re-alerts",
			cfg:   Config{Retries: 0},
			start: State{Status: Down, LastConfirmed: Down},
			steps: []step{
				{fail, Down, NoAlert, "", ""},
				{fail, Down, NoAlert, "", ""},
				{fail, Down, NoAlert, "", ""},
			},
		},
		{
			name:  "row 7 side effect: resumed monitor that is still down alerts again",
			cfg:   Config{Retries: 0},
			start: Reset(Pause(State{Status: Down, LastConfirmed: Down, Retries: 9}).State).State,
			steps: []step{{fail, Down, AlertDown, Down, Pending}},
		},
		{
			name:  "row 7 side effect: resumed monitor that recovered does not alert up",
			cfg:   Config{Retries: 0},
			start: Reset(Pause(State{Status: Down, LastConfirmed: Down}).State).State,
			steps: []step{{pass, Up, NoAlert, Up, Pending}},
		},
		{
			name:  "upsideDown inverts before deciding",
			cfg:   Config{Retries: 0, UpsideDown: true},
			start: State{Status: Up, LastConfirmed: Up},
			steps: []step{
				{pass, Down, AlertDown, Down, Up},
				{fail, Up, AlertUp, Up, Down},
			},
		},
		{
			name:  "push status=down skips retries",
			cfg:   Config{Retries: 5},
			start: State{Status: Up, LastConfirmed: Up},
			steps: []step{{Result{SkipRetries: true}, Down, AlertDown, Down, Up}},
		},
		{
			name:  "down never falls back to pending, even with retries left",
			cfg:   Config{Retries: 5},
			start: State{Status: Up, LastConfirmed: Up},
			steps: []step{
				{Result{SkipRetries: true}, Down, AlertDown, Down, Up},
				{fail, Down, NoAlert, "", ""}, // e.g. a missed push heartbeat
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := tc.start
			for i, s := range tc.steps {
				out := Next(st, tc.cfg, s.res)
				if out.State.Status != s.wantStatus || out.Alert != s.wantAlert {
					t.Fatalf("step %d: status=%s alert=%q, want %s %q", i+1, out.State.Status, out.Alert, s.wantStatus, s.wantAlert)
				}
				switch {
				case s.wantChange == "" && out.Change != nil:
					t.Fatalf("step %d: unexpected status_changes row %+v", i+1, *out.Change)
				case s.wantChange != "" && (out.Change == nil || out.Change.Status != s.wantChange || out.Change.Previous != s.wantPrev):
					t.Fatalf("step %d: change=%+v, want %s (previous %s)", i+1, out.Change, s.wantChange, s.wantPrev)
				}
				st = out.State
			}
		})
	}
}

func TestCounters(t *testing.T) {
	cfg := Config{Retries: 1, ResendEveryChecks: 2}
	st := State{Status: Up, LastConfirmed: Up}

	st = Next(st, cfg, fail).State
	if st.Retries != 1 || st.Status != Pending {
		t.Fatalf("after 1 failure: %+v", st)
	}
	st = Next(st, cfg, fail).State
	if st.Retries != 2 || st.DownCount != 0 {
		t.Fatalf("after going down: %+v, want retries 2, downCount reset", st)
	}
	st = Next(st, cfg, fail).State
	if st.Retries != 3 || st.DownCount != 1 {
		t.Fatalf("retries must keep counting while down: %+v", st)
	}
	st = Next(st, cfg, pass).State
	if st.Retries != 0 || st.DownCount != 0 || st.LastConfirmed != Up {
		t.Fatalf("after recovery: %+v", st)
	}
}

func TestPauseReset(t *testing.T) {
	out := Pause(State{Status: Up, LastConfirmed: Up, Retries: 2, DownCount: 1})
	if out.State != (State{Status: Paused}) || !out.StatusChanged || out.Alert != NoAlert ||
		out.Change == nil || *out.Change != (Change{Status: Paused, Previous: Up}) {
		t.Errorf("Pause = %+v change %+v", out, out.Change)
	}
	out = Reset(out.State)
	if out.State != (State{Status: Pending}) || !out.StatusChanged || out.Change == nil || *out.Change != (Change{Status: Pending, Previous: Paused}) {
		t.Errorf("Reset = %+v change %+v", out, out.Change)
	}
	if out = Reset(State{Status: Pending, LastConfirmed: Up, Retries: 1}); out.StatusChanged || out.Change == nil || out.State != (State{Status: Pending}) {
		t.Errorf("Reset of pending = %+v change %+v, want a pending row and cleared state", out, out.Change)
	}
}

func TestInterval(t *testing.T) {
	const every, retry = time.Minute, 20 * time.Second
	for _, c := range []struct {
		st    State
		retry time.Duration
		want  time.Duration
	}{
		{State{Status: Pending}, retry, retry},
		{State{Status: Pending}, 0, every}, // retryIntervalSeconds null
		{State{Status: Up}, retry, every},
		{State{Status: Down}, retry, every},
	} {
		if got := c.st.Interval(every, c.retry); got != c.want {
			t.Errorf("%s with retry %v: %v, want %v", c.st.Status, c.retry, got, c.want)
		}
	}
}

// Checks inside a maintenance window, and its start and end.
func TestMaintenance(t *testing.T) {
	cfg := Config{Retries: 1, ResendEveryChecks: 1}
	fail, pass := Result{Maintenance: true}, Result{OK: true, Maintenance: true}
	for _, st := range []State{
		{Status: Pending}, {Status: Pending, LastConfirmed: Up, Retries: 1, Failed: true}, {Status: Up, LastConfirmed: Up},
		{Status: Down, LastConfirmed: Down, Retries: 4, DownCount: 3, Failed: true}, {Status: Maintenance, LastConfirmed: Down, Failed: true},
	} {
		for _, res := range []Result{fail, {SkipRetries: true, Maintenance: true}} {
			want := Outcome{State: State{Status: Maintenance, LastConfirmed: st.LastConfirmed, Failed: true}, StatusChanged: st.Status != Maintenance}
			if out := Next(st, cfg, res); out != want {
				t.Errorf("failure in %+v = %+v, want %+v", st, out, want)
			}
		}
	}
	if out := Next(State{Status: Maintenance, LastConfirmed: Up}, Config{UpsideDown: true}, pass); out.State.Status != Maintenance {
		t.Errorf("upside down: a pass is a failure, got %+v", out)
	}

	// A pass ends an outage from before the window, and says so. It is no news otherwise.
	if out := Next(State{Status: Maintenance, LastConfirmed: Down}, cfg, pass); out.Alert != AlertUp || out.Change == nil || *out.Change != (Change{Up, Down}) {
		t.Errorf("recovery of a known outage = %+v", out)
	}
	if out := Next(State{Status: Maintenance, LastConfirmed: Up}, cfg, pass); out.Alert != NoAlert || out.Change != nil || out.State.Status != Up {
		t.Errorf("recovery of a failure in the window = %+v", out)
	}
	if out := Next(State{Status: Maintenance}, cfg, pass); out.Alert != NoAlert || out.Change == nil || *out.Change != (Change{Up, Pending}) {
		t.Errorf("first pass of a new monitor = %+v", out)
	}

	for _, c := range []struct{ before, during, after State }{
		{State{Status: Up, LastConfirmed: Up}, State{Status: Up, LastConfirmed: Up}, State{Status: Up, LastConfirmed: Up}},
		{State{Status: Pending}, State{Status: Pending}, State{Status: Pending}},
		{State{Status: Pending, LastConfirmed: Up, Retries: 1, Failed: true}, State{Status: Maintenance, LastConfirmed: Up, Failed: true}, State{Status: Pending, LastConfirmed: Up, Failed: true}},
		{State{Status: Pending, Failed: true}, State{Status: Maintenance, Failed: true}, State{Status: Pending, Failed: true}}, // failed in a window that just ended
		{State{Status: Down, LastConfirmed: Down, Retries: 4, DownCount: 3, Failed: true}, State{Status: Maintenance, LastConfirmed: Down, Failed: true}, State{Status: Down, LastConfirmed: Down, Failed: true}},
	} {
		if got := StartMaintenance(c.before); got != c.during {
			t.Errorf("start in %+v = %+v, want %+v", c.before, got, c.during)
		}
		if got := EndMaintenance(c.during); got != c.after {
			t.Errorf("end in %+v = %+v, want %+v", c.during, got, c.after)
		}
	}
	if out := Pause(State{Status: Maintenance, LastConfirmed: Down}); *out.Change != (Change{Paused, Down}) {
		t.Errorf("pause = %+v", out.Change)
	}
	if out := Reset(State{Status: Maintenance, LastConfirmed: Up}); *out.Change != (Change{Pending, Pending}) {
		t.Errorf("reset = %+v", out.Change)
	}
}
