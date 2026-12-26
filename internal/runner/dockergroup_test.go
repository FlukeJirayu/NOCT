package runner

import (
	"context"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/check"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

// Cases with monitors of several containers, with monitors that have their own alert, and with
// questions that cross checks.

// x gets no answer by itself (504), for less than 2 minutes so far. Docker then is away for
// 11 seconds for everyone. The README: unreachable not before 20 seconds; a shorter interruption
// sends nothing.
func TestDockerShortBreakWhileOneWaits(t *testing.T) {
	hits := 0
	for off := 0; off < 20; off++ {
		dockerTest(t, map[string]string{"x": "running", "y": "running", "z": "running"}, func(d *dockerRig) {
			ch := d.channel()
			d.monitor(store.CreateMonitorParams{Name: "y"}, ch)
			time.Sleep(20 * time.Second)
			d.monitor(store.CreateMonitorParams{Name: "z"}, ch)
			time.Sleep(20 * time.Second)
			d.monitor(store.CreateMonitorParams{Name: "x"}, ch)
			time.Sleep(3*time.Minute - time.Second)
			d.fake.set(func() { d.fake.containers["x"] = "504" })
			time.Sleep(31*time.Second + time.Duration(off)*time.Second/2)
			began := time.Now()
			d.docker(true, 11*time.Second)
			d.docker(false, 20*time.Minute)
			if n := d.tally(ch); n[lost] > 0 {
				hits++
				t.Errorf("offset %v: Docker was away for 11 s, alerts %v, unreachable %v after it went away", time.Duration(off)*time.Second/2, n, d.after(began, ch, lost))
			}
		})
	}
	t.Logf("%d of 20 offsets alert", hits)
}

// timedDocker answers about container x by the moment the request begins.
type timedDocker struct {
	fake  *fakeDocker
	start time.Time
	mu    sync.Mutex
	log   []string
	// rule returns how long the request takes and whether it then gets 200 (else 504); hang
	// means it never answers.
	rule func(since time.Duration) (takes time.Duration, ok, hang bool)
}

func (f *timedDocker) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Path != "/containers/x/json" {
		return f.fake.RoundTrip(r)
	}
	since := time.Since(f.start)
	takes, ok, hang := f.rule(since)
	if hang {
		takes = time.Hour
	}
	select {
	case <-time.After(takes):
	case <-r.Context().Done():
		f.mu.Lock()
		f.log = append(f.log, since.String()+" -> gave up at "+time.Since(f.start).String())
		f.mu.Unlock()
		return nil, r.Context().Err()
	}
	f.fake.set(func() { f.fake.containers["x"] = map[bool]string{true: "running", false: "504"}[ok] })
	f.mu.Lock()
	f.log = append(f.log, since.String()+" -> "+map[bool]string{true: "200", false: "504"}[ok]+" at "+time.Since(f.start).String())
	f.mu.Unlock()
	return f.fake.RoundTrip(r)
}

// Docker answers a question of the watch about x, which began before a check of x and ended
// during it. The check gets no answer and makes x alert alone, 8 s after Docker's answer about x.
func TestDockerAnswerToQuestionDuringCheck(t *testing.T) {
	dockerTest(t, map[string]string{"x": "504", "y": "running"}, func(d *dockerRig) {
		ch := d.channel()
		d.monitorEvery(20*time.Second, store.CreateMonitorParams{Name: "y"}, ch)
		time.Sleep(7 * time.Second)
		td := &timedDocker{fake: d.fake, start: time.Now()}
		td.rule = func(since time.Duration) (time.Duration, bool, bool) {
			switch {
			case since >= 113*time.Second && since < 114*time.Second:
				return 9 * time.Second, true, false // the question at 113 s is answered at 122 s
			case since >= 114*time.Second && since < 125*time.Second:
				return 0, false, true // the check at 120 s hangs until its timeout at 130 s
			}
			return 3 * time.Second, false, false
		}
		d.dc.SetTransport(td)
		d.monitorEvery(20*time.Second, store.CreateMonitorParams{Name: "x"}, ch)
		time.Sleep(125 * time.Second)
		d.expect("before", ch)
		time.Sleep(8 * time.Second) // 133 s
		td.mu.Lock()
		for _, l := range td.log {
			t.Log(l)
		}
		td.mu.Unlock()
		if got, ev := d.alerts(ch); len(got) > 0 {
			t.Errorf("x alerts %q at %v, but Docker answered a question about x at 122 s", got, ev[0].Time.Sub(td.start))
		}
	})
}

// groupDocker: every container has a mode that changes at random: 0 answers, 1 gives 504, 2 hangs.
type groupDocker struct {
	fake *fakeDocker
	mu   sync.Mutex
	mode map[string]int
	all  int // for everything, list too, if not 0
}

func (f *groupDocker) RoundTrip(r *http.Request) (*http.Response, error) {
	name := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/containers/"), "/json")
	f.mu.Lock()
	m := f.mode[name]
	if f.all != 0 {
		m = f.all
	}
	f.mu.Unlock()
	switch m {
	case 1:
		return &http.Response{StatusCode: 504, Body: http.NoBody, Request: r}, nil
	case 2:
		<-r.Context().Done()
		return nil, r.Context().Err()
	}
	return f.fake.RoundTrip(r)
}

