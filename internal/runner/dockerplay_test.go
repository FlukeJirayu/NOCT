package runner

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/docker"
	"github.com/FlukeJirayu/NOCT/internal/monitor"
	"github.com/FlukeJirayu/NOCT/internal/stats"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

// The property test: random scripts of what Docker and the user do, played to the real runner,
// writer and database, and rules that must hold for every one of them (R1 to R5 are those of
// dockerWatch). The rules read what the fake Docker did, the checks that were recorded and the
// alerts that were queued. They know nothing of how dockerWatch decides.

const (
	playChannels = 2
	playMost     = 10 // monitors, with those made during the play
	hangs        = time.Hour
)

// dockerPlay is a script. Monitor i checks container i.
type dockerPlay struct {
	seed     uint64
	monitors []playMonitor
	start    int // how many exist from the start; the others are made by a step
	phases   []phase
	steps    []playStep
	end      time.Duration // nothing changes after it
}

type playMonitor struct {
	every, timeout time.Duration
	retries        int
	channels       []int
}

// phase is how Docker behaves from a moment on.
type phase struct {
	from       time.Duration
	engine     int // HTTP status for everything; 0: the connection fails; 200: see below
	hang       bool
	deaf       bool // hangs, except for the list
	list       reply
	containers []reply
}

// reply is a HTTP status after a time. 200 running, 201 exited.
type reply struct {
	code  int
	after time.Duration
}

type playStep struct {
	at      time.Duration
	what    string // restart, or for monitor id: pause, resume, edit, delete, create, link, maintain
	id      int    // maintain: 0 is every monitor
	channel int
	lasts   time.Duration // maintain
}

func (p *dockerPlay) at(t time.Duration) *phase {
	i, found := slices.BinarySearchFunc(p.phases, t, func(ph phase, t time.Duration) int { return cmp.Compare(ph.from, t) })
	if !found {
		i--
	}
	return &p.phases[i]
}

// reply is what a request that begins now gets. id is 0 for the list.
func (ph *phase) reply(id int) reply {
	r := ph.list
	if id > 0 {
		r = ph.containers[id-1]
	}
	switch {
	case ph.hang || ph.deaf && id > 0:
		return reply{after: hangs}
	case ph.engine != 200:
		return reply{code: ph.engine}
	}
	return r
}

func silentStatus(code int) bool { return code == 0 || code == 502 || code == 503 || code == 504 }

