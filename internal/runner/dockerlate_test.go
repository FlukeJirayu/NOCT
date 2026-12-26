package runner

import (
	"fmt"
	"hash/fnv"
	"strings"
	"testing"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/store"
)

// Cases in which an answer of Docker, or the lack of one, is known later than it came.

// Monitor g has g1 and g2, and Docker never answers about g2 (it hangs), so g has its own alert.
// Then Docker goes away for everything. How long until docker.unreachable? README: about 40 s
// with timeouts of 10 s, and "up to a minute longer" with a monitor that has its own alert.
func TestDockerOutageWithAlertedGroup(t *testing.T) {
	for _, hang := range []bool{false, true} {
		worst := time.Duration(0)
		for off := time.Duration(0); off < 60*time.Second; off += 3700 * time.Millisecond {
			dockerTest(t, nil, func(d *dockerRig) {
				chG, chS := d.channel(), d.channel()
				f := &tracedDocker{start: time.Now()}
				gone := 20*time.Minute + off
				f.rule = func(name string, at time.Duration) (int, time.Duration) {
					switch {
					case at >= gone && hang:
						return 0, 0
					case at >= gone:
						return 502, 0
					case name == "g2":
						return 0, 0
					}
					return 200, 0
				}
				d.dc.SetTransport(f)
				start := time.Now()
				time.Sleep(250 * time.Millisecond)
				d.monitorEvery(time.Minute, store.CreateMonitorParams{Name: "s", TimeoutS: 10}, chS)
				time.Sleep(250 * time.Millisecond)
				d.monitorEvery(time.Minute, store.CreateMonitorParams{Name: "t", TimeoutS: 10}, chS)
				time.Sleep(250 * time.Millisecond)
				d.monitorEvery(time.Minute, store.CreateMonitorParams{Name: "g", Type: "docker", Config: `{"containers":["g1","g2"]}`, TimeoutS: 60}, chG)
				time.Sleep(40 * time.Minute)
				took := d.after(start.Add(gone), chS, lost)
				worst = max(worst, took)
				// g is asked about at once, and a question about it that hangs takes its 60 s.
				// One that began in the first 20 s does not count, so g is asked about twice.
				if limit := map[bool]time.Duration{false: 110 * time.Second, true: 160 * time.Second}[hang]; took > limit {
					t.Errorf("hang=%v, Docker away at 20 min + %v: docker.unreachable after %v; channel of g: %v", hang, off, took, d.tally(chG))
				}
			})
		}
		t.Logf("hang=%v: worst %v", hang, worst)
	}
}

// A question about m that began at 110.5 s gets its answer at 159.5 s. Meanwhile a check of m got
// an answer (120.5 s), so nobody waits for the question any more, and the next check (140.5 s)
// got none. From 121 s on Docker gives 502 for every new request about m, and answers about x.
// The monitor alerts alone 2 minutes after 140.5 s, although Docker answered about m at 159.5 s.
func TestDockerLateAnswerToAQuestionCounts(t *testing.T) {
	dockerTest(t, nil, func(d *dockerRig) {
		chM, chX := d.channel(), d.channel()
		f := &tracedDocker{start: time.Now()}
		f.rule = func(name string, at time.Duration) (int, time.Duration) {
			if name != "m" {
				return 200, 0
			}
			switch {
			case at >= 100*time.Second && at < 101*time.Second:
				return 502, 0
			case at >= 110*time.Second && at < 111*time.Second:
				return 200, 49 * time.Second // the question
			case at >= 121*time.Second:
				return 502, 0
			}
			return 200, 0
		}
		d.dc.SetTransport(f)
		start := time.Now()
		time.Sleep(250 * time.Millisecond)
		d.monitorEvery(20*time.Second, store.CreateMonitorParams{Name: "x", TimeoutS: 10}, chX)
		time.Sleep(250 * time.Millisecond)
		d.monitorEvery(20*time.Second, store.CreateMonitorParams{Name: "m", TimeoutS: 60}, chM) // 0.5, 20.5 ...
		time.Sleep(10 * time.Minute)
		names, events := d.alerts(chM)
		t.Logf("channel of m: %v", names)
		for _, c := range f.log() {
			if c.name == "m" && c.begin >= 100*time.Second && c.begin < 280*time.Second {
				t.Logf("request about m: begin %v end %v answered %v", c.begin, c.end, c.answered)
			}
		}
		for i, n := range names {
			if n != "monitor.down m" {
				continue
			}
			at := events[i].Time.Sub(start)
			var latest time.Duration
			for _, c := range f.log() {
				if c.name == "m" && c.answered && c.end <= at {
					latest = max(latest, c.end)
				}
			}
			if at-latest < 2*time.Minute {
				t.Errorf("monitor.down m at %v with %q, but Docker answered about m at %v, %v before", at, events[i].Message, latest, at-latest)
			}
		}
	})
}