// Random trouble with group monitors, then Docker answers everything for an hour. Then: no
// outage is open, every unreachable had its reachable, and nothing is down.
func TestDockerGroupPlays(t *testing.T) {
	first, _ := strconv.ParseUint(os.Getenv("NOCT_DOCKER_GROUP_SEED"), 10, 64)
	n, err := strconv.Atoi(os.Getenv("NOCT_DOCKER_GROUP_PLAYS"))
	if err != nil {
		n = 40
	}
	for seed := first; seed < first+uint64(n); seed++ {
		rnd := rand.New(rand.NewPCG(seed, 7))
		containers := map[string]string{}
		for i := range 8 {
			containers[fmt.Sprintf("k%d", i)] = "running"
		}
		dockerTest(t, containers, func(d *dockerRig) {
			gd := &groupDocker{fake: d.fake, mode: map[string]int{}}
			d.dc.SetTransport(gd)
			chans := []int64{d.channel(), d.channel()}
			nm := 1 + rnd.IntN(4)
			var desc []string
			for i := range nm {
				size := 1 + rnd.IntN(3)
				var names []string
				for range size {
					names = append(names, fmt.Sprintf("%q", fmt.Sprintf("k%d", rnd.IntN(8))))
				}
				every := []time.Duration{20 * time.Second, 30 * time.Second, time.Minute, 5 * time.Minute}[rnd.IntN(4)]
				cfg := fmt.Sprintf(`{"containers":[%s]}`, strings.Join(names, ","))
				desc = append(desc, fmt.Sprintf("m%d %v %s", i, every, cfg))
				d.monitorEvery(every, store.CreateMonitorParams{Name: fmt.Sprintf("m%d", i), Type: "docker", Config: cfg, Retries: int64(rnd.IntN(2))}, chans[rnd.IntN(2)])
				time.Sleep(time.Duration(rnd.IntN(7000)) * time.Millisecond)
			}
			for range 10 + rnd.IntN(30) {
				gd.mu.Lock()
				switch rnd.IntN(4) {
				case 0:
					gd.all = rnd.IntN(3)
				case 1:
					gd.all = 0
				default:
					gd.mode[fmt.Sprintf("k%d", rnd.IntN(8))] = rnd.IntN(3)
				}
				gd.mu.Unlock()
				time.Sleep(time.Duration(1+rnd.IntN(200)) * time.Second)
			}
			gd.mu.Lock()
			gd.all, gd.mode = 0, map[string]int{}
			gd.mu.Unlock()
			time.Sleep(time.Hour)
			bad := ""
			for _, c := range chans {
				names, _ := d.alerts(c)
				open := false
				for _, a := range names {
					switch a {
					case lost:
						if open {
							bad += fmt.Sprintf("channel %d: unreachable twice; ", c)
						}
						open = true
					case back:
						if !open {
							bad += fmt.Sprintf("channel %d: reachable without unreachable; ", c)
						}
						open = false
					}
				}
				if open {
					bad += fmt.Sprintf("channel %d: unreachable is the last word %q; ", c, names)
				}
			}
			if n := d.count("SELECT count(*) FROM docker_outage WHERE open = 1"); n != 0 {
				bad += fmt.Sprintf("%d outage rows open; ", n)
			}
			if n := d.count("SELECT count(*) FROM monitors WHERE status != 'up'"); n != 0 {
				bad += fmt.Sprintf("%d monitors not up; ", n)
			}
			d.r.dockerMu.Lock()
			w := d.r.docker
			asking := d.r.dockerAsking
			d.r.dockerMu.Unlock()
			if w.open || w.down || w.deaf || asking || !w.silent.IsZero() {
				bad += fmt.Sprintf("watch open=%v down=%v deaf=%v asking=%v silent=%v; ", w.open, w.down, w.deaf, asking, w.silent)
			}
			for id, l := range w.looks {
				if !l.missing.IsZero() || l.alerted || l.busy || l.ask != 0 || !l.unchecked.IsZero() {
					bad += fmt.Sprintf("look %d: %+v; ", id, *l)
				}
			}
			if bad != "" {
				t.Errorf("NOCT_DOCKER_GROUP_SEED=%d: %s\n%v", seed, bad, desc)
			}
		})
	}
}

// Docker answers about container a, and not about b (504, or it hangs). README: "An answer about
// one of several containers of a monitor is an answer too: such a monitor alerts alone, and it is
// no outage of Docker." That holds for the group [a, b], but not for [b, a].
func TestDockerGroupOrder(t *testing.T) {
	for _, hang := range []bool{false, true} {
		for _, order := range []string{`["a","b"]`, `["b","a"]`} {
			dockerTest(t, map[string]string{"a": "running", "b": "504"}, func(d *dockerRig) {
				ch := d.channel()
				if hang {
					d.dc.SetTransport(&timedDocker{fake: &fakeDocker{containers: map[string]string{"a": "running", "x": "running"}}, start: time.Now(),
						rule: func(time.Duration) (time.Duration, bool, bool) { return 0, false, true }})
					order = map[string]string{`["a","b"]`: `["a","x"]`, `["b","a"]`: `["x","a"]`}[order]
				}
				d.monitor(store.CreateMonitorParams{Name: "g", Type: "docker", Config: fmt.Sprintf(`{"containers":%s}`, order)}, ch)
				time.Sleep(10 * time.Minute)
				got, ev := d.alerts(ch)
				msg := ""
				if len(ev) > 0 {
					msg = ev[0].Message
				}
				t.Logf("hang=%v group %s: alerts %q %q", hang, order, got, msg)
				if len(got) != 1 || got[0] != "monitor.down g" {
					t.Errorf("hang=%v group %s: alerts %q, want monitor.down g alone: Docker answers about a", hang, order, got)
				}
			})
		}
	}
}