func newPlay(seed uint64) *dockerPlay {
	r := rand.New(rand.NewPCG(seed, 1))
	pick := func(from ...int) int { return from[r.IntN(len(from))] }
	seconds := func(n int) time.Duration { return time.Duration(n) * time.Second }
	p := &dockerPlay{seed: seed, start: 1 + r.IntN(6)}
	for range playMost {
		m := playMonitor{every: seconds(20 + r.IntN(281)), timeout: seconds(pick(1, 5, 10, 10, 30, 60)), retries: r.IntN(4)}
		if r.IntN(2) == 0 { // likely to be in step with an outage that repeats
			m.every = seconds(pick(20, 30, 60, 120, 300))
		}
		m.channels = [][]int{nil, {0}, {1}, {0, 1}, {0}, {0, 1}}[r.IntN(6)]
		p.monitors = append(p.monitors, m)
	}
	// On both sides of every limit: the question's 5 s, and the monitor's own timeout.
	latency := func(id int) time.Duration {
		own := 10 * time.Second
		if id > 0 {
			own = p.monitors[id-1].timeout
		}
		return []time.Duration{0, 0, 0, 100 * time.Millisecond, 4900 * time.Millisecond, 5100 * time.Millisecond, seconds(6), own - time.Second, own - time.Millisecond, own + time.Second, hangs}[r.IntN(11)]
	}
	cur := phase{engine: 200, list: reply{code: 200}, containers: make([]reply, playMost)}
	for i := range cur.containers {
		cur.containers[i].code = 200
	}
	p.end = 40 * time.Minute
	for t := time.Duration(0); t < p.end; {
		cur.containers = slices.Clone(cur.containers)
		cur.from = t
		p.phases = append(p.phases, cur)
		if r.IntN(12) == 0 { // comes and goes at a fixed rate
			down, up := seconds(5+r.IntN(56)), seconds(5+r.IntN(116))
			off, on := cur, cur
			off.engine, off.hang, on.engine, on.hang = pick(0, 502), r.IntN(2) == 0, 200, false
			for range 5 + r.IntN(15) {
				off.from, on.from = t+up, t+up+down
				p.phases = append(p.phases, off, on)
				t = on.from
			}
			cur.engine, cur.hang = 200, false
		}
		t += seconds(pick(1+r.IntN(15), 15+r.IntN(45), 60+r.IntN(400))) + time.Duration(r.IntN(1000))*time.Millisecond
		switch r.IntN(7) {
		case 0:
			cur.engine = pick(200, 0, 502, 503, 504)
		case 1:
			cur.hang = r.IntN(2) == 0
		case 2:
			cur.deaf = r.IntN(2) == 0
		case 3:
			cur.engine, cur.hang, cur.deaf = 200, false, false
		case 4:
			cur.list = reply{pick(200, 200, 200, 500, 403, 0, 504), latency(0)}
		case 5: // slow for everything
			for i := range cur.containers {
				cur.containers[i].after = latency(i + 1)
			}
		case 6:
			cur.containers = slices.Clone(cur.containers)
			i := r.IntN(p.start)
			cur.containers[i] = reply{pick(200, 200, 201, 201, 404, 500, 502), latency(i + 1)}
		}
	}
	p.end = p.phases[len(p.phases)-1].from
	made := p.start
	for range r.IntN(8) {
		s := playStep{at: 30*time.Second + rand1(r, p.end), what: []string{"restart", "restart", "pause", "resume", "edit", "delete", "create", "link"}[r.IntN(8)], id: 1 + r.IntN(p.start), channel: r.IntN(playChannels)}
		if s.what == "create" {
			if made == playMost {
				continue
			}
			made++
		}
		p.steps = append(p.steps, s)
	}
	if seed%2 == 0 { // every other play has maintenance windows
		r := rand.New(rand.NewPCG(seed, 2))
		for range 1 + r.IntN(4) {
			s := playStep{at: 30*time.Second + rand1(r, p.end), what: "maintain", id: r.IntN(p.start + 1)}
			s.lasts = min(rand1(r, 10*time.Minute), rand1(r, 30*time.Minute)) + time.Second
			p.steps = append(p.steps, s)
		}
	}
	slices.SortFunc(p.steps, func(a, b playStep) int { return cmp.Compare(a.at, b.at) })
	n := p.start
	for i := range p.steps {
		if p.steps[i].what == "create" {
			n++
			p.steps[i].id = n
		}
	}
	return p
}

func rand1(r *rand.Rand, d time.Duration) time.Duration {
	return time.Duration(r.Int64N(d.Milliseconds())) * time.Millisecond
}

// playDocker is the Docker Engine of a play. It keeps what became of each inspect.
type playDocker struct {
	p     *dockerPlay
	now   func() time.Duration
	mu    sync.Mutex
	calls map[string]playCall
}

type playCall struct {
	reply      reply
	begin, end time.Duration
	answered   bool
}

func callKey(id int, at time.Duration) string { return fmt.Sprint(id, " ", at.Milliseconds()) }

func (d *playDocker) RoundTrip(req *http.Request) (*http.Response, error) {
	id := 0
	if req.URL.Path != "/containers/json" {
		id, _ = strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(req.URL.Path, "/containers/c"), "/json"))
	}
	c := playCall{begin: d.now()}
	c.reply = d.p.at(c.begin).reply(id)
	var err error
	select {
	case <-time.After(c.reply.after):
		c.answered = !silentStatus(c.reply.code)
	case <-req.Context().Done():
		err = req.Context().Err()
	}
	c.end = d.now()
	if id > 0 {
		d.mu.Lock()
		d.calls[callKey(id, c.begin)] = c
		d.mu.Unlock()
	}
	if err == nil && c.reply.code == 0 {
		err = errors.New("connection refused")
	}
	if err != nil {
		return nil, err
	}
	code, body := c.reply.code, "[]"
	if id > 0 {
		body = fmt.Sprintf(`{"Name":"/c%d","State":{"Status":"running"}}`, id)
		if code == 201 {
			code, body = 200, fmt.Sprintf(`{"Name":"/c%d","State":{"Status":"exited"}}`, id)
		}
	}
	return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
}

// event is one line of the story of a play, in the order in which it happened: a check that was
// recorded, news of Docker (id 0), or a step.
type event struct {
	at     time.Duration // of a check: when it began
	id     int
	status monitor.Status
	alert  monitor.Alert
	step   *playStep
	told   []int64 // of news that Docker is away: the monitors for whose sake
	probe  bool    // no check, but a question of the watch about the monitor
}

