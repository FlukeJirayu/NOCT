package runner

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/store"
)

// retries is the highest count of failures in a row that monitor id reached.
func (d *dockerRig) retries(id int64) int {
	d.t.Helper()
	return d.count("SELECT coalesce(max(retries), 0) FROM heartbeats_raw WHERE monitor_id = ?", id)
}

// The watch asks Docker every few seconds while it is unsure of it. A container that fails for
// three minutes is one failure for a monitor that is checked every five, however often the watch
// asked: the retries are not used up, and there is no alert.
func TestDockerQuestionsKeepRetries(t *testing.T) {
	for _, tc := range []struct {
		name string
		back func(f *fakeDocker) // Docker after five minutes without an answer
	}{
		{"every answer is slow after a hang", func(f *fakeDocker) { f.inspectTakes, f.listTakes = 6*time.Second, 6*time.Second }},
		{"the list is blocked after an outage", func(f *fakeDocker) { f.list = 504 }},
		{"all is well after an outage", func(*fakeDocker) {}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dockerTest(t, running(2), func(d *dockerRig) {
				ch := d.channel()
				a := d.monitorEvery(5*time.Minute, store.CreateMonitorParams{Name: "c00", Retries: 3}, ch).ID
				time.Sleep(30 * time.Second)
				b := d.monitorEvery(5*time.Minute, store.CreateMonitorParams{Name: "c01", Retries: 3}, ch).ID
				time.Sleep(6 * time.Minute)
				d.fake.set(func() { d.fake.hang, d.fake.down = true, true })
				time.Sleep(5 * time.Minute)
				d.fake.set(func() {
					d.fake.hang, d.fake.down = false, false
					tc.back(d.fake)
					d.fake.containers["c00"], d.fake.containers["c01"] = "restarting", "restarting"
				})
				time.Sleep(3 * time.Minute)
				d.fake.set(func() { d.fake.containers["c00"], d.fake.containers["c01"] = "running", "running" })
				time.Sleep(20 * time.Minute)
				if n := d.tally(ch); n["monitor.down c00"]+n["monitor.down c01"] > 0 {
					t.Errorf("alerts %v, want no monitor.down: 3 retries 5 minutes apart cover 3 minutes", n)
				}
				for _, id := range []int64{a, b} {
					if n := d.retries(id); n > 1 {
						t.Errorf("monitor %d counted %d failures in 3 minutes, with 5 minutes between checks", id, n)
					}
					d.status("at the end", id, "up up")
				}
			})
		})
	}
}

// Without an outage: Docker does not answer about one container, so the watch asks about another
// one every few seconds. What Docker then says about that container is not used: it fails and
// runs again between two checks of its monitor, and nothing of that shows, alerts or counts.
func TestDockerQuestionsChangeNothing(t *testing.T) {
	for _, tc := range []struct {
		list  int
		takes time.Duration
		state string
	}{{200, 0, "restarting"}, {504, 0, "restarting"}, {200, 6 * time.Second, "restarting"}, {504, 0, "flaky"}} {
		dockerTest(t, map[string]string{"b": "running", "c": "running"}, func(d *dockerRig) {
			ch, other := d.channel(), d.channel()
			d.fake.set(func() { d.fake.list, d.fake.listTakes = tc.list, tc.takes })
			c := d.monitorEvery(5*time.Minute, store.CreateMonitorParams{Name: "c"}, other).ID
			time.Sleep(10 * time.Second)
			d.monitorEvery(time.Minute, store.CreateMonitorParams{Name: "b"}, ch)
			time.Sleep(4*time.Minute + 55*time.Second)
			const beats = "SELECT count(*) FROM heartbeats_raw WHERE monitor_id = ?"
			before, asked := d.count(beats, c), d.fake.inspected("c")
			d.fake.set(func() { d.fake.containers["b"], d.fake.containers["c"] = "504", tc.state })
			time.Sleep(100 * time.Second)
			d.fake.set(func() { d.fake.containers["c"] = "running" })
			time.Sleep(3 * time.Minute)
			d.status("c", c, "up up")
			d.expect("c alerts nobody", other)
			if n := d.count(beats, c) - before; n != 0 {
				t.Errorf("%+v: %d checks of c stored between the two that were due", tc, n)
			}
			// Without the list, the watch asks about c every 10 s until b has its alert.
			if n, want := d.fake.inspected("c")-asked, map[bool]int{true: 5, false: 1}[tc.list != 200 || tc.takes > 0]; n < want {
				t.Errorf("%+v: Docker was asked about c %d times, want at least %d", tc, n, want)
			}
			if n := d.count("SELECT coalesce(sum(down), 0) FROM heartbeats_1h WHERE monitor_id = ?", c); n != 0 {
				t.Errorf("%+v: %d failed checks of c in the uptime, want 0", tc, n)
			}
			d.expect("b alone", ch, "monitor.down b")
		})
	}
}

