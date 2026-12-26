package runner

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/check"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

// Cases in which Docker answers about one container and not about another, or a request goes on
// after Docker is back, and what a restart of Noct keeps of them.

// logAlerts prints every alert of the channels with its time since start.
func logAlerts(t *testing.T, d *dockerRig, start time.Time, chans ...int64) {
	t.Helper()
	for _, ch := range chans {
		names, events := d.alerts(ch)
		for i, n := range names {
			t.Logf("channel %d: %v %s: %s", ch, events[i].Time.Sub(start), n, events[i].Message)
		}
	}
}

// an outage from 100 s to 300 s. Docker is back at 300 s. At 340.5 s the check of the group g
// gets a 502 for g2 (g1 answers). Is docker.reachable sent as if Docker answered without a break
// since about 300 s? With missing, g1 does not exist: its check then has a result, the monitor
// is down, and still Docker gave no answer about g2.
func TestDockerPartAnswerBreaksTheSteadyTime(t *testing.T) {
	for _, how := range []string{"group", "single", "missing"} {
		single := how == "single"
		dockerTest(t, nil, func(d *dockerRig) {
			chS, chG := d.channel(), d.channel()
			f := &tracedDocker{start: time.Now()}
			f.rule = func(name string, at time.Duration) (int, time.Duration) {
				switch {
				case at >= 100*time.Second && at < 300*time.Second:
					return 502, 0
				case name == "g2" && at >= 338*time.Second && at < 342*time.Second:
					return 502, 0
				case name == "g1" && how == "missing":
					return 404, 0
				}
				return 200, 0
			}
			d.dc.SetTransport(f)
			start := time.Now()
			time.Sleep(250 * time.Millisecond)
			d.monitorEvery(20*time.Second, store.CreateMonitorParams{Name: "s", TimeoutS: 10}, chS)
			time.Sleep(250 * time.Millisecond)
			cfg := `{"containers":["g1","g2"]}`
			if single {
				cfg = `{"containers":["g2"]}`
			}
			d.monitorEvery(20*time.Second, store.CreateMonitorParams{Name: "g", Type: "docker", Config: cfg, TimeoutS: 10}, chG)
			time.Sleep(15 * time.Minute)
			logAlerts(t, d, start, chS, chG)
			var breakEnd time.Duration
			for _, c := range f.log() {
				if !c.answered && c.begin >= 300*time.Second {
					t.Logf("no answer: %s %v -> %v", c.name, c.begin, c.end)
					breakEnd = max(breakEnd, c.end)
				}
			}
			took := d.after(start, chS, back)
			t.Logf("%s: reachable at %v, last request without an answer ended at %v", how, took, breakEnd)
			if breakEnd == 0 || took-breakEnd < 90*time.Second {
				t.Errorf("%s: docker.reachable at %v, only %v after a request about g2 got no answer at %v", how, took, took-breakEnd, breakEnd)
			}
		})
	}
}

// the container list never answers (a proxy gives 502 for it, see TestDockerListAlwaysSilent).
// Docker is away for 19 s: from 300 s it gives 502 at once, from 310 s it hangs, from 319 s on it
// answers everything again. README: "A shorter interruption sends nothing."
func TestDockerShortBreakWithLongTimeouts(t *testing.T) {
	shortBreak(t, 502, 319*time.Second, true)
}

// The same with a break of 11 s (502 for 10 s, then 1 s of requests that hang).
func TestDockerShortBreakOfElevenSeconds(t *testing.T) {
	shortBreak(t, 502, 311*time.Second, true)
}

// The same when the container list answers: then nothing is sent.
func TestDockerShortBreakWhileTheListAnswers(t *testing.T) {
	shortBreak(t, 200, 319*time.Second, false)
}