// Two groups, each with one container that Docker does not answer about, listed first.
func TestDockerTwoGroupsSilentFirst(t *testing.T) {
	dockerTest(t, map[string]string{"a": "running", "b": "504", "c": "running", "e": "504"}, func(d *dockerRig) {
		ch := d.channel()
		d.monitor(store.CreateMonitorParams{Name: "g1", Type: "docker", Config: `{"containers":["b","a"]}`}, ch)
		time.Sleep(7 * time.Second)
		d.monitor(store.CreateMonitorParams{Name: "g2", Type: "docker", Config: `{"containers":["e","c"]}`}, ch)
		time.Sleep(10 * time.Minute)
		if n := d.tally(ch); n[lost] > 0 {
			t.Errorf("alerts %v: docker.unreachable, but Docker answers about a and c", n)
		}
	})
}

// A group monitor g of containers a and b has its own alert, because Docker answers about a and
// not about b. Then Docker is unreachable for all, and comes back as before (b still 504).
// Everyone was told that Docker is unreachable; everyone must hear that it is back.
func TestDockerBackAtPartAnswer(t *testing.T) {
	lostBack := 0
	for off := 0; off < 30; off++ {
		dockerTest(t, map[string]string{"a": "running", "b": "504", "h": "running"}, func(d *dockerRig) {
			chg, chh := d.channel(), d.channel()
			d.monitorEvery(time.Minute, store.CreateMonitorParams{Name: "h"}, chh)
			time.Sleep(3 * time.Second)
			d.monitorEvery(30*time.Second, store.CreateMonitorParams{Name: "g", Type: "docker", Config: `{"containers":["a","b"]}`}, chg)
			time.Sleep(5 * time.Minute)
			d.expect("g alone", chg, "monitor.down g")
			d.expect("h fine", chh)
			d.docker(true, 5*time.Minute+time.Duration(off)*time.Second)
			d.expect("outage g", chg, "monitor.down g", lost)
			d.expect("outage h", chh, lost)
			d.docker(false, 30*time.Minute)
			gotG, _ := d.alerts(chg)
			gotH, _ := d.alerts(chh)
			open := d.count("SELECT count(*) FROM docker_outage WHERE open = 1")
			if len(gotH) != 2 || gotH[1] != back || open != 0 {
				lostBack++
				t.Errorf("offset %ds: 30 min after Docker is back: channel of h got %q, channel of g got %q, %d rows of docker_outage still open", off, gotH, gotG, open)
			}
		})
	}
	t.Logf("docker.reachable missing in %d of 30 offsets", lostBack)
}

// exitedDocker says that x is exited to the first request about x and to every request about x
// that begins at the moment at which one without an answer ended. Every other request about x
// gets a 504 after 3 s.
type exitedDocker struct {
	fake    *fakeDocker
	start   time.Time
	mu      sync.Mutex
	first   bool
	lastEnd time.Time
	log     []string
}

func (f *exitedDocker) RoundTrip(r *http.Request) (*http.Response, error) {
	if !strings.Contains(r.URL.Path, "/x/") {
		return f.fake.RoundTrip(r)
	}
	f.mu.Lock()
	now := time.Now()
	answer := !f.first || now.Equal(f.lastEnd)
	f.first = true
	if answer {
		f.log = append(f.log, now.Sub(f.start).String()+" exited")
	}
	f.mu.Unlock()
	if answer {
		f.fake.set(func() { f.fake.containers["x"] = "exited" })
		return f.fake.RoundTrip(r)
	}
	select {
	case <-time.After(3 * time.Second):
	case <-r.Context().Done():
		return nil, r.Context().Err()
	}
	f.mu.Lock()
	f.lastEnd = time.Now()
	f.log = append(f.log, now.Sub(f.start).String()+" 504")
	f.mu.Unlock()
	f.fake.set(func() { f.fake.containers["x"] = "504" })
	return f.fake.RoundTrip(r)
}

// x is exited, checked every 10 minutes with 3 retries: down after 30 minutes. Every check of x
// gets its answer. Only questions of the watch about x get none.
func TestDockerQuestionsUseNoRetry(t *testing.T) {
	dockerTest(t, map[string]string{"x": "exited", "y": "running", "z": "running"}, func(d *dockerRig) {
		ch := d.channel()
		d.monitorEvery(20*time.Second, store.CreateMonitorParams{Name: "z"}, ch)
		d.monitorEvery(20*time.Second, store.CreateMonitorParams{Name: "y"}, ch)
		time.Sleep(5 * time.Second)
		ed := &exitedDocker{fake: d.fake, start: time.Now()}
		d.dc.SetTransport(ed)
		x := d.monitorEvery(10*time.Minute, store.CreateMonitorParams{Name: "x", Retries: 3}, ch)
		for time.Since(ed.start) < 9*time.Minute+30*time.Second {
			// y and z get no answer for 25 s now and then, so the watch asks about the other monitor: x.
			time.Sleep(time.Second)
			d.fake.set(func() { d.fake.containers["y"], d.fake.containers["z"], d.fake.list = "504", "504", 504 })
			time.Sleep(25 * time.Second)
			d.fake.set(func() { d.fake.containers["y"], d.fake.containers["z"], d.fake.list = "running", "running", 200 })
			time.Sleep(154 * time.Second)
		}
		rows, err := d.st.R.Query("SELECT time, status, retries FROM heartbeats_raw WHERE monitor_id = ? ORDER BY time", x.ID)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = rows.Close() }()
		fails := 0
		for rows.Next() {
			var at, retries int64
			var status string
			_ = rows.Scan(&at, &status, &retries)
			t.Logf("x: check at %v: %s, retries %d", time.UnixMilli(at).Sub(ed.start).Round(time.Second), status, retries)
			if status == "pending" && time.UnixMilli(at).Sub(ed.start) < 9*time.Minute+50*time.Second {
				fails++
			}
		}
		t.Logf("requests about x: %v", ed.log)
		t.Logf("alerts %v", d.tally(ch))
		// One failed check, and then the alert that the monitor got no answer for 2 minutes (R3).
		if got := d.tally(ch); fails > 1 || len(ed.log) == 0 || got["monitor.down x"] != 1 || len(got) != 1 {
			t.Errorf("x: %d failed checks counted in the first 10 minutes, alerts %v; its interval of 10 minutes allows one, and one alert for want of answers", fails, got)
		}
	})
}