// A container that stopped while Docker was away is found by the check that follows Docker's
// first answer, and the monitor goes down after its retries, an interval apart.
func TestDockerStoppedInOutageGoesDown(t *testing.T) {
	dockerTest(t, running(2), func(d *dockerRig) {
		ch := d.channel()
		d.monitorEvery(2*time.Minute, store.CreateMonitorParams{Name: "c00", Retries: 2}, ch)
		time.Sleep(30 * time.Second)
		d.monitorEvery(2*time.Minute, store.CreateMonitorParams{Name: "c01", Retries: 2}, ch)
		time.Sleep(3 * time.Minute)
		d.docker(true, 5*time.Minute)
		begin := time.Now()
		d.fake.set(func() { d.fake.down, d.fake.list, d.fake.containers["c00"] = false, 504, "exited" })
		time.Sleep(20 * time.Minute)
		if n := d.tally(ch); n["monitor.down c00"] != 1 || n["monitor.down c01"] != 0 {
			t.Errorf("alerts %v, want one monitor.down c00", n)
		}
		// Three failures two minutes apart. The first is within a minute, since the list is blocked.
		if got := d.after(begin, ch, "monitor.down c00"); got < 4*time.Minute || got > 5*time.Minute+10*time.Second {
			t.Errorf("monitor.down %v after the container stopped, want 4 to 5 minutes", got)
		}
	})
}

// A monitor that has its own alert, because Docker answers about others but not about it, is no
// witness of an outage. When a second container gets no answer, a third one is asked first.
func TestDockerAlertedIsNoWitness(t *testing.T) {
	for _, list := range []int{200, 504} {
		dockerTest(t, map[string]string{"a": "504", "b": "running", "c": "running"}, func(d *dockerRig) {
			ch, other := d.channel(), d.channel()
			d.fake.set(func() { d.fake.list = list })
			d.monitorEvery(time.Hour, store.CreateMonitorParams{Name: "c"}, other)
			time.Sleep(5 * time.Second)
			d.monitorEvery(time.Minute, store.CreateMonitorParams{Name: "a"}, ch)
			d.monitorEvery(20*time.Second, store.CreateMonitorParams{Name: "b"}, ch)
			time.Sleep(10*time.Minute + 10*time.Second)
			d.expect("a alone", ch, "monitor.down a")

			d.fake.set(func() { d.fake.containers["b"] = "504" })
			time.Sleep(45 * time.Second)
			d.fake.set(func() { d.fake.containers["b"] = "running" })
			time.Sleep(10 * time.Minute)
			d.expect("b had no answer for 45 s", ch, "monitor.down a")

			d.fake.set(func() { d.fake.containers["b"] = "504" })
			time.Sleep(10 * time.Minute)
			d.expect("b has no answer", ch, "monitor.down a", "monitor.down b")
			d.expect("c answers all the time", other)
		})
	}
}