func shortBreak(t *testing.T, list int, until time.Duration, wantAlert bool) {
	dockerTest(t, nil, func(d *dockerRig) {
		chA, chB := d.channel(), d.channel()
		f := &tracedDocker{start: time.Now()}
		f.rule = func(name string, at time.Duration) (int, time.Duration) {
			switch {
			case name == "" && list != 200:
				return list, 0
			case at >= 300*time.Second && at < 310*time.Second:
				return 502, 0
			case at >= 310*time.Second && at < until:
				return 0, 0
			}
			return 200, 0
		}
		d.dc.SetTransport(f)
		start := time.Now()
		time.Sleep(100 * time.Millisecond)
		d.monitorEvery(5*time.Minute, store.CreateMonitorParams{Name: "a", TimeoutS: 60}, chA)
		time.Sleep(150 * time.Second)
		d.monitorEvery(5*time.Minute, store.CreateMonitorParams{Name: "b", TimeoutS: 60}, chB)
		time.Sleep(20 * time.Minute)
		logAlerts(t, d, start, chA, chB)
		for _, c := range f.log() {
			if c.begin >= 295*time.Second && c.begin < 450*time.Second {
				t.Logf("request %s %v -> %v answered %v", c.name, c.begin, c.end, c.answered)
			}
		}
		if n := d.tally(chA)[lost] + d.tally(chB)[lost]; n != 0 {
			t.Errorf("%d docker.unreachable for an interruption of %v", n, until-300*time.Second)
		} else if wantAlert {
			t.Logf("no alert")
		}
	})
}

// monitor a (every hour) alerts alone because Docker does not answer about it. Noct restarts.
// Then Docker answers about a again. README: "Noct goes on asking about it once a minute, and
// checks it at once when Docker answers."
func TestDockerAloneThenRestart(t *testing.T) {
	late := 0
	for i := range 4 {
		for _, restart := range []bool{false, true} {
			dockerTest(t, nil, func(d *dockerRig) {
				chA, chB := d.channel(), d.channel()
				f := &tracedDocker{start: time.Now()}
				f.rule = func(name string, at time.Duration) (int, time.Duration) {
					if name == "a" && at < 400*time.Second {
						return 502, 0
					}
					return 200, 0
				}
				d.dc.SetTransport(f)
				start := time.Now()
				d.monitorEvery(20*time.Second, store.CreateMonitorParams{Name: "b", TimeoutS: 10}, chB)
				time.Sleep(10 * time.Second)
				a := d.monitorEvery(time.Hour, store.CreateMonitorParams{Name: "a", TimeoutS: 10}, chA)
				time.Sleep(290 * time.Second)
				d.expect("alone", chA, "monitor.down a")
				if restart {
					d.stop()
					time.Sleep(20 * time.Second)
					d.start()
				}
				time.Sleep(100*time.Second + 10*time.Minute) // until 10 min after Docker answers about a again
				var status string
				_ = d.st.R.QueryRow("SELECT status FROM monitors WHERE id = ?", a.ID).Scan(&status)
				asked := 0
				for _, c := range f.log() {
					if c.name == "a" && c.begin >= 400*time.Second {
						asked++
					}
				}
				time.Sleep(time.Hour)
				took := d.after(start.Add(400*time.Second), chA, "monitor.up a")
				if status != "up" {
					if restart {
						late++
					}
					t.Logf("run %d restart=%v: 10 min after Docker answers about a again, a shows %s; Docker was asked about a %d times in those 10 min; monitor.up came after %v", i, restart, status, asked, took)
					if !restart {
						t.Errorf("without a restart a is still %s", status)
					}
				}
			})
		}
	}
	if late > 0 {
		t.Errorf("after a restart: in %d of 4 runs a still shows down 10 minutes after Docker answers about it again", late)
	}
}

// monitor m (one container) gets no answer from 100 s on. The group g has g1, which does not
// exist (or, in the other run, runs), and g2. From 104 s Docker hangs for g2, and from 112 s for
// everything: a total outage. The watch asks about g at 110.25 s: Docker answers about g1 at
// once, and the question waits 60 s for g2.
//
// R3 and the known limit: m may alert alone only if Docker answered about another container at
// most 80 s before.
func TestDockerAnswerLongBeforeTheEndOfAQuestion(t *testing.T) {
	for _, g1 := range []int{200, 404} {
		dockerTest(t, nil, func(d *dockerRig) {
			chM, chG := d.channel(), d.channel()
			f := &tracedDocker{start: time.Now()}
			f.rule = func(name string, at time.Duration) (int, time.Duration) {
				switch {
				case at >= 112*time.Second:
					return 0, 0
				case name == "m" && at >= 100*time.Second:
					return 502, 0
				case name == "g2" && at >= 104*time.Second:
					return 0, 0
				case name == "g1":
					return g1, 0
				}
				return 200, 0
			}
			d.dc.SetTransport(f)
			start := time.Now()
			time.Sleep(250 * time.Millisecond)
			d.monitorEvery(20*time.Second, store.CreateMonitorParams{Name: "m", TimeoutS: 10}, chM)
			time.Sleep(250 * time.Millisecond)
			d.monitorEvery(time.Hour, store.CreateMonitorParams{Name: "g", Type: "docker", Config: `{"containers":["g1","g2"]}`, TimeoutS: 60}, chG)
			time.Sleep(20 * time.Minute)
			var latest time.Duration
			for _, c := range f.log() {
				if c.answered {
					latest = max(latest, c.end)
				}
			}
			t.Logf("g1 answers %d: Docker's latest answer about any container: %v", g1, latest)
			logAlerts(t, d, start, chM, chG)
			names, events := d.alerts(chM)
			for i, n := range names {
				if at := events[i].Time.Sub(start); n == "monitor.down m" {
					// the beat has the time when the check or the question began; it ended up to 10 s later
					t.Errorf("g1 answers %d: monitor.down m alone from the request at %v, %v after Docker's latest answer about any container (%v), in a total outage", g1, at, at-latest, latest)
				}
			}
		})
	}
}