// A has its own alert (Docker answers b and c, not a) and a long interval. Then Docker goes away
// for everyone. b and c get no answer to any check or question, and Docker answers nobody.
func TestDockerOutageWithAlertedMonitor(t *testing.T) {
	for _, every := range []time.Duration{time.Hour, 10 * time.Minute} {
		dockerTest(t, map[string]string{"a": "504", "b": "running", "c": "running"}, func(d *dockerRig) {
			ch, cha := d.channel(), d.channel()
			d.monitorEvery(time.Minute, store.CreateMonitorParams{Name: "c"}, ch)
			time.Sleep(5 * time.Second)
			d.monitorEvery(20*time.Second, store.CreateMonitorParams{Name: "b"}, ch)
			time.Sleep(5 * time.Second)
			d.monitorEvery(every, store.CreateMonitorParams{Name: "a"}, cha)
			time.Sleep(5 * time.Minute)
			d.expect("a alone", cha, "monitor.down a")
			d.expect("b c fine", ch)
			begin := time.Now()
			d.docker(true, 0)
			for i := 1; i <= 70; i++ {
				time.Sleep(time.Minute)
				if got, _ := d.alerts(ch); len(got) > 0 {
					t.Logf("every=%v: channel of b,c got %q after %v", every, got, time.Since(begin))
					if time.Since(begin) > 6*time.Minute {
						t.Errorf("every=%v: b and c had no answer and no alert for %v", every, time.Since(begin))
					}
					return
				}
			}
			t.Errorf("every=%v: no alert for b,c in 70 min", every)
		})
	}
}

// In a maintenance window a question stores nothing, also when it is the time without an
// answer after which the monitor would alert alone.
func TestDockerQuestionInAWindowStoresNothing(t *testing.T) {
	dockerTest(t, running(2), func(d *dockerRig) {
		ch := d.channel()
		d.monitorEvery(20*time.Second, store.CreateMonitorParams{Name: "c00"}, ch)
		b := d.monitorEvery(10*time.Minute, store.CreateMonitorParams{Name: "c01"}, ch).ID
		time.Sleep(time.Minute)
		d.maintain(time.Hour, b)
		time.Sleep(10 * time.Minute) // its check in the window is over
		before := d.count("SELECT count(*) FROM heartbeats_raw WHERE monitor_id = ?", b)
		d.fake.set(func() { d.fake.containers["c01"] = "504" })
		time.Sleep(11 * time.Minute) // one check without an answer, and then questions
		d.fake.set(func() { d.fake.containers["c01"] = "running" })
		time.Sleep(8 * time.Minute)
		if n := d.count("SELECT count(*) FROM heartbeats_raw WHERE monitor_id = ?", b) - before; n > 3 {
			t.Errorf("%d results of c01 stored in 19 minutes, with a check every 10 and one more when Docker answers again", n)
		}
		d.expect("in the window", ch)
	})
}

// hangDocker hangs for the containers named in hang, and passes the rest to the fake.
type hangDocker struct {
	fake *fakeDocker
	mu   sync.Mutex
	hang map[string]bool
	ends []time.Time // when the requests that hung were given up
}

func (f *hangDocker) set(name string, on bool) { f.mu.Lock(); f.hang[name] = on; f.mu.Unlock() }

func (f *hangDocker) RoundTrip(r *http.Request) (*http.Response, error) {
	name := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/containers/"), "/json")
	f.mu.Lock()
	hang := f.hang[name] && r.URL.Path != "/containers/json"
	f.mu.Unlock()
	if hang {
		<-r.Context().Done()
		f.mu.Lock()
		f.ends = append(f.ends, time.Now())
		f.mu.Unlock()
		return nil, r.Context().Err()
	}
	return f.fake.RoundTrip(r)
}

// R6: what a monitor missed in a window does not count after it. Here 50 other docker monitors
// hang and keep all workers busy, so the check at the end of the window waits for a worker. A
// question of the watch about m ends meanwhile, and m alerts on what it missed in the window.
func TestDockerQuestionAfterWindowWithBusyWorkers(t *testing.T) {
	containers := running(50)
	containers["m"], containers["ok"] = "running", "running"
	dockerTest(t, containers, func(d *dockerRig) {
		zz := &hangDocker{fake: d.fake, hang: map[string]bool{}}
		d.dc.SetTransport(zz)
		for i := range 50 {
			zz.set(fmt.Sprintf("c%02d", i), true)
		}
		ch, other := d.channel(), d.channel()
		x := time.Now()
		for i := range 50 {
			d.monitor(store.CreateMonitorParams{Name: fmt.Sprintf("c%02d", i), TimeoutS: 60}, other)
		}
		time.Sleep(time.Second)
		m := d.monitorEvery(5*time.Minute, store.CreateMonitorParams{Name: "m", TimeoutS: 7}, ch)
		d.monitor(store.CreateMonitorParams{Name: "ok"}, other)
		time.Sleep(time.Until(x.Add(310 * time.Second)))
		d.expect("before the window", ch)
		zz.set("m", true)
		end := x.Add(483 * time.Second)
		d.maintain(time.Until(end), m.ID)
		time.Sleep(time.Until(end) - time.Second)
		d.expect("in the window", ch)
		d.status("in the window", m.ID, "maintenance maintenance")
		time.Sleep(30 * time.Minute)
		names, events := d.alerts(ch)
		t.Logf("alerts of m: %q", names)
		for i, n := range names {
			t.Logf("%s %v after the window ended: %s", n, events[i].Time.Sub(end), events[i].Message)
		}
		if len(events) == 0 {
			t.Fatal("m never alerted")
		}
		if took := events[0].Time.Sub(end); names[0] != "monitor.down m" || took < dockerBlind {
			t.Errorf("%s has the time %v after the window ended and was queued after it ended; want none before 2 minutes and 3 times without an answer after the window (R6)", names[0], took)
		}
		var first int64
		if err := d.st.R.QueryRow("SELECT min(time) FROM heartbeats_raw WHERE monitor_id = ? AND status = 'down'", m.ID).Scan(&first); err != nil {
			t.Fatal(err)
		}
		t.Logf("first down beat of m %v after the window ended", time.UnixMilli(first).Sub(end))
	})
}