// Two of three monitors get no answer at the same moment, and the third one is not due for
// minutes: it is asked before anyone hears of an outage.
func TestDockerTwoOfThreeSilent(t *testing.T) {
	dockerTest(t, map[string]string{"a": "running", "b": "running", "c": "running"}, func(d *dockerRig) {
		ch, other := d.channel(), d.channel()
		d.monitorEvery(5*time.Minute, store.CreateMonitorParams{Name: "c"}, other)
		time.Sleep(5 * time.Second)
		d.monitorEvery(20*time.Second, store.CreateMonitorParams{Name: "a"}, ch)
		d.monitorEvery(20*time.Second, store.CreateMonitorParams{Name: "b"}, ch)
		time.Sleep(5*time.Minute + 10*time.Second)
		d.fake.set(func() { d.fake.containers["a"], d.fake.containers["b"] = "504", "504" })
		time.Sleep(15 * time.Minute)
		got, _ := d.alerts(ch)
		slices.Sort(got)
		if want := []string{"monitor.down a", "monitor.down b"}; !slices.Equal(got, want) {
			t.Errorf("got %q, want %q", got, want)
		}
		d.expect("c answers all the time", other)
	})
}

// The only docker monitor is paused during an outage. It is the same outage when the monitor is
// resumed, and when Docker is back the channel that heard of the outage hears of its end. When
// no monitor is left to check, the question whether Docker is there decides that.
func TestDockerOutageSurvivesPause(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct{ resume, deaf bool }{{true, false}, {false, false}, {true, true}, {false, true}} {
		dockerTest(t, running(1), func(d *dockerRig) {
			away := func(on bool) { // deaf: Docker answers the list, but no check
				d.fake.set(func() { d.fake.down, d.fake.deaf = on && !tc.deaf, on && tc.deaf })
			}
			ch := d.channel()
			m := d.monitor(store.CreateMonitorParams{Name: "c00"}, ch)
			time.Sleep(30 * time.Second)
			away(true)
			time.Sleep(5 * time.Minute)
			if err := d.r.Pause(ctx, m.ID); err != nil {
				t.Fatal(err)
			}
			time.Sleep(time.Minute)
			if tc.resume {
				if err := d.r.Resume(ctx, m.ID); err != nil {
					t.Fatal(err)
				}
			}
			time.Sleep(20 * time.Minute)
			if tc.deaf && !tc.resume { // the list is all that is left to ask, and it answers
				d.expect("no monitor is left", ch, lost, back)
			} else {
				d.expect("Docker is still away", ch, lost)
			}
			away(false)
			time.Sleep(10 * time.Minute)
			d.expect("Docker is back", ch, lost, back)
			if n := d.count("SELECT count(*) FROM docker_outage WHERE open = 1"); n != 0 {
				t.Errorf("%+v: %d channels with an open outage, want 0", tc, n)
			}
		})
	}
}

// Docker gets slow: too slow for two monitors with a short timeout, not for a third one that is
// not due for minutes. That one is asked, and while its answer is on the way nobody hears of an
// outage. It was no witness of an interruption before, and is none now.
func TestDockerSlowForShortTimeouts(t *testing.T) {
	dockerTest(t, running(3), func(d *dockerRig) {
		ch, other := d.channel(), d.channel()
		d.monitorEvery(5*time.Minute, store.CreateMonitorParams{Name: "c02", TimeoutS: 60}, other)
		time.Sleep(5 * time.Second)
		d.monitorEvery(20*time.Second, store.CreateMonitorParams{Name: "c00"}, ch)
		d.monitorEvery(20*time.Second, store.CreateMonitorParams{Name: "c01"}, ch)
		time.Sleep(time.Minute)
		d.docker(true, 15*time.Second) // too short to tell anyone, but all three had no answer
		d.docker(false, 5*time.Minute)
		d.fake.set(func() { d.fake.inspectTakes = 25 * time.Second })
		time.Sleep(10 * time.Minute)
		got, _ := d.alerts(ch)
		slices.Sort(got)
		if want := []string{"monitor.down c00", "monitor.down c01"}; !slices.Equal(got, want) {
			t.Errorf("got %q, want %q", got, want)
		}
		d.expect("c02 answers in time", other)
	})
}