// as T11, but it is a check of g (every 20 s, at 120.5 s) that gets the answer about g1 and
// waits 60 s for g2. Docker is away for everything from 125 s.
func TestDockerAnswerLongBeforeTheEndOfACheck(t *testing.T) {
	dockerTest(t, nil, func(d *dockerRig) {
		chM, chG := d.channel(), d.channel()
		f := &tracedDocker{start: time.Now()}
		f.rule = func(name string, at time.Duration) (int, time.Duration) {
			switch {
			case at >= 125*time.Second:
				return 0, 0
			case name == "m" && at >= 100*time.Second:
				return 502, 0
			case name == "g2" && at >= 104*time.Second:
				return 0, 0
			case name == "g1":
				return 404, 0
			}
			return 200, 0
		}
		d.dc.SetTransport(f)
		start := time.Now()
		time.Sleep(250 * time.Millisecond)
		d.monitorEvery(20*time.Second, store.CreateMonitorParams{Name: "m", TimeoutS: 10}, chM)
		time.Sleep(250 * time.Millisecond)
		d.monitorEvery(20*time.Second, store.CreateMonitorParams{Name: "g", Type: "docker", Config: `{"containers":["g1","g2"]}`, TimeoutS: 60}, chG)
		time.Sleep(20 * time.Minute)
		var latest time.Duration
		for _, c := range f.log() {
			if c.answered {
				latest = max(latest, c.end)
			}
		}
		t.Logf("Docker's latest answer about any container: %v", latest)
		logAlerts(t, d, start, chM, chG)
		names, events := d.alerts(chM)
		for i, n := range names {
			if at := events[i].Time.Sub(start); n == "monitor.down m" && at-latest > 80*time.Second {
				t.Errorf("monitor.down m alone from the request at %v, %v after Docker's latest answer about any container (%v), in a total outage", at, at-latest, latest)
			}
		}
	})
}

// Monitor u is up, and its latest check got no answer when Noct restarts. Docker answers again
// by then. The watch that would have had it checked is gone, so the start checks it: at once,
// not at some moment of its interval.
func TestDockerUnknownThenRestart(t *testing.T) {
	for range 3 {
		dockerTest(t, nil, func(d *dockerRig) {
			ch := d.channel()
			f := &tracedDocker{start: time.Now()}
			f.rule = func(name string, at time.Duration) (int, time.Duration) {
				if at >= 250*time.Second && at < 315*time.Second {
					return 502, 0
				}
				return 200, 0
			}
			d.dc.SetTransport(f)
			u := d.monitorEvery(5*time.Minute, store.CreateMonitorParams{Name: "u", TimeoutS: 10}, ch)
			time.Sleep(305 * time.Second) // its second check, at 300 s, got no answer
			d.stop()
			time.Sleep(15 * time.Second)
			d.start()
			time.Sleep(20 * time.Second)
			var status string
			if err := d.st.R.QueryRow("SELECT status FROM heartbeats_raw WHERE monitor_id = ? ORDER BY time DESC LIMIT 1", u.ID).Scan(&status); err != nil {
				t.Fatal(err)
			}
			if status != "up" {
				t.Errorf("20 s after the restart the latest check of u is %s, want up", status)
			}
			if n := len(d.tally(ch)); n != 0 {
				t.Errorf("alerts %v, want none", d.tally(ch))
			}
		})
	}
}