// The same without busy workers: the question about m ends at the instant the window ends.
func TestDockerQuestionEndsWithTheWindow(t *testing.T) {
	hits := 0
	for range 20 {
		dockerTest(t, map[string]string{"m": "running", "ok": "running"}, func(d *dockerRig) {
			zz := &hangDocker{fake: d.fake, hang: map[string]bool{}}
			d.dc.SetTransport(zz)
			ch, other := d.channel(), d.channel()
			x := time.Now()
			m := d.monitorEvery(5*time.Minute, store.CreateMonitorParams{Name: "m", TimeoutS: 7}, ch)
			time.Sleep(time.Second)
			d.monitor(store.CreateMonitorParams{Name: "ok"}, other)
			time.Sleep(time.Until(x.Add(200 * time.Second)))
			zz.set("m", true)
			// check at x+300 ends x+307; questions end at x+324+10k; the first after 2 minutes at x+434
			end := x.Add(434 * time.Second)
			d.maintain(time.Until(end), m.ID)
			time.Sleep(time.Until(end) - time.Second)
			d.expect("in the window", ch)
			time.Sleep(30 * time.Minute)
			names, events := d.alerts(ch)
			if hits == 0 {
				zz.mu.Lock()
				for _, e := range zz.ends[:min(len(zz.ends), 16)] {
					t.Logf("request about m given up at x+%v", e.Sub(x))
				}
				zz.mu.Unlock()
			}
			if len(events) == 0 {
				t.Fatal("m never alerted")
			}
			if took := events[0].Time.Sub(end); took < dockerBlind {
				hits++
				t.Errorf("%s has the time %v after the window ended; want none before 2 minutes and 3 times without an answer after the window (R6)", names[0], took)
			}
		})
	}
	t.Logf("%d of 20 runs", hits)
}

// A deaf outage (the list answers, no container does) with a monitor that has its own alert.
// The other monitor is paused in the outage. Then Docker answers everything. Nothing is left
// that the watch asks about, so the outage ends only with the next check of the monitor that
// has its own alert, here up to an hour later, not after 90 seconds of answers. With stays, the
// container of that monitor keeps its own trouble: then the outage never ends, while without a
// deaf Docker (TestDockerBackWithOnlyAlertedMonitors) the list is enough.
func TestDockerDeafOutageWithOnlyAlertedLeft(t *testing.T) {
	for _, stays := range []bool{false, true} {
		dockerTest(t, map[string]string{"a": "running", "b": "running"}, func(d *dockerRig) {
			ch := d.channel()
			d.monitorEvery(time.Hour, store.CreateMonitorParams{Name: "a"}, ch)
			b := d.monitor(store.CreateMonitorParams{Name: "b"}, ch)
			time.Sleep(90 * time.Second)
			d.fake.set(func() { d.fake.containers["a"] = "504" })
			time.Sleep(70 * time.Minute)
			d.expect("a alone", ch, "monitor.down a")
			d.fake.set(func() { d.fake.containers["b"] = "504" }) // the list still answers
			time.Sleep(62 * time.Minute)
			d.expect("deaf outage", ch, "monitor.down a", lost)
			if _, e := d.alerts(ch); len(e) == 2 {
				t.Logf("outage text: %s", e[1].Message)
			}
			if err := d.r.Pause(context.Background(), b.ID); err != nil {
				t.Fatal(err)
			}
			time.Sleep(time.Minute)
			fixed := time.Now()
			d.fake.set(func() {
				d.fake.containers["b"] = "running"
				if !stays {
					d.fake.containers["a"] = "running"
				}
			})
			before := d.fake.inspected("a")
			time.Sleep(6 * time.Hour)
			got, _ := d.alerts(ch)
			t.Logf("a keeps its trouble %v: %q; docker.reachable %v after Docker answered everything; %d requests about a in 6 hours; %d rows open",
				stays, got, d.after(fixed, ch, back), d.fake.inspected("a")-before, d.count("SELECT count(*) FROM docker_outage WHERE open = 1"))
			if took := d.after(fixed, ch, back); took > 5*time.Minute {
				t.Errorf("a keeps its trouble %v: docker.reachable %v after Docker answered again, want about 90 s", stays, took)
			}
		})
	}
}