// With many monitors that are not due for minutes, an outage is known as soon as one of them
// was asked: nobody waits until each one had its turn.
func TestDockerOutageWithManyIdleMonitors(t *testing.T) {
	dockerTest(t, running(9), func(d *dockerRig) {
		ch := d.channel()
		for i := range 8 {
			d.monitorEvery(10*time.Minute, store.CreateMonitorParams{Name: fmt.Sprintf("c%02d", i)}, ch)
		}
		time.Sleep(5 * time.Second)
		d.monitorEvery(20*time.Second, store.CreateMonitorParams{Name: "c08"}, ch)
		time.Sleep(time.Minute)
		begin := time.Now()
		d.docker(true, 5*time.Minute)
		if got := d.after(begin, ch, lost); got > time.Minute {
			t.Errorf("docker.unreachable %v after Docker went away, want within a minute", got)
		}
	})
}

// The same when the two do not lose their answers at the same moment, also when the question
// whether Docker is there gets no answer: the second of them is no sign that nobody answers.
func TestDockerTwoOfThreeSilentApart(t *testing.T) {
	for _, tc := range []struct {
		name string
		list func(f *fakeDocker)
	}{
		{"the list is blocked", func(f *fakeDocker) { f.list = 504 }},
		{"the list takes 6 s", func(f *fakeDocker) { f.listTakes = 6 * time.Second }},
		{"the list answers", func(*fakeDocker) {}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dockerTest(t, map[string]string{"a": "running", "b": "running", "c": "running"}, func(d *dockerRig) {
				ch, other := d.channel(), d.channel()
				d.fake.set(func() { tc.list(d.fake) })
				d.monitorEvery(time.Hour, store.CreateMonitorParams{Name: "c"}, other)
				time.Sleep(2 * time.Second)
				d.monitorEvery(20*time.Second, store.CreateMonitorParams{Name: "a"}, ch)
				time.Sleep(5 * time.Second)
				d.monitorEvery(20*time.Second, store.CreateMonitorParams{Name: "b"}, ch)
				time.Sleep(5*time.Minute + time.Second)
				asked := d.fake.inspected("c")
				d.fake.set(func() { d.fake.containers["a"], d.fake.containers["b"] = "504", "504" })
				time.Sleep(15 * time.Minute)
				if n := d.tally(ch); len(n) != 2 || n["monitor.down a"] != 1 || n["monitor.down b"] != 1 {
					t.Errorf("alerts %v, want monitor.down a and monitor.down b: c answers", n)
				}
				d.expect("c answers all the time", other)
				if d.fake.inspected("c") == asked {
					t.Error("c was not asked once in 15 minutes")
				}
			})
		})
	}
}

// Three of four monitors fail by themselves, so the watch believes for a moment that nobody
// answers. It goes on asking, and the fourth one says that Docker is there: each of the three
// gets its own alert, as fast as otherwise.
func TestDockerThreeOfFourSilent(t *testing.T) {
	dockerTest(t, running(4), func(d *dockerRig) {
		ch := d.channel()
		d.monitorEvery(time.Hour, store.CreateMonitorParams{Name: "c03"}, ch)
		time.Sleep(2 * time.Second)
		d.monitorEvery(time.Hour, store.CreateMonitorParams{Name: "c02"}, ch)
		time.Sleep(2 * time.Second)
		d.monitorEvery(20*time.Second, store.CreateMonitorParams{Name: "c00"}, ch)
		d.monitorEvery(20*time.Second, store.CreateMonitorParams{Name: "c01"}, ch)
		time.Sleep(5 * time.Minute)
		d.fake.set(func() {
			d.fake.list = 504
			for _, name := range []string{"c00", "c01", "c02"} {
				d.fake.containers[name] = "504"
			}
		})
		time.Sleep(10 * time.Minute)
		n := d.tally(ch)
		for _, name := range []string{"c00", "c01", "c02"} {
			if n["monitor.down "+name] != 1 {
				t.Errorf("alerts %v, want monitor.down %s", n, name)
			}
		}
		if n[lost] > 1 || n[lost] != n[back] {
			t.Errorf("alerts %v: an outage that was told must be over, since c03 answers", n)
		}
		d.status("c03", 1, "up up")
	})
}