// stage is a play as it runs.
type stage struct {
	*dockerRig
	p     *dockerPlay
	start time.Time
	fake  *playDocker
	mu    sync.Mutex
	story []event
	told  int // how much of the story judge has read

	windows []playWindow
}

// playWindow is a maintenance window of monitor id, or of all if that is 0.
type playWindow struct {
	id       int
	from, to time.Duration
}

// inWindow reports whether a window covers monitor id at t.
func (s *stage) inWindow(id int, t time.Duration) bool {
	return slices.ContainsFunc(s.windows, func(w playWindow) bool { return (w.id == 0 || w.id == id) && w.from <= t && t < w.to })
}

// windowEnd is when the latest window of monitor id that began before now ends, -1 if there is none.
func (s *stage) windowEnd(id int, now time.Duration) time.Duration {
	end := time.Duration(-1)
	for _, w := range s.windows {
		if (w.id == 0 || w.id == id) && w.from <= now {
			end = max(end, w.to)
		}
	}
	return end
}

func newStage(t *testing.T, path string, p *dockerPlay) *stage {
	s := &stage{p: p, start: time.Now()}
	s.fake = &playDocker{p: p, now: s.now, calls: map[string]playCall{}}
	dc, _ := docker.New("tcp://docker")
	dc.SetTransport(s.fake)
	s.dockerRig = &dockerRig{t: t, path: path, dc: dc, seen: func(beats []stats.Beat) {
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, b := range beats {
			if b.StatusOnly {
				continue
			}
			e := event{at: b.Time.Sub(s.start), id: int(b.MonitorID), status: b.Status, alert: b.Alert, probe: b.Probe}
			if !b.DockerDownSince.IsZero() {
				e.told = b.DockerMonitors
			}
			s.story = append(s.story, e)
		}
	}}
	s.dockerRig.start()
	return s
}

func (s *stage) now() time.Duration { return time.Since(s.start) }

func (s *stage) tell(step playStep) {
	s.mu.Lock()
	defer s.mu.Unlock()
	step.at = s.now()
	s.story = append(s.story, event{at: step.at, id: -1, step: &step})
}

func (s *stage) create(id int) {
	m := s.p.monitors[id-1]
	var ch []int64
	for _, c := range m.channels {
		ch = append(ch, int64(c+1))
	}
	s.tell(playStep{what: "create", id: id})
	s.monitorEvery(m.every, store.CreateMonitorParams{Name: fmt.Sprintf("c%d", id), Retries: int64(m.retries), TimeoutS: int64(m.timeout / time.Second)}, ch...)
}

func (s *stage) do(step playStep) {
	s.t.Helper()
	ctx, id := context.Background(), int64(step.id)
	row, err := s.st.GetMonitor(ctx, id)
	if gone := err != nil; gone && step.what != "restart" && step.what != "create" && (step.what != "maintain" || id > 0) {
		return
	}
	switch step.what {
	case "restart":
		s.stop()
		s.tell(step)
		s.dockerRig.start()
		return
	case "create":
		s.create(step.id)
		return
	case "maintain":
		from := s.now().Truncate(time.Millisecond)
		w := playWindow{step.id, from, from + step.lasts}
		if id > 0 {
			s.maintain(step.lasts, id)
		} else if _, err = s.st.CreateMaintenanceWindow(ctx, store.CreateMaintenanceWindowParams{
			Name: "w", Target: "all", Kind: "once",
			StartsAt: new(s.start.Add(w.from).UnixMilli()), EndsAt: new(s.start.Add(w.to).UnixMilli()),
		}); err == nil {
			err = s.r.ReloadMaintenance(ctx)
		}
		s.windows = append(s.windows, w)
	case "pause":
		err = s.r.Pause(ctx, id)
	case "resume":
		if row.Status != "paused" {
			return
		}
		err = s.r.Resume(ctx, id)
	case "edit":
		if row.Status == "paused" {
			return
		}
		err = s.r.Updated(ctx, row, true)
	case "delete":
		s.r.Remove(id)
		_, err = s.st.DeleteMonitor(ctx, id)
	case "link":
		if s.count("SELECT count(*) FROM monitor_notifications WHERE monitor_id = ? AND notification_id = ?", id, step.channel+1) > 0 {
			return
		}
		err = s.st.AddMonitorNotification(ctx, store.AddMonitorNotificationParams{MonitorID: id, NotificationID: int64(step.channel + 1)})
	}
	if err != nil {
		s.t.Fatalf("seed %d: %s: %v", s.p.seed, step.what, err)
	}
	s.tell(step)
}