// A monitor with a long interval alerts alone on questions only. When Docker answers the watch
// about it again, how long does it stay down?
func TestDockerAloneByQuestionsRecovers(t *testing.T) {
	dockerTest(t, map[string]string{"a": "running", "b": "running", "d": "running", "c": "running"}, func(d *dockerRig) {
		ch, other := d.channel(), d.channel()
		a := d.monitorEvery(time.Hour, store.CreateMonitorParams{Name: "a"}, ch)
		time.Sleep(time.Second)
		for _, n := range []string{"b", "d", "c"} {
			d.monitor(store.CreateMonitorParams{Name: n}, other)
			time.Sleep(time.Second)
		}
		time.Sleep(5 * time.Minute)
		begin := time.Now()
		d.fake.set(func() { d.fake.containers["a"], d.fake.containers["b"], d.fake.containers["d"] = "504", "504", "504" })
		time.Sleep(6 * time.Minute)
		t.Logf("a: %v, monitor.down a after %v; checks of a since: %d", d.tally(ch), d.after(begin, ch, "monitor.down a"),
			d.count("SELECT count(*) FROM heartbeats_raw WHERE monitor_id = ? AND time >= ? AND status = 'unknown'", a.ID, begin.UnixMilli()))
		fixed := time.Now()
		d.fake.set(func() {
			d.fake.containers["a"], d.fake.containers["b"], d.fake.containers["d"] = "running", "running", "running"
		})
		time.Sleep(2 * time.Hour)
		t.Logf("b and d: %v", d.tally(other))
		t.Logf("monitor.up a %v after Docker answered again; b %v", d.after(fixed, ch, "monitor.up a"), d.after(fixed, other, "monitor.up b"))
		if took := d.after(fixed, ch, "monitor.up a"); took > 5*time.Minute {
			t.Errorf("a went down on questions alone and came up %v after Docker answered about it again", took)
		}
	})
}

// Docker hangs about b alone, for good; it answers about a all the time, except for 17 seconds.
// b's own alert is due after 2 minutes, but the time that makes it long is a question that ends
// while a check of b is under way, which may not alert (missed: !ask || !l.busy). So the case
// after it takes it: every monitor missed since the latest answer, and that is an outage.
func TestDockerShortBreakDuringCheckOfSilentMonitor(t *testing.T) {
	dockerTest(t, map[string]string{"a": "running", "b": "running"}, func(d *dockerRig) {
		zz := &hangDocker{fake: d.fake, hang: map[string]bool{"b": true}}
		d.dc.SetTransport(zz)
		cha, chb := d.channel(), d.channel()
		d.monitorEvery(time.Hour, store.CreateMonitorParams{Name: "a"}, cha)
		time.Sleep(3 * time.Second)
		x := time.Now()
		d.monitorEvery(50*time.Second, store.CreateMonitorParams{Name: "b", TimeoutS: 30}, chb)
		time.Sleep(155 * time.Second)
		d.expect("before the break", cha)
		d.expect("before the break", chb)
		d.docker(true, 17*time.Second) // shorter than dockerConfirm
		d.docker(false, 20*time.Minute)
		for _, ch := range []int64{cha, chb} {
			names, events := d.alerts(ch)
			for i, n := range names {
				t.Logf("channel %d: %s at x+%v: %s", ch, n, events[i].Time.Sub(x), events[i].Message)
			}
		}
		if n := d.tally(cha)[lost]; n != 0 {
			t.Errorf("the channel of a heard docker.unreachable %d times; Docker answered about a except for 17 s, which is shorter than %v", n, dockerConfirm)
		}
		if n := d.tally(chb)[lost]; n != 0 {
			t.Errorf("the channel of b heard docker.unreachable %d times; want only monitor.down b, as Docker answers about a", n)
		}
	})
}

// More than 50 docker monitors and a break of 15 seconds, too short for an outage. The check of
// one monitor and a question about a second one fall into it. Afterwards Docker answers
// everything. The watch then asks about 50 monitors that lack nothing at every turn, and the two
// that wait for an answer never get a turn (asked: those that lack nothing come first).
func TestDockerWaitingMonitorsAmongManyAreAsked(t *testing.T) {
	const n = 70
	dockerTest(t, running(n), func(d *dockerRig) {
		ch := d.channel()
		var ids []int64
		for i := range n {
			ids = append(ids, d.monitorEvery(time.Hour, store.CreateMonitorParams{Name: fmt.Sprintf("c%02d", i)}, ch).ID)
			time.Sleep(40 * time.Second) // the checks are 40 s apart
		}
		// c00 is due an hour after its first check. The break begins 2 s before.
		time.Sleep(time.Until(time.Now().Add(-n * 40 * time.Second).Add(time.Hour - 2*time.Second)))
		begin := time.Now()
		d.docker(true, 15*time.Second)
		d.fake.set(func() { d.fake.down = false })
		back := time.Now()
		before := 0
		for i := range n {
			before += d.fake.inspected(fmt.Sprintf("c%02d", i))
		}
		time.Sleep(30 * time.Minute)
		asked := -before
		for i := range n {
			asked += d.fake.inspected(fmt.Sprintf("c%02d", i))
		}
		unknown := d.count("SELECT count(*) FROM heartbeats_raw WHERE status = 'unknown' AND time >= ?", begin.UnixMilli())
		var latest string
		var at int64
		if err := d.st.R.QueryRow("SELECT status, time FROM heartbeats_raw WHERE monitor_id = ? ORDER BY time DESC LIMIT 1", ids[0]).Scan(&latest, &at); err != nil {
			t.Fatal(err)
		}
		t.Logf("alerts %v; %d checks without an answer; 30 minutes after Docker answered again: latest check of c00 is %s, from %v after the break; Docker was asked about containers %d times in those 30 minutes (%d checks were due)",
			d.tally(ch), unknown, latest, time.UnixMilli(at).Sub(back), asked, 30*60/40)
		if latest != "up" {
			t.Errorf("c00 is %s 30 minutes after Docker answered again; the README says that it is checked at once when Docker answers again", latest)
		}
		if asked > 400 {
			t.Errorf("Docker was asked about containers %d times in 30 minutes after a break of 15 s", asked)
		}
	})
}

