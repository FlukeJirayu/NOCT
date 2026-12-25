package runner

import (
	"context"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/monitor"
	"github.com/FlukeJirayu/NOCT/internal/stats"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

// These tests are about R7 of dockerWatch: the watch asks Docker itself, and what it asks
// changes nothing of a monitor.

// restartDocker is fakeDocker with a RestartCount for each container.
type restartDocker struct {
	fake     *fakeDocker
	mu       sync.Mutex
	restarts map[string]int
}

func (f *restartDocker) RoundTrip(r *http.Request) (*http.Response, error) {
	res, err := f.fake.RoundTrip(r)
	if err != nil || res.StatusCode != 200 || r.URL.Path == "/containers/json" {
		return res, err
	}
	name := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/containers/"), "/json")
	f.mu.Lock()
	n := f.restarts[name]
	f.mu.Unlock()
	b, _ := io.ReadAll(res.Body)
	res.Body = io.NopCloser(strings.NewReader(strings.Replace(string(b), `{"Name"`, fmt.Sprintf(`{"RestartCount":%d,"Name"`, n), 1)))
	return res, nil
}

// A container crashes and Docker restarts it between two checks of its monitor, while the watch
// asks about it every few seconds. The check still finds the restart.
func TestDockerQuestionKeepsRestart(t *testing.T) {
	for _, watched := range []bool{false, true} {
		dockerTest(t, map[string]string{"b": "running", "c": "running"}, func(d *dockerRig) {
			rd := &restartDocker{fake: d.fake, restarts: map[string]int{}}
			d.dc.SetTransport(rd)
			ch, other := d.channel(), d.channel()
			d.fake.set(func() { d.fake.list = 504 })
			c := d.monitorEvery(5*time.Minute, store.CreateMonitorParams{Name: "c"}, other).ID // checked at 0, 5, 10 minutes
			time.Sleep(10 * time.Second)
			d.monitorEvery(time.Minute, store.CreateMonitorParams{Name: "b"}, ch)
			time.Sleep(4*time.Minute + 55*time.Second)
			if watched {
				d.fake.set(func() { d.fake.containers["b"] = "504" }) // so the watch asks about c
			}
			time.Sleep(time.Minute)
			asked := d.fake.inspected("c")
			rd.mu.Lock()
			rd.restarts["c"] = 1
			rd.mu.Unlock()
			time.Sleep(3*time.Minute + 50*time.Second) // 5 s before the check of c
			if n := d.fake.inspected("c") - asked; watched != (n > 0) {
				t.Errorf("watched %v: Docker was asked about c %d times between its checks", watched, n)
			}
			d.expect("before the check", other)
			if n := d.count("SELECT count(*) FROM heartbeats_raw WHERE monitor_id = ?", c); n != 2 {
				t.Errorf("watched %v: %d checks of c are stored after 10 minutes, want those at 0 and 5", watched, n)
			}
			time.Sleep(10 * time.Minute)
			d.expect("the restart shows at the check", other, "monitor.down c", "monitor.up c")
		})
	}
}

// halfDocker gives no answer to every other question about a container. What it says about a
// alternates between exited and running.
type halfDocker struct {
	fake  *fakeDocker
	mu    sync.Mutex
	on    bool
	calls map[string]int
}

func (f *halfDocker) RoundTrip(r *http.Request) (*http.Response, error) {
	name := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/containers/"), "/json")
	f.mu.Lock()
	on := f.on && r.URL.Path != "/containers/json"
	f.calls[name]++
	n := f.calls[name]
	f.mu.Unlock()
	switch {
	case !on:
		return f.fake.RoundTrip(r)
	case n%2 == 1:
		return &http.Response{StatusCode: 504, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
	}
	state := "running"
	if name == "a" && n%4 == 2 {
		state = "exited"
	}
	body := fmt.Sprintf(`{"Name":"/%s","State":{"Status":%q,"ExitCode":1}}`, name, state)
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

// Docker answers every other time for an hour, and a container comes and goes. However often
// the watch asks, its monitor is judged once per interval: no alert follows another sooner, and
// no two checks that count are closer. A monitor whose checks happen to get no answer, while
// the watch gets one about the same container, does not alert: an answer is an answer (R2).
// The README says that such a monitor stays unknown.
func TestDockerAnswersEveryOtherTime(t *testing.T) {
	const every = 5 * time.Minute
	for _, list := range []int{200, 504} {
		dockerTest(t, map[string]string{"a": "running", "b": "running", "c": "running", "d": "running"}, func(d *dockerRig) {
			hd := &halfDocker{fake: d.fake, calls: map[string]int{}}
			d.dc.SetTransport(hd)
			d.fake.set(func() { d.fake.list = list })
			ch, other := d.channel(), d.channel()
			a := d.monitorEvery(every, store.CreateMonitorParams{Name: "a"}, ch).ID
			time.Sleep(7 * time.Second)
			for _, name := range []string{"b", "c", "d"} {
				d.monitorEvery(time.Minute, store.CreateMonitorParams{Name: name}, other)
				time.Sleep(7 * time.Second)
			}
			time.Sleep(6 * time.Minute)
			begin := time.Now()
			hd.mu.Lock()
			hd.on = true
			hd.mu.Unlock()
			time.Sleep(time.Hour)

			names, events := d.alerts(ch)
			var last time.Time
			for i, name := range names {
				if name == lost || name == back {
					continue
				}
				if gap := events[i].Time.Sub(last); !last.IsZero() && gap < dockerBlind {
					t.Errorf("list %d: %s %v after the alert before, alerts %q", list, name, gap, names)
				}
				last = events[i].Time
			}
			rows, err := d.st.R.Query("SELECT time FROM heartbeats_raw WHERE monitor_id = ? AND time >= ? AND status != 'unknown' AND message NOT LIKE 'Docker does not answer%' ORDER BY time", a, begin.UnixMilli())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = rows.Close() }()
			var before int64
			for rows.Next() {
				var at int64
				if err := rows.Scan(&at); err != nil {
					t.Fatal(err)
				}
				if gap := time.Duration(at-before) * time.Millisecond; before != 0 && gap < every-2*time.Second {
					t.Errorf("list %d: Docker's answer about a was used twice in %v, its interval is %v", list, gap, every)
				}
				before = at
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			if got := d.tally(other); len(got) != 0 {
				t.Errorf("list %d: alerts %v, want none: Docker answered about every container all the time", list, got)
			}
			if n := d.count("SELECT count(*) FROM monitors WHERE name != 'a' AND status != 'up'"); n != 0 {
				t.Errorf("list %d: %d monitors whose containers ran all the time are not up", list, n)
			}
		})
	}
}

// A window that is shorter than the interval of a monitor that is down: the check at its end
// counts like any other.
func TestDockerShortWindowEndCheckCounts(t *testing.T) {
	dockerTest(t, map[string]string{"a": "exited", "b": "running"}, func(d *dockerRig) {
		ch := d.channel()
		a := d.monitor(store.CreateMonitorParams{Name: "a"}, ch).ID
		d.monitor(store.CreateMonitorParams{Name: "b"}, ch)
		time.Sleep(2*time.Minute + 10*time.Second)
		d.maintain(20*time.Second, a)
		time.Sleep(25 * time.Second)
		d.status("after the window", a, "down down")
		d.allCounted(a, 4)
	})
}

// allCounted checks that monitor id has want stored checks, and that each is in the uptime.
func (d *dockerRig) allCounted(id int64, want int) {
	d.t.Helper()
	stored := d.count("SELECT count(*) FROM heartbeats_raw WHERE monitor_id = ?", id)
	counted := d.count("SELECT coalesce(sum(up + down + maintenance + unknown), 0) FROM heartbeats_1h WHERE monitor_id = ?", id)
	if stored != want || counted != want {
		d.t.Errorf("%d checks stored, %d in the uptime, want %d of each", stored, counted, want)
	}
}

// A check that begins late, because every worker is busy, and the next one that is on time: both
// count, and no check is made in between.
func TestDockerLateCheckThenOnTime(t *testing.T) {
	containers := running(50)
	containers["x"] = "exited"
	dockerTest(t, containers, func(d *dockerRig) {
		ch := d.channel()
		d.fake.set(func() { d.fake.inspectTakes = 5 * time.Second })
		for i := range 50 {
			d.monitor(store.CreateMonitorParams{Name: fmt.Sprintf("c%02d", i)}, ch)
		}
		time.Sleep(time.Millisecond)
		x := d.monitor(store.CreateMonitorParams{Name: "x", Retries: 5}, ch).ID
		time.Sleep(30 * time.Second)
		d.fake.set(func() { d.fake.inspectTakes = 0 })
		time.Sleep(4*time.Minute + 20*time.Second)
		d.allCounted(x, 5)
		if n := d.retries(x); n != 5 {
			t.Errorf("x has used %d retries after 5 checks", n)
		}
	})
}

// Idle monitors with long timeouts, or more monitors than workers: the outage is still found
// in minutes, told once, and over once. Every monitor is asked first, dockerAsks at a time, and
// each question may take the timeout of its monitor.
func TestDockerOutageWithManyMonitors(t *testing.T) {
	for _, tc := range []struct {
		mode           string
		n              int
		every, timeout time.Duration
	}{
		{"hang", 120, time.Hour, time.Minute},
		{"deaf", 120, time.Hour, time.Minute},
		{"down", 120, time.Hour, time.Minute},
		{"hang", 150, time.Minute, time.Minute},
		{"hang", 300, time.Minute, 30 * time.Second},
	} {
		dockerTest(t, running(tc.n+1), func(d *dockerRig) {
			ch := d.channel()
			for i := 1; i <= tc.n; i++ {
				d.monitorEvery(tc.every, store.CreateMonitorParams{Name: fmt.Sprintf("c%02d", i), TimeoutS: int64(tc.timeout / time.Second)}, ch)
				time.Sleep(100 * time.Millisecond)
			}
			d.monitorEvery(20*time.Second, store.CreateMonitorParams{Name: "c00"}, ch)
			time.Sleep(2*time.Minute + time.Second)
			begin := time.Now()
			d.fake.set(func() {
				d.fake.hang, d.fake.deaf, d.fake.down = tc.mode == "hang", tc.mode == "deaf", tc.mode == "down"
			})
			time.Sleep(20 * time.Minute)
			if got := d.tally(ch); got[lost] != 1 || len(got) != 1 {
				t.Errorf("%+v: alerts %v, want one %q", tc, got, lost)
			}
			if got := d.after(begin, ch, lost); got > time.Duration(2+(tc.n+dockerAsks)/dockerAsks)*(tc.timeout+2*dockerAsk) {
				t.Errorf("%+v: unreachable after %v", tc, got)
			}
			d.fake.set(func() { d.fake.hang, d.fake.deaf, d.fake.down = false, false, false })
			time.Sleep(tc.every + 10*time.Minute)
			if got := d.tally(ch); got[lost] != 1 || got[back] != 1 || len(got) != 2 {
				t.Errorf("%+v: alerts %v, want one of each", tc, got)
			}
			if n := d.count("SELECT count(*) FROM monitors m WHERE status != 'up' OR (SELECT status FROM heartbeats_raw WHERE monitor_id = m.id ORDER BY time DESC LIMIT 1) != 'up'"); n != 0 {
				t.Errorf("%+v: %d monitors are not up at the end", tc, n)
			}
		})
	}
}

// One outage through restarts of Noct, a pause, a resume, a delete and a new monitor: one alert,
// and one when Docker is back.
func TestDockerOutageAcrossRestarts(t *testing.T) {
	ctx := context.Background()
	dockerTest(t, running(1), func(d *dockerRig) {
		ch := d.channel()
		m := d.monitor(store.CreateMonitorParams{Name: "c00"}, ch)
		time.Sleep(30 * time.Second)
		d.docker(true, 5*time.Minute)
		d.expect("away", ch, lost)
		if err := d.r.Pause(ctx, m.ID); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		d.stop()
		d.start()
		d.docker(false, 15*time.Second)
		d.docker(true, 80*time.Second)
		d.docker(false, 15*time.Second)
		d.docker(true, 30*time.Minute)
		d.expect("Docker never answered for 90 s without a break", ch, lost)
		if err := d.r.Resume(ctx, m.ID); err != nil {
			t.Fatal(err)
		}
		time.Sleep(15 * time.Minute)
		d.stop()
		d.start()
		time.Sleep(30 * time.Minute)
		d.expect("resumed and restarted in the same outage", ch, lost)
		d.r.Remove(m.ID)
		if _, err := d.st.DeleteMonitor(ctx, m.ID); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		d.stop()
		d.start()
		time.Sleep(5 * time.Minute)
		d.fake.set(func() { d.fake.containers["c01"] = "running" })
		d.monitor(store.CreateMonitorParams{Name: "c01"}, ch)
		time.Sleep(30 * time.Minute)
		d.expect("deleted, restarted and created in the same outage", ch, lost)
		d.docker(false, 5*time.Minute)
		d.expect("Docker is back", ch, lost, back)
	})
}

// What the engine knows of the last check follows a silence of Docker. A window that starts in
// the silence shows maintenance, in a new process too, and the monitor is unknown when the window
// ends in it, never down. A window that starts after Docker is back and the check has passed
// shows the monitor as up.
func TestDockerSilenceAndWindows(t *testing.T) {
	for _, restart := range []bool{false, true} {
		dockerTest(t, running(2), func(d *dockerRig) {
			ch := d.channel()
			a := d.monitor(store.CreateMonitorParams{Name: "c00"}, ch).ID
			b := d.monitor(store.CreateMonitorParams{Name: "c01"}, ch).ID
			time.Sleep(30 * time.Second)
			d.docker(true, 3*time.Minute)
			d.status("in the silence", a, "up unknown")
			if restart {
				d.stop()
				d.start()
			}
			d.maintain(2*time.Minute, a)
			d.status("a window starts in the silence", a, "maintenance unknown")
			d.status("no window", b, "up unknown")
			time.Sleep(2*time.Minute + 30*time.Second)
			d.status("the window ended in the silence", a, "pending unknown")
			d.docker(false, 3*time.Minute)
			d.status("Docker is back", a, "up up")
			d.maintain(2*time.Minute, a)
			d.status("a window starts when all is well", a, "up up")
			time.Sleep(3 * time.Minute)
			d.status("at the end", a, "up up")
			d.expect("all of it", ch, lost, back)
			if n := d.count("SELECT count(*) FROM heartbeats_1h WHERE down > 0"); n != 0 {
				t.Errorf("restart %v: %d hours with a failed check, want 0", restart, n)
			}
			if n := d.count("SELECT count(*) FROM status_changes WHERE status = 'down'"); n != 0 {
				t.Errorf("restart %v: a monitor went down %d times, but no container did", restart, n)
			}
		})
	}
}

// When Docker answers again, a monitor whose check had no answer is checked at once, one time,
// and then every interval from there on.
func TestDockerBackIsCheckedOnce(t *testing.T) {
	dockerTest(t, running(2), func(d *dockerRig) {
		ch := d.channel()
		a := d.monitorEvery(5*time.Minute, store.CreateMonitorParams{Name: "c00"}, ch).ID // checked at 0 and 5 minutes
		time.Sleep(10 * time.Second)
		d.monitorEvery(5*time.Minute, store.CreateMonitorParams{Name: "c01"}, ch)
		time.Sleep(4*time.Minute + 45*time.Second)
		checks := func() int { return d.count("SELECT count(*) FROM heartbeats_raw WHERE monitor_id = ?", a) }
		d.docker(true, 45*time.Second)
		d.status("Docker is away", a, "up unknown")
		asked := d.fake.inspected("c00")
		d.docker(false, 25*time.Second)
		d.status("Docker is back", a, "up up")
		if n := checks(); n != 3 {
			t.Errorf("%d checks of c00 are stored, want 3: two when they were due, and one when Docker was back", n)
		}
		if n := d.fake.inspected("c00") - asked; n < 2 {
			t.Errorf("Docker was asked about c00 %d times after it came back, want a question and a check", n)
		}
		time.Sleep(4*time.Minute + 20*time.Second) // 10:30, and the check after Docker was back began before 5:55
		if n := checks(); n != 3 {
			t.Errorf("%d checks of c00 are stored half a minute before the next one is due, want 3", n)
		}
		time.Sleep(30 * time.Second)
		if n := checks(); n != 4 {
			t.Errorf("%d checks of c00 are stored, want 4", n)
		}
		d.expect("one outage", ch, lost, back)
	})
}

// R5: Docker gets slow, 45 s for every request. Monitors with a timeout of 10 s get no answer,
// one with 60 s gets all of them. That is no outage, also not while its answer is on the way:
// the channel of the monitor that can be checked hears nothing, and the others alert alone.
func TestDockerSlowForAllButOne(t *testing.T) {
	dockerTest(t, running(5), func(d *dockerRig) {
		ch, other := d.channel(), d.channel()
		d.monitorEvery(5*time.Minute, store.CreateMonitorParams{Name: "c02", TimeoutS: 60}, other)
		time.Sleep(5 * time.Second)
		d.monitorEvery(time.Hour, store.CreateMonitorParams{Name: "c03"}, ch)
		d.monitorEvery(time.Hour, store.CreateMonitorParams{Name: "c04"}, ch)
		time.Sleep(5 * time.Second)
		d.monitorEvery(20*time.Second, store.CreateMonitorParams{Name: "c00"}, ch)
		d.monitorEvery(20*time.Second, store.CreateMonitorParams{Name: "c01"}, ch)
		time.Sleep(6 * time.Minute)
		d.fake.set(func() { d.fake.inspectTakes, d.fake.listTakes = 45*time.Second, 45*time.Second })
		time.Sleep(20 * time.Minute)
		if got := d.tally(other); len(got) != 0 {
			t.Errorf("the channel of the monitor that Docker answers got %v", got)
		}
		if got := d.tally(ch); got[lost] != 0 || got[back] != 0 || got["monitor.down c00"] != 1 || got["monitor.down c01"] != 1 {
			t.Errorf("alerts %v, want no outage, and c00 and c01 down alone", got)
		}
	})
}

// The outage is over after dockerSteady of answers without a break. A request that hangs is a
// break from when it began, not from when it is given up.
func TestDockerBackNeedsEveryAnswer(t *testing.T) {
	for _, first := range []time.Duration{15 * time.Second, 35 * time.Second} {
		for _, gap := range []time.Duration{50 * time.Second, 60 * time.Second, 80 * time.Second} {
			dockerTest(t, running(2), func(d *dockerRig) {
				ch := d.channel()
				d.monitorEvery(5*time.Minute, store.CreateMonitorParams{Name: "c00", TimeoutS: 60}, ch)
				d.monitorEvery(5*time.Minute, store.CreateMonitorParams{Name: "c01", TimeoutS: 60}, ch)
				time.Sleep(90 * time.Second)
				hang := func(on bool, long time.Duration) {
					d.fake.set(func() { d.fake.hang = on })
					time.Sleep(long)
				}
				hang(true, 15*time.Minute)
				d.expect("outage", ch, lost)
				hang(false, first)
				hang(true, gap)
				hang(false, 12*time.Second)
				hang(true, 40*time.Minute)
				d.expect(fmt.Sprintf("answers for %v, hangs for %v, answers for 12 s, hangs for good", first, gap), ch, lost)
				hang(false, 10*time.Minute)
				d.expect("back", ch, lost, back)
			})
		}
	}
}

// The same when the only monitor left has its own alert, so that its checks do not count: then
// a container list that goes unanswered is the break.
func TestDockerBackWithOnlyAlertedMonitors(t *testing.T) {
	dockerTest(t, map[string]string{"a": "running", "b": "running"}, func(d *dockerRig) {
		ch := d.channel()
		d.monitor(store.CreateMonitorParams{Name: "a"}, ch)
		b := d.monitor(store.CreateMonitorParams{Name: "b"}, ch)
		time.Sleep(90 * time.Second)
		d.fake.set(func() { d.fake.containers["a"] = "504" })
		time.Sleep(10 * time.Minute)
		d.expect("a alone", ch, "monitor.down a")
		d.docker(true, 5*time.Minute)
		d.expect("outage", ch, "monitor.down a", lost)
		if err := d.r.Pause(context.Background(), b.ID); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		d.docker(false, 11*time.Second)
		d.docker(true, 100*time.Second)
		d.docker(false, 11*time.Second)
		d.docker(true, 30*time.Minute)
		d.expect("Docker answered twice for 11 s, and is away", ch, "monitor.down a", lost)
		d.docker(false, 5*time.Minute)
		d.expect("back", ch, "monitor.down a", lost, back)
	})
}

// The news that Docker is back follows from a check that got an answer, and comes after the
// result of that check, so that whoever reads along sees the monitor up before the outage ends.
func TestDockerNewsComesAfterItsCheck(t *testing.T) {
	dockerTest(t, running(1), func(d *dockerRig) {
		var mu sync.Mutex
		var story []stats.Beat
		d.stop()
		d.seen = func(beats []stats.Beat) {
			mu.Lock()
			defer mu.Unlock()
			story = append(story, beats...)
		}
		d.start()
		ch := d.channel()
		d.monitorEvery(20*time.Second, store.CreateMonitorParams{Name: "c00", TimeoutS: 19}, ch)
		time.Sleep(time.Minute)
		// Only a check can say that Docker is back: the list is not answered, and a check is
		// under way nearly all the time, so that the watch does not ask about the monitor itself.
		d.fake.set(func() { d.fake.list, d.fake.inspectTakes = 502, 18900*time.Millisecond })
		d.docker(true, 5*time.Minute)
		d.expect("outage", ch, lost)
		d.docker(false, 5*time.Minute)
		d.expect("back", ch, lost, back)
		mu.Lock()
		defer mu.Unlock()
		for i, b := range story {
			if b.DockerUpSince.IsZero() {
				continue
			}
			if i == 0 || story[i-1].MonitorID == 0 || story[i-1].Probe || story[i-1].Status != monitor.Up || b.Time.Sub(story[i-1].Time) > 19*time.Second { // a beat has the time when its check began
				t.Errorf("before the news that Docker is back at %v comes %+v, want the check that it follows from", b.Time, story[max(i, 1)-1])
			}
			return
		}
		t.Error("no news that Docker is back")
	})
}

// Docker gets slow for two monitors with a short timeout, and counts as unreachable. A monitor
// that is made or resumed then, and that Docker answers every time, hears nothing of it: an
// outage is told for the sake of monitors that got no answer (R5).
func TestDockerNewMonitorInOutageHearsNothing(t *testing.T) {
	for _, resumed := range []bool{false, true} {
		dockerTest(t, running(3), func(d *dockerRig) {
			ch, fresh := d.channel(), d.channel()
			d.monitor(store.CreateMonitorParams{Name: "c00", TimeoutS: 5}, ch)
			time.Sleep(7 * time.Second)
			d.monitor(store.CreateMonitorParams{Name: "c01", TimeoutS: 5}, ch)
			time.Sleep(7 * time.Second)
			var id int64
			if resumed {
				id = d.monitor(store.CreateMonitorParams{Name: "c02", TimeoutS: 10}, fresh).ID
				time.Sleep(2 * time.Minute)
				if err := d.r.Pause(context.Background(), id); err != nil {
					t.Fatal(err)
				}
			}
			time.Sleep(2 * time.Minute)
			d.fake.set(func() { d.fake.inspectTakes, d.fake.listTakes = 8*time.Second, 8*time.Second })
			time.Sleep(5*time.Minute + 3*time.Second)
			d.expect("slow for both", ch, lost)
			if resumed {
				if err := d.r.Resume(context.Background(), id); err != nil {
					t.Fatal(err)
				}
			} else {
				id = d.monitor(store.CreateMonitorParams{Name: "c02", TimeoutS: 10}, fresh).ID
			}
			time.Sleep(20 * time.Minute)
			if n := d.count("SELECT count(*) FROM heartbeats_raw WHERE monitor_id = ? AND status != 'up' AND time > ?", id, time.Now().Add(-20*time.Minute).UnixMilli()); n != 0 {
				t.Fatalf("resumed %v: %d checks of c02 were not up", resumed, n)
			}
			d.expect(fmt.Sprintf("resumed %v: Docker answered every check of c02", resumed), fresh)
			// The others alert alone now: Docker answers about another container.
			if got := d.tally(ch); got["monitor.down c00"] != 1 || got["monitor.down c01"] != 1 {
				t.Errorf("resumed %v: alerts %v, want c00 and c01 down alone", resumed, got)
			}
		})
	}
}

// Monitor a gets no answer. Monitor b has two containers, and Docker answers about one of them
// every time. That is no outage: b alerts alone, and so does a, because Docker answers (R2, R5).
func TestDockerPartAnswerIsNoOutage(t *testing.T) {
	for _, list := range []int{0, 502} {
		dockerTest(t, map[string]string{"a": "running", "b1": "running", "b2": "running"}, func(d *dockerRig) {
			cha, chb := d.channel(), d.channel()
			d.monitor(store.CreateMonitorParams{Name: "a"}, cha)
			time.Sleep(7 * time.Second)
			d.monitor(store.CreateMonitorParams{Name: "b", Type: "docker", Config: `{"containers":["b1","b2"]}`}, chb)
			time.Sleep(3 * time.Minute)
			d.fake.set(func() { d.fake.list = list; d.fake.containers["a"] = "504"; d.fake.containers["b2"] = "504" })
			time.Sleep(20 * time.Minute)
			d.expect(fmt.Sprintf("list %d: a", list), cha, "monitor.down a")
			d.expect(fmt.Sprintf("list %d: b", list), chb, "monitor.down b")
			// The same when b has its alert already: what Docker says about b1 still counts.
			d.fake.set(func() { d.fake.containers["a"] = "running" })
			time.Sleep(10 * time.Minute)
			d.fake.set(func() { d.fake.containers["a"] = "504" })
			time.Sleep(20 * time.Minute)
			d.expect(fmt.Sprintf("list %d: a, again", list), cha, "monitor.down a", "monitor.up a", "monitor.down a")
			d.expect(fmt.Sprintf("list %d: b, still", list), chb, "monitor.down b")
		})
	}
}

// lossyDocker answers a share of all requests, at random, and gives a 502 to the others.
type lossyDocker struct {
	fake  *fakeDocker
	mu    sync.Mutex
	r     *rand.Rand
	share float64
}

func (f *lossyDocker) RoundTrip(r *http.Request) (*http.Response, error) {
	f.mu.Lock()
	lost := f.r.Float64() >= f.share
	f.mu.Unlock()
	if lost {
		return &http.Response{StatusCode: 502, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
	}
	return f.fake.RoundTrip(r)
}

// Docker answers only most of the requests for two hours, and every container runs. Nobody is
// told anything: the watch asks about a monitor without an answer every dockerAsk, and one
// answer ends its silence (R2).
func TestDockerThatAnswersMostly(t *testing.T) {
	dockerTest(t, running(10), func(d *dockerRig) {
		ld := &lossyDocker{fake: d.fake, r: rand.New(rand.NewPCG(1, 2)), share: 1}
		d.dc.SetTransport(ld)
		ch := d.channel()
		d.spread(10, 1, ch)
		time.Sleep(3 * time.Minute)
		ld.mu.Lock()
		ld.share = 0.8
		ld.mu.Unlock()
		time.Sleep(2 * time.Hour)
		ld.mu.Lock()
		ld.share = 1
		ld.mu.Unlock()
		time.Sleep(15 * time.Minute)
		if got := d.tally(ch); len(got) != 0 {
			t.Errorf("alerts %v, want none", got)
		}
		if up := d.count("SELECT count(*) FROM monitors WHERE status = 'up'"); up != 10 {
			t.Errorf("%d monitors up at the end, want 10", up)
		}
	})
}

// Each time Docker is back, a monitor whose check had no answer is checked at once, also the
// second time: with an interval of ten minutes it does not stay unknown for ten minutes.
func TestDockerBackTwiceChecksTwice(t *testing.T) {
	dockerTest(t, running(2), func(d *dockerRig) {
		ch := d.channel()
		a := d.monitorEvery(10*time.Minute, store.CreateMonitorParams{Name: "c00"}, ch).ID
		d.monitorEvery(20*time.Second, store.CreateMonitorParams{Name: "c01"}, ch)
		time.Sleep(time.Minute)
		for round := 1; round <= 2; round++ {
			d.docker(true, 12*time.Minute)
			if got := d.count("SELECT count(*) FROM heartbeats_raw WHERE monitor_id = ? AND status = 'unknown' AND time > ?", a, time.Now().Add(-12*time.Minute).UnixMilli()); got == 0 {
				t.Fatalf("round %d: the test is wrong: c00 was not checked while Docker was away", round)
			}
			d.docker(false, time.Minute)
			d.status(fmt.Sprintf("round %d, a minute after Docker is back", round), a, "up up")
			time.Sleep(50 * time.Minute)
		}
	})
}