// The limits that the README gives.
const (
	gapRule    = 10 * time.Minute // between two "unreachable" alerts of a channel
	steadyRule = 90 * time.Second // of answers before "reachable"
	quietRule  = 20 * time.Second // silence that alerts nobody
	aloneRule  = 2 * time.Minute  // and three checks, before a monitor alone alerts
)

// silentAtMost is how long a monitor may lack answers without an alert: its three checks, with
// the question and the pause before each, or the check of another monitor at the end.
func silentAtMost(m playMonitor) time.Duration {
	return aloneRule + 4*(m.timeout+15*time.Second) + time.Minute
}

// uncoveredAtMost is how long a monitor may fail or lack answers without an alert.
func uncoveredAtMost(m playMonitor) time.Duration {
	return time.Duration(m.retries+1) * (m.every + silentAtMost(m))
}

// settled is how long after the last change everything must be as after a restart (R4).
func (p *dockerPlay) settled() (d time.Duration) {
	for _, m := range p.monitors {
		d = max(d, uncoveredAtMost(m))
	}
	return d + gapRule + steadyRule
}

// track is what the rules know about one monitor.
type track struct {
	playMonitor
	active     bool
	fails      int           // checks that Docker answered with a failure, since the last success
	last       time.Duration // when the latest check began; -1: the next one may come at any time
	caught     bool          // Docker answered a question about it after its latest check had no answer
	lacks      int           // checks without an answer in a row, questions aside
	lackAt     time.Duration
	heard      bool          // Docker answered a question about it since lackAt
	verdict    time.Duration // when the question began that just went without an answer, else -1
	byQuestion bool          // it alerted alone at a question, and was not checked since
	down       bool          // the monitor's own alert is open
	begun      time.Duration // the latest check; -1: none since it started over
	alone      bool          // it alerted for want of answers, and got none since
	missing    int           // checks without an answer in a row
	missingAt  time.Duration
	answeredAt time.Duration   // when the latest answer came, since the restart; -1: none
	was, until time.Duration   // answeredAt before the monitor started over at until; -1: none
	troubled   time.Duration   // since when it fails or lacks answers without an alert of its own; -1: not
	linked     []time.Duration // per channel, since when; -1: not
	seen       time.Duration   // when the latest check ended, or it started over
}

func (k *track) startOver(now time.Duration) {
	*k = track{playMonitor: k.playMonitor, active: true, begun: -1, last: -1, answeredAt: -1, was: k.answeredAt, until: now, troubled: -1, verdict: -1, linked: k.linked, seen: now}
	for c, at := range k.linked {
		if at >= 0 {
			k.linked[c] = now
		}
	}
}