// The same cause, other effect: with n docker monitors, Docker stops answering about two
// containers for good. With few monitors the watch's questions count and each alerts alone after
// about 2 minutes. With more than 50 that lack nothing, the two are never asked about, and alert
// only after three checks of their own.
func TestDockerTwoSilentAmongMany(t *testing.T) {
	for _, n := range []int{10, 70} {
		dockerTest(t, running(n), func(d *dockerRig) {
			ch, other := d.channel(), d.channel()
			// In place before the first check, as a check in flight reads the transport.
			seen := &firstRequest{next: d.fake}
			d.dc.SetTransport(seen)
			for i := range n {
				c := other
				if i < 2 {
					c = ch
				}
				d.monitorEvery(10*time.Minute, store.CreateMonitorParams{Name: fmt.Sprintf("c%02d", i)}, c)
				time.Sleep(600 * time.Second / time.Duration(n))
			}
			time.Sleep(15 * time.Second)
			seen.watch("/containers/c00/json")
			d.fake.set(func() { d.fake.containers["c00"], d.fake.containers["c01"] = "504", "504" })
			time.Sleep(2 * time.Hour)
			first := seen.first()
			t.Logf("%d monitors: monitor.down c00 %v after Docker first gave no answer about it, c01 %v; other channel %v",
				n, d.after(first, ch, "monitor.down c00"), d.after(first, ch, "monitor.down c01"), d.tally(other))
			if took := d.after(first, ch, "monitor.down c00"); took > 6*time.Minute {
				t.Errorf("%d monitors: monitor.down c00 %v after Docker first gave no answer about it, the README says after 2 minutes and three times, checks and questions together", n, took)
			}
		})
	}
}

// firstRequest remembers when Docker was first asked about a container, once watch named it.
type firstRequest struct {
	next  http.RoundTripper
	about string
	mu    sync.Mutex
	at    time.Time
}

func (f *firstRequest) RoundTrip(r *http.Request) (*http.Response, error) {
	f.mu.Lock()
	if f.at.IsZero() && r.URL.Path == f.about {
		f.at = time.Now()
	}
	f.mu.Unlock()
	return f.next.RoundTrip(r)
}

// watch begins to wait for the first request about path.
func (f *firstRequest) watch(path string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.about = path
}

func (f *firstRequest) first() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.at
}

// ruleDocker answers each request as rule says, from the name of the container ("" is the list)
// and the time since start: with code, or never with 0.
type ruleDocker struct {
	start time.Time
	rule  func(name string, since time.Duration) (code int)
}