// Monitor g has the containers g1 and g2, monitor s has s. Docker stops answering about g2 at
// 95 s (it hangs). At 165 s Docker goes away for everything (502), the list too. The check of g
// that began at 160.5 s got its answer about g1 at once, before Docker went away, and waits for
// g2 until 220.5 s.
//
// README: Docker counts as unreachable "when every docker monitor was asked without an answer
// 20 seconds or more after the first monitor that had its answers got none. With timeouts of 10
// seconds that is about 40 seconds." And a monitor alerts alone "if Docker answers other
// monitors, but not this one". Here Docker answers nobody from 165 s on.
func TestDockerPartAnswerCountsWhenItCame(t *testing.T) {
	dockerTest(t, nil, func(d *dockerRig) {
		chG, chS := d.channel(), d.channel()
		f := &tracedDocker{start: time.Now()}
		gone := 165 * time.Second
		f.rule = func(name string, at time.Duration) (int, time.Duration) {
			switch {
			case at >= gone:
				return 502, 0
			case name == "g2" && at >= 95*time.Second:
				return 0, 0
			}
			return 200, 0
		}
		d.dc.SetTransport(f)
		start := time.Now()
		time.Sleep(250 * time.Millisecond)
		d.monitorEvery(20*time.Second, store.CreateMonitorParams{Name: "s", TimeoutS: 10}, chS)
		time.Sleep(250 * time.Millisecond)
		d.monitorEvery(20*time.Second, store.CreateMonitorParams{Name: "g", Type: "docker", Config: `{"containers":["g1","g2"]}`, TimeoutS: 60}, chG) // 0.5, 20.5 ... 100.5 to 160.5, 160.5 to 220.5
		time.Sleep(15 * time.Minute)
		var latest time.Duration
		for _, c := range f.log() {
			if c.answered {
				latest = max(latest, c.end)
			}
		}
		t.Logf("Docker's latest answer about any container: %v", latest)
		for _, ch := range []int64{chG, chS} {
			names, events := d.alerts(ch)
			for i, n := range names {
				at := events[i].Time.Sub(start)
				t.Logf("channel %d: %v %s: %s", ch, at, n, events[i].Message)
				if strings.HasPrefix(n, "monitor.down") && at-latest > 80*time.Second {
					t.Errorf("%s at %v, as if Docker answered about others, but its latest answer about any container was at %v, %v before", n, at, latest, at-latest)
				}
			}
			if took := d.after(start.Add(gone), ch, lost); took > 90*time.Second {
				t.Errorf("channel %d: docker.unreachable %v after Docker went away for everything, want about 40 to 80 s", ch, took)
			}
		}
	})
}