// With no monitor left, the outage ends only when Docker answered the list for 90 seconds
// without a break.
func TestDockerOutageWithoutMonitorsNeedsSteady(t *testing.T) {
	ctx := context.Background()
	dockerTest(t, running(1), func(d *dockerRig) {
		ch := d.channel()
		m := d.monitor(store.CreateMonitorParams{Name: "c00"}, ch)
		time.Sleep(30 * time.Second)
		d.docker(true, 5*time.Minute)
		if err := d.r.Pause(ctx, m.ID); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		d.docker(false, 15*time.Second)
		d.docker(true, 80*time.Second)
		d.docker(false, 15*time.Second)
		d.docker(true, 30*time.Minute)
		d.expect("Docker never answered for 90 s without a break", ch, lost)
		if err := d.r.Resume(ctx, m.ID); err != nil {
			t.Fatal(err)
		}
		time.Sleep(30 * time.Minute)
		d.expect("resumed in the same outage", ch, lost)
		d.docker(false, 5*time.Minute)
		d.expect("Docker is back", ch, lost, back)
	})
}

// The monitor that the watch picks to ask is one of two that fail by themselves, and the list
// is blocked. That is no outage: a third one is asked too, and it answers.
func TestDockerPickedMonitorIsBroken(t *testing.T) {
	for _, n := range []int{3, 8} {
		for _, list := range []func(f *fakeDocker){func(f *fakeDocker) { f.list = 504 }, func(f *fakeDocker) { f.listTakes = 6 * time.Second }, func(*fakeDocker) {}} {
			dockerTest(t, running(n), func(d *dockerRig) {
				ch, other := d.channel(), d.channel()
				d.fake.set(func() { list(d.fake) })
				for i := 2; i < n; i++ {
					d.monitorEvery(time.Hour, store.CreateMonitorParams{Name: fmt.Sprintf("c%02d", i)}, other)
				}
				time.Sleep(2 * time.Second)
				d.monitorEvery(time.Hour, store.CreateMonitorParams{Name: "c01"}, ch) // the latest answer of those that are idle
				time.Sleep(5 * time.Second)
				d.monitorEvery(20*time.Second, store.CreateMonitorParams{Name: "c00"}, ch)
				time.Sleep(5*time.Minute + time.Second)
				d.fake.set(func() { d.fake.containers["c00"], d.fake.containers["c01"] = "504", "504" })
				time.Sleep(15 * time.Minute)
				if got := d.tally(ch); len(got) != 2 || got["monitor.down c00"] != 1 || got["monitor.down c01"] != 1 {
					t.Errorf("%d monitors: alerts %v, want monitor.down c00 and monitor.down c01", n, got)
				}
				d.expect("the others answer", other)
			})
		}
	}
}

// A monitor that was down before a maintenance window is checked when the window ends, and that
// check is its own: it counts, though the last failure in the window was a moment ago.
func TestDockerWindowEndCheckCounts(t *testing.T) {
	dockerTest(t, map[string]string{"a": "exited", "b": "running"}, func(d *dockerRig) {
		ch := d.channel()
		a := d.monitor(store.CreateMonitorParams{Name: "a"}, ch).ID
		d.monitor(store.CreateMonitorParams{Name: "b"}, ch)
		time.Sleep(2*time.Minute + 30*time.Second)
		d.maintain(3*time.Minute+10*time.Second, a)
		time.Sleep(3*time.Minute + 15*time.Second)
		d.status("after the window", a, "down down")
		const stored = "SELECT count(*) FROM heartbeats_raw WHERE monitor_id = ?"
		const counted = "SELECT coalesce(sum(up + down + maintenance + unknown), 0) FROM heartbeats_1h WHERE monitor_id = ?"
		if n, m := d.count(stored, a), d.count(counted, a); n != m {
			t.Errorf("%d checks stored, %d in the uptime", n, m)
		}
	})
}