func (f *ruleDocker) RoundTrip(r *http.Request) (*http.Response, error) {
	name := ""
	if r.URL.Path != "/containers/json" {
		name = strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/containers/"), "/json")
	}
	code := f.rule(name, time.Since(f.start))
	if code == 0 {
		<-r.Context().Done()
		return nil, r.Context().Err()
	}
	body := "[]"
	if name != "" {
		body = fmt.Sprintf(`{"Name":"/%s","State":{"Status":"running"}}`, name)
	}
	return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

// A request about a that began before Docker's latest answer ends without one, after b and the
// list got none for 20 seconds. Docker answers every other request about a, so this is no
// outage: a request that began before an answer says nothing about the time after it (R5).
func TestDockerRequestFromBeforeAnAnswer(t *testing.T) {
	for _, code := range []int{502, 0} {
		dockerTest(t, nil, func(d *dockerRig) {
			cha, chb := d.channel(), d.channel()
			f := &ruleDocker{start: time.Now()}
			f.rule = func(name string, since time.Duration) int {
				switch {
				case name == "a" && since >= 120*time.Second && since < 121*time.Second:
					return 0 // this one request hangs
				case name == "a":
					return 200
				case since >= 141*time.Second:
					return code // b and the list
				}
				return 200
			}
			d.dc.SetTransport(f)
			d.monitorEvery(20*time.Second, store.CreateMonitorParams{Name: "b", TimeoutS: 10}, chb)
			time.Sleep(500 * time.Millisecond)
			d.monitorEvery(2*time.Minute, store.CreateMonitorParams{Name: "a", TimeoutS: 60}, cha) // checks at 0.5, 120.5 s
			time.Sleep(10 * time.Minute)
			if n := d.tally(cha)[lost] + d.tally(chb)[lost]; n != 0 {
				t.Errorf("with %d: %d docker.unreachable, although Docker answers about a", code, n)
			}
			if names, _ := d.alerts(cha); len(names) != 0 {
				t.Errorf("with %d: the channel of a heard %v", code, names)
			}
			if names, _ := d.alerts(chb); len(names) != 1 || !strings.HasPrefix(names[0], "monitor.down") {
				t.Errorf("with %d: the channel of b heard %v, want that b is down", code, names)
			}
		})
	}
}

// tracedDocker answers each request as rule says, from the name of the container ("" is the
// list) and the time since start: with code after takes, or never with code 0. It notes the
// requests about containers.
type tracedDocker struct {
	start time.Time
	rule  func(name string, since time.Duration) (code int, takes time.Duration)
	mu    sync.Mutex
	calls []tracedCall
}

type tracedCall struct {
	name       string
	begin, end time.Duration
	answered   bool
}

func (f *tracedDocker) RoundTrip(r *http.Request) (*http.Response, error) {
	name := ""
	if r.URL.Path != "/containers/json" {
		name = strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/containers/"), "/json")
	}
	begin := time.Since(f.start)
	code, takes := f.rule(name, begin)
	if code == 0 {
		takes = 24 * time.Hour
	}
	note := func(answered bool) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if name != "" {
			f.calls = append(f.calls, tracedCall{name, begin, time.Since(f.start), answered})
		}
	}
	select {
	case <-time.After(takes):
	case <-r.Context().Done():
		note(false)
		return nil, r.Context().Err()
	}
	note(code < 502 || code > 504)
	body := "[]"
	if name != "" {
		body = fmt.Sprintf(`{"Name":"/%s","State":{"Status":"running"}}`, name)
	}
	return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

func (f *tracedDocker) log() []tracedCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// Monitor g has the containers g1 and g2. Docker hangs from 160 s on, and from 222 s on it
// answers about g1 again. The question about g at 225 s gets that answer at once, and waits a
// minute for g2. The answer counts when it comes (R2): Docker is not away.
func TestDockerAnswerAboutOneOfSeveralCountsAtOnce(t *testing.T) {
	dockerTest(t, nil, func(d *dockerRig) {
		chS, chG := d.channel(), d.channel()
		f := &tracedDocker{start: time.Now()}
		f.rule = func(name string, at time.Duration) (int, time.Duration) {
			if at < 160*time.Second || name == "g1" && at >= 222*time.Second {
				return 200, 0
			}
			return 0, 0
		}
		d.dc.SetTransport(f)
		time.Sleep(50 * time.Second)
		d.monitorEvery(time.Minute, store.CreateMonitorParams{Name: "s", TimeoutS: 30}, chS) // 50, 110, 170 s
		time.Sleep(11 * time.Second)
		d.monitorEvery(100*time.Second, store.CreateMonitorParams{Name: "g", Type: "docker", Config: `{"containers":["g1","g2"]}`, TimeoutS: 60}, chG) // 61, 161 s
		time.Sleep(20 * time.Minute)
		if n := d.tally(chS)[lost] + d.tally(chG)[lost]; n != 0 {
			t.Errorf("%d docker.unreachable although Docker answers about g1: %v and %v", n, d.tally(chS), d.tally(chG))
		}
	})
}

// Docker answers a question about a at 83 s, which began at 75 s. Nobody waits for that answer
// any more, because a check of a got one meanwhile, but it is an answer (R2). Docker hangs for
// what begins from 76 s on. The request about b from 77 s began before that answer, so Noct
// asks about b again before Docker counts as unreachable.
func TestDockerAnswerThatNobodyWaitsForCounts(t *testing.T) {
	dockerTest(t, nil, func(d *dockerRig) {
		ch := d.channel()
		f := &tracedDocker{start: time.Now()}
		f.rule = func(name string, at time.Duration) (int, time.Duration) {
			switch {
			case at >= 76*time.Second:
				return 0, 0
			case name == "c" && at >= 64*time.Second && at < 66*time.Second:
				return 502, 0 // one check of c gets no answer, so Noct begins to ask
			case name == "a" && at == 75*time.Second:
				return 200, 8 * time.Second // the question about a
			}
			return 200, 0
		}
		d.dc.SetTransport(f)
		start := time.Now()
		time.Sleep(5 * time.Second)
		d.monitorEvery(time.Minute, store.CreateMonitorParams{Name: "c", TimeoutS: 10}, ch) // 5, 65 s
		time.Sleep(10500 * time.Millisecond)
		d.monitorEvery(20*time.Second, store.CreateMonitorParams{Name: "a", TimeoutS: 10}, ch) // ... 75.5 s
		time.Sleep(1500 * time.Millisecond)
		d.monitorEvery(time.Minute, store.CreateMonitorParams{Name: "b", TimeoutS: 60}, ch) // 17, 77 s
		time.Sleep(10 * time.Minute)
		told := d.after(start, ch, lost)
		var latest time.Duration
		for _, c := range f.log() {
			if c.answered {
				latest = max(latest, c.end)
			}
		}
		for _, name := range []string{"a", "b", "c"} {
			if !slices.ContainsFunc(f.log(), func(c tracedCall) bool {
				return c.name == name && !c.answered && c.begin > latest && c.end <= told
			}) {
				t.Errorf("docker.unreachable at %v, but no request about %s began after Docker's latest answer at %v and ended without one before that", told, name, latest)
			}
		}
	})
}

// A check that panics does not keep the watch waiting for it: Docker counts as back after 90
// seconds of answers, not at the next check of that monitor an hour later.
func TestDockerPanicInACheck(t *testing.T) {
	dockerTest(t, map[string]string{"a": "running", "x": "running"}, func(d *dockerRig) {
		d.stop()
		var armed atomic.Bool
		checker := check.NewChecker(d.dc, nil)
		probe := func(ctx context.Context, cfg check.Config, timeout time.Duration) check.Result {
			if cfg.Docker != nil && cfg.Docker.Containers[0] == "x" && armed.CompareAndSwap(true, false) {
				panic("boom")
			}
			return checker.Probe(ctx, cfg, timeout)
		}
		d.st, d.r, _, d.stop = bootAll(d.t, d.path, probe, checker.Docker, nil)
		ch := d.channel()
		d.monitorEvery(time.Minute, store.CreateMonitorParams{Name: "a"}, ch)
		time.Sleep(10 * time.Second)
		d.monitorEvery(time.Hour, store.CreateMonitorParams{Name: "x"}, ch)
		time.Sleep(59*time.Minute + 45*time.Second)
		d.docker(true, 5*time.Minute)
		d.expect("outage", ch, lost)
		armed.Store(true) // the check of x that follows Docker's first answer panics
		d.docker(false, 10*time.Minute)
		d.expect("10 minutes after Docker is back", ch, lost, back)
	})
}
