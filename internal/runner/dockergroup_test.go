package runner

import (
	"fmt"
	"math/rand/v2"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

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