// panickyList is Docker with a question whether it is there that panics a few times.
type panickyList struct {
	*check.Docker
	left atomic.Int32
}

func (p *panickyList) Answers(ctx context.Context) bool {
	if p.left.Add(-1) >= 0 {
		panic("boom")
	}
	return p.Docker.Answers(ctx)
}

// The question whether Docker is there panics. Like a check or a question about containers that
// does, it does not end Noct, and the watch goes on asking: the outage is told, and its end.
func TestDockerPanicInTheListQuestion(t *testing.T) {
	dockerTest(t, map[string]string{"web": "running", "db": "running"}, func(d *dockerRig) {
		d.stop()
		checker := check.NewChecker(d.dc, nil)
		api := &panickyList{Docker: checker.Docker}
		d.st, d.r, _, d.stop = bootAll(d.t, d.path, checker.Probe, api, nil)
		ch := d.channel()
		d.monitor(store.CreateMonitorParams{Name: "web"}, ch)
		d.monitor(store.CreateMonitorParams{Name: "db"}, ch)
		time.Sleep(30 * time.Second)
		api.left.Store(3)
		d.docker(true, 5*time.Minute)
		d.expect("away", ch, lost)
		if api.left.Load() > 0 {
			t.Fatal("the question did not panic three times")
		}
		api.left.Store(3)
		d.docker(false, 5*time.Minute)
		d.expect("back", ch, lost, back)
	})
}

// The only docker monitor has two containers, and Docker goes away slowly: the check at 3:00 gets
// an answer about g1 and none about g2, and from 3:05 nothing answers, the container list
// neither. The monitor was without an answer before Docker's last one, and still the outage is
// told as fast as when Docker goes away at once.
func TestDockerGoesAwaySlowly(t *testing.T) {
	for _, code := range []int{502, 0} {
		dockerTest(t, nil, func(d *dockerRig) {
			ch := d.channel()
			f := &tracedDocker{start: time.Now()}
			f.rule = func(name string, at time.Duration) (int, time.Duration) {
				if at >= 185*time.Second || name == "g2" && at >= 179*time.Second {
					return code, 0
				}
				return 200, 0
			}
			d.dc.SetTransport(f)
			start := time.Now()
			d.monitorEvery(time.Minute, store.CreateMonitorParams{Name: "g", Type: "docker", Config: `{"containers":["g1","g2"]}`, TimeoutS: 10}, ch)
			time.Sleep(10 * time.Minute)
			d.expect("away", ch, lost)
			if took := d.after(start.Add(185*time.Second), ch, lost); took > 70*time.Second {
				logAlerts(t, d, start, ch)
				t.Errorf("code %d: docker.unreachable %v after Docker's last answer, want within about a minute", code, took)
			}
		})
	}
}

// The latest check of u got no answer, a maintenance window over it has ended, and the check
// that the end asked for was under way when Noct restarted. The start checks u at once, and the
// window, which the new process sees as ended since the latest result, asks for the same check:
// that is one check, not two in a row.
func TestDockerRestartAfterAWindow(t *testing.T) {
	dockerTest(t, nil, func(d *dockerRig) {
		ch := d.channel()
		f := &tracedDocker{start: time.Now()}
		f.rule = func(name string, at time.Duration) (int, time.Duration) {
			if at >= 250*time.Second {
				return 0, 0
			}
			return 200, 0
		}
		d.dc.SetTransport(f)
		u := d.monitorEvery(5*time.Minute, store.CreateMonitorParams{Name: "u", TimeoutS: 60}, ch)
		time.Sleep(362 * time.Second) // the check of 300 s had no answer at 360 s
		d.maintain(2*time.Second, u.ID)
		time.Sleep(4 * time.Second) // the window is over, and its check hangs
		d.stop()
		d.start()
		restarted := time.Now()
		time.Sleep(200 * time.Second)
		var n int
		if err := d.st.R.QueryRow("SELECT count(*) FROM heartbeats_raw WHERE monitor_id = ? AND time >= ?", u.ID, restarted.UnixMilli()).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 1 {
			t.Errorf("%d checks of u in the 200 s after the restart, want 1: its interval is 5 minutes", n)
		}
	})
}