// Docker is away from 100 s to 318 s (502 for everything). After that it answers: the check of
// x at 320.25 s is the first answer. The question of the watch about m that begins at 323 s
// hangs for the timeout of m (60 s). A check of m gets its answer at 370.5 s, so nobody waits for
// the question any more, and that it ends without an answer at 383 s is not counted.
//
// README: "You get one alert when Docker is back, after it has answered for 90 seconds without a
// break: every check and every question that began in that time got its answer."
func TestDockerLateQuestionBreaksTheSteadyTime(t *testing.T) {
	dockerTest(t, nil, func(d *dockerRig) {
		ch := d.channel()
		f := &tracedDocker{start: time.Now()}
		f.rule = func(name string, at time.Duration) (int, time.Duration) {
			switch {
			case name == "z" && at >= 83*time.Second && at < 84*time.Second:
				return 502, 0 // so that the watch asks at 93, 103 ... s
			case at >= 100*time.Second && at < 318*time.Second:
				return 502, 0
			case name == "m" && at >= 323*time.Second && at < 323400*time.Millisecond:
				return 0, 0 // the question
			}
			return 200, 0
		}
		d.dc.SetTransport(f)
		start := time.Now()
		time.Sleep(250 * time.Millisecond)
		d.monitorEvery(20*time.Second, store.CreateMonitorParams{Name: "x", TimeoutS: 10}, ch) // 0.25, 20.25 ...
		time.Sleep(2750 * time.Millisecond)
		d.monitorEvery(20*time.Second, store.CreateMonitorParams{Name: "z", TimeoutS: 10}, ch) // 3, 23 ...
		time.Sleep(7500 * time.Millisecond)
		d.monitorEvery(time.Minute, store.CreateMonitorParams{Name: "m", TimeoutS: 60}, ch) // 10.5, 70.5 ... 370.5
		time.Sleep(15 * time.Minute)
		names, events := d.alerts(ch)
		t.Logf("alerts: %v", names)
		var first time.Duration
		for _, c := range f.log() {
			if c.name == "m" && c.begin >= 300*time.Second && c.begin < 420*time.Second {
				t.Logf("request about %s: %v to %v, answered %v", c.name, c.begin, c.end, c.answered)
			}
			if c.answered && c.begin >= 318*time.Second && (first == 0 || c.end < first) {
				first = c.end
			}
		}
		t.Logf("first answer after the outage: %v", first)
		for i, n := range names {
			if n != back {
				continue
			}
			at := events[i].Time.Sub(start)
			t.Logf("docker.reachable at %v", at)
			for _, c := range f.log() {
				if !c.answered && c.begin > first && c.end <= at && at-c.end < dockerSteady {
					t.Errorf("docker.reachable at %v, but the request about %s that began at %v, after the first answer at %v, ended without an answer at %v: the 90 seconds begin again then", at, c.name, c.begin, first, c.end)
				}
			}
		}
	})
}

// Docker answers half of the requests for a while (the others hang), then it is away for
// everything. How many monitors alert alone ("Docker does not answer about ...") although
// Docker is away for all of them, and how long after Docker's latest answer?
func TestDockerFlakyThenAway(t *testing.T) {
	for _, tc := range []struct {
		n, groups int
		flaky     time.Duration
	}{{60, 0, 80 * time.Second}, {60, 6, 80 * time.Second}, {20, 0, 80 * time.Second}, {20, 2, 80 * time.Second}, {60, 0, 150 * time.Second}} {
		dockerTest(t, nil, func(d *dockerRig) {
			ch := d.channel()
			f := &tracedDocker{start: time.Now()}
			from := 10 * time.Minute
			f.rule = func(name string, at time.Duration) (int, time.Duration) {
				switch {
				case at >= from+tc.flaky:
					return 0, 0
				case at >= from:
					h := fnv.New32a()
					_, _ = fmt.Fprint(h, name, at)
					if h.Sum32()>>4%2 == 0 {
						return 0, 0
					}
				}
				return 200, 0
			}
			d.dc.SetTransport(f)
			start := time.Now()
			for i := range tc.n {
				p := store.CreateMonitorParams{Name: fmt.Sprintf("c%02d", i), TimeoutS: 10}
				if i < tc.groups {
					p.Type, p.Config, p.TimeoutS = "docker", fmt.Sprintf(`{"containers":["c%02da","c%02db"]}`, i, i), 60
				}
				d.monitor(p, ch)
				time.Sleep(time.Minute / time.Duration(tc.n))
			}
			time.Sleep(30 * time.Minute)
			var latest time.Duration
			for _, c := range f.log() {
				if c.answered {
					latest = max(latest, c.end)
				}
			}
			names, events := d.alerts(ch)
			alone, late := 0, 0
			var lostAt time.Duration
			for i, n := range names {
				at := events[i].Time.Sub(start)
				if strings.HasPrefix(n, "monitor.down") {
					alone++
					if at > latest+80*time.Second {
						late++
					}
				}
				if n == lost && lostAt == 0 {
					lostAt = at
				}
			}
			t.Logf("%d monitors (%d of several containers), half of the requests hang from %v, all from %v; Docker's latest answer at %v: %d monitor.down, of them %d began more than 80 s after that answer; docker.unreachable at %v",
				tc.n, tc.groups, from, from+tc.flaky, latest, alone, late, lostAt)
			if took := lostAt - (from + tc.flaky); took > 110*time.Second {
				t.Errorf("docker.unreachable %v after Docker went away for everything; README: about 40 s with timeouts of 10 s, up to a minute longer with a monitor that has its own alert", took)
			}
			if late > 0 {
				t.Errorf("%d monitors alerted alone by a check or question that began more than 80 s after Docker's latest answer about any container", late)
			}
		})
	}
}