// judge returns the first rule that the story breaks, or "".
func (s *stage) judge(alerts [playChannels][]playAlert) string {
	tracks := make([]track, len(s.p.monitors))
	for i, m := range s.p.monitors {
		tracks[i] = track{playMonitor: m, linked: []time.Duration{-1, -1}, last: -1, answeredAt: -1, was: -1, troubled: -1, verdict: -1}
	}
	var open [playChannels]bool
	last := [playChannels]time.Duration{-gapRule, -gapRule}
	restarted := time.Duration(0)
	silent := time.Duration(-1) // since when no check got an answer; -1: the latest did
	var steady time.Duration    // since when no check lacked an answer, except of those that are alone
	// covered checks that every monitor in trouble has an alert that is open, or not for long.
	covered := func(now time.Duration) string {
		for i := range tracks {
			k := &tracks[i]
			if !k.active || k.troubled < 0 || k.down || s.inWindow(i+1, now) {
				continue
			}
			for c, since := range k.linked {
				if since < 0 || open[c] {
					continue
				}
				since = max(since, k.troubled, restarted, s.windowEnd(i+1, now))
				if limit := uncoveredAtMost(k.playMonitor) + max(0, last[c]+gapRule-since); now-since > limit {
					return fmt.Sprintf("never lost: monitor %d fails without an alert on channel %d from %v to %v, at most %v", i+1, c, since, now, limit)
				}
			}
		}
		return ""
	}
	news := func(now time.Duration, up bool, c int) string {
		if open[c] != up {
			return fmt.Sprintf("once: channel %d hears %v at %v again", c, up, now)
		}
		if up {
			for i, k := range tracks {
				if k.active && k.missing > 0 && !k.alone {
					return fmt.Sprintf("reachable at %v, but monitor %d has no answer", now, i+1)
				}
			}
			if now-steady < steadyRule {
				return fmt.Sprintf("reachable at %v, but steady only since %v", now, steady)
			}
			return ""
		}
		if now-last[c] < gapRule {
			return fmt.Sprintf("gap: channel %d hears unreachable at %v and %v", c, last[c], now)
		}
		linked, long, newest, answered := false, silent >= 0 && now-silent >= quietRule, -1, false
		for i, k := range tracks {
			if !k.active {
				continue
			}
			linked = linked || k.linked[c] >= 0
			long = long || k.missing > 0 && now-k.missingAt >= quietRule
			if k.answeredAt >= 0 && (newest < 0 || k.answeredAt > tracks[newest].answeredAt) {
				newest = i
			}
		}
		if newest >= 0 {
			answered = tracks[newest].missing == 0
		}
		switch {
		case !linked:
			return fmt.Sprintf("R5: channel %d hears of an outage at %v, but no docker monitor uses it", c, now)
		case answered:
			return fmt.Sprintf("R5: unreachable at %v, but monitor %d got an answer at %v and none failed since", now, newest+1, tracks[newest].answeredAt)
		case !long:
			return fmt.Sprintf("unreachable at %v without %v of silence", now, quietRule)
		}
		return ""
	}
	// mayBeAlone reports whether monitor id may alert for want of answers (R3): three times and
	// two minutes without one, while Docker answered about another monitor.
	mayBeAlone := func(id int, now time.Duration) bool {
		k := &tracks[id-1]
		if k.missing < 3 || now-k.missingAt < aloneRule {
			return false
		}
		for i := range tracks {
			// An answer counts as long as its monitor was the same: now may be when a check
			// began that ended after the other monitor was edited.
			if o := &tracks[i]; i != id-1 && (o.answeredAt > k.missingAt || o.was > k.missingAt && now <= o.until) {
				return true
			}
		}
		return false
	}
	for i, e := range s.story {
		s.told = i + 1
		if e.step != nil {
			switch k := &tracks[max(e.step.id, 1)-1]; e.step.what {
			case "restart":
				restarted, steady, silent = e.at, e.at, -1
				for i := range tracks {
					k := &tracks[i]
					if s.windowEnd(i+1, e.at) > k.seen {
						k.fails = 0
					}
					k.begun, k.answeredAt, k.missing, k.alone, k.seen = -1, -1, 0, false, e.at
					k.last, k.caught, k.lacks, k.heard = -1, false, 0, false // a new process checks at a moment of its choice
				}
			case "create":
				for _, c := range k.channels {
					k.linked[c] = e.at
				}
				k.startOver(e.at)
			case "resume", "edit":
				k.startOver(e.at)
			case "pause", "delete":
				k.active = false // an outage stays open: the question whether Docker is there ends it
			case "link":
				if k.linked[e.step.channel] < 0 {
					k.linked[e.step.channel] = e.at
				}
			}
			continue
		}
		if e.id == 0 {
			// R6: not in a window, nor after one before it was checked again. A window that begins
			// at the moment of the alert may begin after it.
			for _, id := range e.told {
				if !tracks[id-1].active || s.windowEnd(int(id), e.at-time.Millisecond) > tracks[id-1].seen {
					return fmt.Sprintf("R6: unreachable at %v for monitor %d, active %v, in or after maintenance", e.at, id, tracks[id-1].active)
				}
				if tracks[id-1].missing == 0 { // R5: only for monitors that got no answer themselves
					return fmt.Sprintf("R5: unreachable at %v for monitor %d, which lacks no answer", e.at, id)
				}
			}
			for c := range alerts {
				if len(alerts[c]) == 0 || alerts[c][0].at != e.at.Truncate(time.Millisecond) { // stored in milliseconds
					continue
				}
				a := alerts[c][0]
				if !a.up && !slices.ContainsFunc(e.told, func(id int64) bool { return tracks[id-1].linked[c] >= 0 }) {
					continue // of other news at the same moment, or of none
				}
				alerts[c] = alerts[c][1:]
				if msg := news(e.at, a.up, c); msg != "" {
					return msg
				}
				if open[c] = !a.up; open[c] {
					last[c] = e.at
				} else {
					for i := range tracks { // from now on it needs an alert of its own
						if k := &tracks[i]; k.troubled >= 0 {
							k.troubled = e.at
						}
					}
				}
			}
			continue
		}
		k := &tracks[e.id-1]
		call, ok := s.fake.calls[callKey(e.id, e.at)]
		if !ok || !k.active {
			return fmt.Sprintf("monitor %d has a check at %v that nobody made", e.id, e.at)
		}
		if msg := covered(call.end); msg != "" {
			return msg
		}
		if took := call.end - call.begin; took != min(call.reply.after, k.timeout) {
			return fmt.Sprintf("R1: the check of monitor %d at %v took %v, not its timeout %v or the %v that Docker took", e.id, e.at, took, k.timeout, call.reply.after)
		}
		if e.probe {
			// R7: a question of the watch. It says whether Docker answers, and nothing else: no
			// status, no alert, and it is not the check that ends a window.
			if e.status != "" || e.alert != monitor.NoAlert {
				return fmt.Sprintf("R7: the question about monitor %d at %v has status %q and alert %q", e.id, e.at, e.status, e.alert)
			}
			if call.answered {
				k.caught = k.caught || k.lacks > 0 || k.byQuestion
				k.heard = k.heard || k.lacks > 0
				// An answer is an answer (R2): while Docker gives one to the watch, the monitor
				// does not alert for want of answers, also if its checks get none. The README
				// says so, and that it then shows as unknown.
				if k.lacks > 0 && k.troubled >= 0 {
					k.troubled = call.end
				}
				k.missing, k.alone, k.answeredAt, silent = 0, false, call.end, -1
				continue
			}
			if k.answeredAt >= call.begin {
				// Docker answered about the monitor after this question began, so it says nothing
				// about the monitor: only that Docker's answers had a break.
				steady = call.end
				continue
			}
			if silent < 0 && k.missing == 0 { // the silence begins with a monitor that lacked nothing
				silent = call.end
			}
			if k.missing++; k.missing == 1 {
				k.missingAt = call.end
			}
			if !k.alone {
				steady = call.end
			}
			if k.troubled < 0 {
				k.troubled = call.end
			}
			if (k.down || s.inWindow(e.id, call.end)) && mayBeAlone(e.id, call.end) {
				k.alone, k.byQuestion = true, true // no new alert, but it is checked when Docker answers
			}
			k.verdict = e.at
			continue
		}
		if verdict := k.verdict; verdict == e.at && !call.answered && e.status == monitor.Down {
			// R3: the question was the time without an answer after which the monitor alerts
			// alone. That is no check (R7).
			k.verdict = -1
			if e.status != monitor.Down || e.alert != monitor.AlertDown || k.down || s.inWindow(e.id, call.end) || !mayBeAlone(e.id, call.end) {
				return fmt.Sprintf("R3: monitor %d is %s at %v (alert %q) after a question without an answer, down before: %v, %d times without one since %v", e.id, e.status, e.at, e.alert, k.down, k.missing, k.missingAt)
			}
			k.down, k.alone, k.byQuestion = true, true, true
			continue
		}
		k.verdict = -1
		planned, ended := s.inWindow(e.id, call.end), s.windowEnd(e.id, call.end) > k.seen
		if ended = ended && !planned; ended { // what failed in the window does not count (R6)
			k.fails, k.missing, k.alone, k.begun, k.last, k.lacks, k.caught, k.heard = 0, 0, false, -1, -1, 0, false, false
		}
		k.seen = call.end
		// Twice in a row only when Docker answered a question about it right after its check
		// had no answer (R7).
		if k.begun >= 0 && e.at-k.begun < time.Second && !k.caught {
			return fmt.Sprintf("monitor %d is checked at %v and %v", e.id, k.begun, e.at)
		}
		k.begun = e.at
		// R7: what Docker says about a container is used once per interval. A check comes sooner
		// only when Docker answers the watch about a monitor whose latest check had no answer.
		// The check at the end of a window (M4) may end in the next one.
		if k.last >= 0 && !k.caught && s.windowEnd(e.id, e.at) <= k.last && e.at-k.last < k.every-time.Second {
			return fmt.Sprintf("R7: monitor %d is checked at %v and %v, every %v, for no reason", e.id, k.last, e.at, k.every)
		}
		k.last, k.caught, k.byQuestion = e.at, false, false
		if call.answered {
			k.lacks, k.heard = 0, false
		} else if k.lacks++; k.lacks == 1 {
			k.lackAt = call.end
		}
		want := monitor.NoAlert
		switch {
		case !call.answered:
			if silent < 0 && k.missing == 0 {
				silent = call.end
			}
			if k.missing++; k.missing == 1 {
				k.missingAt = call.end
			}
			if !k.alone {
				steady = call.end
			}
			if planned != (e.status == monitor.Maintenance) {
				return fmt.Sprintf("monitor %d is %s at %v without an answer, in maintenance: %v", e.id, e.status, e.at, planned)
			}
			if planned || e.status == monitor.Unknown {
				break
			}
			if e.status != monitor.Down || e.alert != monitor.AlertDown || k.down {
				return fmt.Sprintf("R3: monitor %d is %s at %v (alert %q), but Docker did not answer", e.id, e.status, e.at, e.alert)
			}
			if !mayBeAlone(e.id, call.end) {
				return fmt.Sprintf("R3: monitor %d alerts alone at %v after %d times without an answer since %v, and %d checks since %v, with an answer to the watch: %v", e.id, call.end, k.missing, k.missingAt, k.lacks, k.lackAt, k.heard)
			}
			want, k.down = monitor.AlertDown, true
		case e.status == monitor.Unknown:
			return fmt.Sprintf("R2: monitor %d is unknown at %v, but Docker answered %d", e.id, e.at, call.reply.code)
		case call.reply.code == 200:
			if k.down {
				want = monitor.AlertUp
			}
			k.fails, k.down, k.troubled = 0, false, -1
		case planned:
			if k.fails = 0; e.status != monitor.Maintenance {
				return fmt.Sprintf("monitor %d fails in maintenance at %v, but is %s", e.id, e.at, e.status)
			}
		default:
			if k.fails++; k.fails > k.retries && !k.down {
				k.down, want = true, monitor.AlertDown
			}
		}
		if call.answered {
			k.missing, k.alone, k.answeredAt, silent = 0, false, call.end, -1
		}
		if e.alert != want {
			return fmt.Sprintf("monitor %d at %v alerts %q, want %q after %d failures in a row (retries %d)", e.id, e.at, e.alert, want, k.fails, k.retries)
		}
		if (k.fails > 0 || k.missing > 0) && k.troubled < 0 {
			k.troubled = call.end
		}
		// A monitor that is down has its alert, so nobody waits for it once it could be alone.
		// Nor in a window, where it alerts nobody.
		if (k.down || planned) && mayBeAlone(e.id, call.end) {
			k.alone = true
		}
	}
	for c := range alerts {
		if len(alerts[c]) > 0 {
			return fmt.Sprintf("channel %d has news of Docker at %v that nobody told", c, alerts[c][0].at)
		}
	}
	return covered(s.now())
}

type playAlert struct {
	at time.Duration
	up bool
}

// news returns the alerts about Docker itself, per channel.
func (s *stage) news() (alerts [playChannels][]playAlert) {
	s.t.Helper()
	for c := range alerts {
		_, events := s.alerts(int64(c + 1))
		for _, e := range events {
			if e.Monitor.ID == 0 {
				alerts[c] = append(alerts[c], playAlert{e.Time.Sub(s.start), e.Event == "docker.reachable"})
			}
		}
	}
	return alerts
}

// shown is what the web shows of each monitor.
func (s *stage) shown() string {
	s.t.Helper()
	rows, err := s.st.R.Query(`SELECT m.name || ' ' || CASE WHEN m.status = 'paused' THEN 'paused'
		WHEN h.status = 'unknown' THEN 'unknown' ELSE m.status END
		FROM monitors m LEFT JOIN heartbeats_raw h ON h.monitor_id = m.id AND h.time = (SELECT max(time) FROM heartbeats_raw WHERE monitor_id = m.id)
		ORDER BY m.id`)
	if err != nil {
		s.t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var all []string
	for rows.Next() {
		var one string
		if err := rows.Scan(&one); err != nil {
			s.t.Fatal(err)
		}
		all = append(all, one)
	}
	if err := rows.Err(); err != nil {
		s.t.Fatal(err)
	}
	return strings.Join(all, ", ")
}

// runPlay plays p, then lets a new process look at how it ended.
func runPlay(t *testing.T, p *dockerPlay, count func(what string)) {
	path := filepath.Join(t.TempDir(), "t.db")
	synctest.Test(t, func(t *testing.T) {
		s := newStage(t, path, p)
		for range playChannels {
			s.channel()
		}
		for i := range p.start { // the first check is at once, so they start one by one
			s.create(i + 1)
			time.Sleep(777 * time.Millisecond)
		}
		for _, step := range p.steps {
			time.Sleep(step.at - s.now())
			s.do(step)
		}
		over := max(p.end, s.now())
		for _, w := range s.windows {
			over = max(over, w.to)
		}
		settled := over + p.settled()
		time.Sleep(settled - s.now())
		was, news := s.shown(), s.news()
		s.stop()
		s.mu.Lock()
		for _, e := range s.story {
			count("beat " + string(e.status))
			count("alert " + string(e.alert))
			if call := s.fake.calls[callKey(e.id, e.at)]; e.alert == monitor.AlertDown && !call.answered {
				count("alone")
			}
		}
		for _, n := range news {
			for _, a := range n {
				count(fmt.Sprint("reachable ", a.up))
			}
		}
		msg := s.judge(news)
		s.mu.Unlock()
		if msg == "" {
			// R4: a new process with a new state sees the same.
			s.stop = func() {}
			s.dockerRig.start()
			if _, err := s.st.W.Exec("DELETE FROM heartbeats_raw; DELETE FROM status_changes; DELETE FROM docker_outage; UPDATE monitors SET status = 'pending' WHERE status != 'paused'"); err != nil {
				t.Fatal(err)
			}
			s.stop()
			s.dockerRig.start()
			time.Sleep(p.settled())
			if now := s.shown(); now != was {
				msg = fmt.Sprintf("R4: after the last change at %v and %v more it shows\n%s\nbut a new process shows\n%s", p.end, p.settled(), was, now)
			}
		}
		if msg != "" {
			for _, e := range s.story[max(0, s.told-90):s.told] {
				c := s.fake.calls[callKey(e.id, e.at)]
				t.Logf("%v to %v: monitor %d %s %s, Docker %+v, step %+v", e.at, c.end, e.id, e.status, e.alert, c.reply, e.step)
			}
			t.Logf("alerts %v", news)
			t.Errorf("NOCT_DOCKER_SEED=%d NOCT_DOCKER_PLAYS=1: %s", p.seed, msg)
		}
	})
}

// TestDockerPlays plays the seeds from NOCT_DOCKER_SEED on. NOCT_DOCKER_PLAYS sets how many,
// for a longer run.
func TestDockerPlays(t *testing.T) {
	t.Parallel()
	first, _ := strconv.ParseUint(os.Getenv("NOCT_DOCKER_SEED"), 10, 64)
	n, err := strconv.Atoi(os.Getenv("NOCT_DOCKER_PLAYS"))
	if err != nil {
		n = 12
	}
	var mu sync.Mutex
	seen := map[string]int{}
	count := func(what string) { mu.Lock(); defer mu.Unlock(); seen[what]++ }
	t.Run("regressions", func(t *testing.T) {
		for _, seed := range []uint64{
			101029,    // an edit during a check longer than the interval: two checks at the same moment
			332,       // the last monitor without an answer gets one: its beat comes before the news
			5014,      // the monitor that got the latest answer is being checked, and others lack one
			9000076,   // a window begins at the moment of an alert
			9200225,   // a monitor is edited while another, which alerts alone for its answer, is checked
			1100046,   // Docker answers a question right after the check of the same monitor had no answer
			1300637,   // Docker answers every question about a monitor, and none of its checks
			982341707, // a monitor that alerted alone at a question is checked when Docker answers about it
			982377777, // the same for a monitor that was down already
			8300162,   // a question ends without an answer after a check of the same monitor got one
			982606492, // a restart just after a maintenance window, with a latest check without an answer
		} {
			runPlay(t, newPlay(seed), count)
		}
	})
	workers := uint64(runtime.GOMAXPROCS(0))
	var wg sync.WaitGroup
	for w := range workers {
		wg.Go(func() {
			for seed := first + w; seed < first+uint64(n) && !t.Failed(); seed += workers {
				t.Run(fmt.Sprint(seed), func(t *testing.T) { runPlay(t, newPlay(seed), count) })
			}
		})
	}
	wg.Wait()
	t.Log(seen)
	for _, what := range []string{"beat unknown", "beat maintenance", "alert monitor.down", "alert monitor.up", "alone", "reachable false", "reachable true"} {
		if seen[what] == 0 && err != nil {
			t.Errorf("no play has %q, so the rules about it were not tested", what)
		}
	}
}
