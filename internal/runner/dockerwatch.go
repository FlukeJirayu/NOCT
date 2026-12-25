package runner

import (
	"cmp"
	"maps"
	"slices"
	"time"
)

const (
	// dockerAsk is how often Docker is asked whether it answers, from the first check without an
	// answer until all is well again.
	dockerAsk = 10 * time.Second
	// dockerConfirm is how long Docker must have been silent before it is an outage.
	dockerConfirm = 20 * time.Second
	// dockerSteady is how long Docker must answer without a break before the outage is over, so
	// that a Docker that comes and goes is one outage.
	dockerSteady = 90 * time.Second
	// dockerBlind and dockerMisses are how long, and for how many checks in a row, a monitor may
	// go without an answer before that is an alert, although Docker answers the list or others.
	dockerBlind  = 2 * time.Minute
	dockerMisses = 3
	// longestCheck is the largest timeout of a monitor. An answer that comes later than this
	// after a check failed is to a request that began after it failed.
	longestCheck = time.Minute
	// dockerAsks is how many questions about containers may wait for Docker at a time.
	dockerAsks = 50
)

// dockerWatch decides what it means that Docker does not answer a check. These rules hold:
//
//   - R1: no check is cut short. Every check has the timeout of its monitor, whatever Docker
//     did before; only the watch's own question whether Docker is there has a fixed one.
//   - R2: every answer, to that question or to any check, ends the silence.
//   - R3: no answer is never evidence that a container is down. The check is unknown, and the
//     watch asks about the container again soon. After dockerBlind and dockerMisses times
//     without an answer it is one alert: of that monitor alone if Docker answered another one
//     meanwhile, else of Docker, for all. The alert of Docker comes sooner, after dockerConfirm,
//     once every monitor was asked in vain (R5): it says nothing about a container. An answer
//     to a question of the watch about the monitor is an answer too (R2): while Docker gives
//     those, the monitor does not alert, although its checks may go without one.
//   - R4: nothing has to be restarted. Once Docker behaves, every monitor shows what a new
//     process would show, after its interval and timeout plus the times above.
//   - R5: an outage is alerted only when no monitor can be checked: every one of them was
//     checked or asked about since the latest answer about any container, and got none, also
//     not about one of several containers. While a check or a question of a monitor that lacks
//     nothing is on its way, it is no outage, and a monitor that is new or resumed is told of
//     one only when it got no answer itself. So when one monitor gets no
//     answer the watch asks about one that lacks nothing, and when that fails too, about all the
//     others at once. An answer ends the claim. So all docker monitors are affected, and their
//     channels are the ones to tell. The outage is over when Docker answered every check and
//     every question that began within dockerSteady.
//   - R6: a monitor in a maintenance window is evidence like any other, but nobody is told for
//     its sake: not about it alone, and not on its channels about Docker. What it missed in the
//     window does not count after it. Its channels hear of an outage that goes on from its first
//     check after the window.
//   - R7: the watch never has a monitor checked to learn whether Docker is there. It asks
//     Docker itself (Runner.askMonitor), with the timeout of the monitor, and such a question
//     changes nothing: no status, no retry, no uptime, and not what the next check finds. A
//     monitor is checked when its check is due, and one time more in two cases: when Docker
//     answers the watch about a monitor whose latest check had no answer, and when the watch
//     got no answer about a monitor for so long that it would alert alone (R3). So what Docker
//     says about a container is used once per interval, however often the watch asks.
//
// It has no clock and no lock.
type dockerWatch struct {
	looks  map[int64]*look // every active docker monitor
	silent time.Time       // since when nothing got an answer, zero while Docker answers
	last   time.Time       // when Docker last answered about a container of any monitor
	tokens uint64          // the latest look.ask
	listed bool            // the latest question whether Docker is there got an answer
	down   bool            // no monitor can be checked now: confirmed, and not disproved since
	deaf   bool            // while down: Docker is there, but answers no check
	open   bool            // the outage is not over: since it began, Docker was not steady yet
	since  time.Time       // while open: when the outage began
	up     time.Time       // while open: since when Docker answers without a break, else zero
}

// look is what the checks of one monitor, and the questions of the watch about it, learned.
type look struct {
	busy     bool      // a check is running
	began    time.Time // while busy: since when
	ask      uint64    // the watch is asking about it: the token of that question, else 0
	asked    time.Time // while ask is not 0: since when
	at       time.Time // when the latest check or question ended
	answered time.Time // when the latest answer came, zero if none did yet
	missing  time.Time // when the first check without an answer since then ended, else zero
	misses   int       // how many there were
	alerted  bool      // the monitor has its own alert, so nobody waits for it any more
	// unchecked is when the first check without an answer ended, since the latest check with
	// one. Questions do not count: when one of them is answered, the monitor is checked.
	unchecked time.Time
	quiet     bool // a maintenance window covers the monitor, or did since its latest check
}

func (l *look) waits() bool { return !l.missing.IsZero() && !l.alerted }

// dockerNews is what to tell the channels. At most one time is set.
type dockerNews struct {
	down, up time.Time
	listed   bool // with down: Docker still answers the container list
}

// look returns what is known of monitor id, which is active.
func (w *dockerWatch) look(id int64) *look {
	if w.looks == nil {
		w.looks = map[int64]*look{}
	}
	if w.looks[id] == nil {
		w.looks[id] = &look{}
	}
	return w.looks[id]
}

// asking is a question that the watch wants asked about the containers of a monitor.
type asking struct {
	id    int64
	token uint64
}

// begins takes that a check of monitor id starts. It will say more than a question that is
// still out, so the answer to that one is not used.
func (w *dockerWatch) begins(id int64, now time.Time) {
	l := w.look(id)
	l.busy, l.began, l.ask = true, now, 0
}

// told takes that question a has its answer. It is false if nobody waits for it any more: the
// monitor was checked, paused, edited or deleted meanwhile.
func (w *dockerWatch) told(a asking) bool {
	l := w.looks[a.id]
	if l == nil || l.ask != a.token {
		return false
	}
	l.ask = 0
	return true
}

// forget drops a monitor that is no longer checked. An outage stays open without monitors: the
// question whether Docker is there ends it, since no check can.
func (w *dockerWatch) forget(id int64) {
	delete(w.looks, id)
	if len(w.looks) == 0 {
		w.deaf = false
	}
}

// covered takes whether a maintenance window covers monitor id. The first check after a window
// says that it is over.
func (w *dockerWatch) covered(id int64, on bool) {
	l := w.looks[id]
	if l == nil || l.quiet == on {
		return
	}
	l.quiet = on
	if !on {
		l.missing, l.misses, l.alerted = time.Time{}, 0, false
	}
}

// affected are the monitors for whose sake an outage is told: those that got no answer. One that
// was added in the outage is not among them before its first check or question ended.
func (w *dockerWatch) affected() (ids []int64) {
	for id, l := range w.looks {
		if !l.quiet && !l.missing.IsZero() {
			ids = append(ids, id)
		}
	}
	return ids
}

// answered takes a check of monitor id that got an answer, or with ask a question about it.
// unchecked means that the latest check of the monitor had none.
func (w *dockerWatch) answered(id int64, now time.Time, ask bool) (news dockerNews, unchecked bool) {
	l := w.look(id)
	unchecked = !l.unchecked.IsZero()
	*l = look{at: now, answered: now, quiet: l.quiet}
	w.deaf, w.last = false, now
	return w.heard(now), unchecked
}

// dropped takes a check of monitor id whose result nobody uses.
func (w *dockerWatch) dropped(id int64) {
	if l := w.looks[id]; l != nil {
		l.busy = false
	}
}

// heard takes any answer (R2).
func (w *dockerWatch) heard(now time.Time) dockerNews {
	w.silent = time.Time{}
	if w.deaf { // it answers the list, as before
		return dockerNews{}
	}
	if w.down {
		w.down = false
		for _, l := range w.looks { // Docker was the reason up to now, so only what comes next counts
			if l.waits() {
				l.missing, l.misses = now, 0
			}
		}
	}
	if !w.open {
		return dockerNews{}
	}
	if w.up.IsZero() {
		w.up = now
	}
	if now.Sub(w.up) < dockerSteady || len(w.waiting()) > 0 || len(w.looks) > 0 && w.latest().answered.IsZero() {
		return dockerNews{}
	}
	// A check or a question that began in those dockerSteady and is still on its way may end
	// without an answer: then Docker was not steady.
	steady := w.up.Add(dockerSteady)
	for _, l := range w.looks {
		if l.busy && l.began.Before(steady) || l.ask != 0 && l.asked.Before(steady) {
			return dockerNews{}
		}
	}
	news := dockerNews{up: w.up}
	w.open, w.since, w.up = false, time.Time{}, time.Time{}
	return news
}

// missed takes a check of monitor id, or a question about it, that got no answer. partly means
// that Docker did answer about other containers of the same monitor. ask means a question.
// alone means that the monitor has to alert, and after a question that it would have to if this
// were a check.
func (w *dockerWatch) missed(id int64, partly bool, now time.Time, ask bool) (news dockerNews, alone bool) {
	l := w.look(id)
	first := l.missing.IsZero()
	l.at = now
	l.misses++
	if first {
		l.missing = now
	}
	if !ask {
		l.busy = false
		if l.unchecked.IsZero() {
			l.unchecked = now
		}
	}
	if partly { // an answer (R2), also from a monitor that has its own alert
		w.deaf, w.last = false, now
		w.heard(now)
	}
	if l.alerted {
		return dockerNews{}, false
	}
	if !partly {
		w.up = time.Time{}
		if w.silent.IsZero() {
			w.silent = now
		}
	}
	long := l.misses >= dockerMisses && now.Sub(l.missing) >= dockerBlind
	switch all := !partly && w.nobodyAnswered(); {
	case w.down:
	case all && now.Sub(w.silent) >= dockerConfirm:
		w.lost(w.silent, false)
	case all && long:
		w.lost(l.missing, w.listed)
	case long && (partly || w.othersAnswer(l)):
		// A question decides nothing about the monitor: its check does, which is made now.
		l.alerted = !ask
		return dockerNews{}, true
	}
	return w.repeat(), false
}

func (w *dockerWatch) lost(since time.Time, deaf bool) {
	if !w.open {
		w.open, w.since = true, since
	}
	w.down, w.deaf = true, deaf
}

// repeat is the news while Docker is unreachable. Whoever tells the channels knows which have
// heard it: this is for one that is new, or was told of another outage too recently.
func (w *dockerWatch) repeat() dockerNews {
	if !w.down {
		return dockerNews{}
	}
	return dockerNews{down: w.since, listed: w.deaf}
}

// latest is the monitor that got the latest answer, or, before the first one, any.
func (w *dockerWatch) latest() *look {
	id := w.pick(func(*look) bool { return true }, func(l *look) time.Time { return l.answered }, -1)
	if id == 0 {
		return &look{}
	}
	return w.looks[id]
}

// nobodyAnswered reports whether no monitor can be checked (R5): every one got no answer, to a
// check or to a question that ended after the latest answer about any container, be it one of
// several of a monitor. One that
// lacks nothing, also one whose check or question is on its way, means that it is not known yet.
func (w *dockerWatch) nobodyAnswered() bool {
	for _, l := range w.looks {
		if l.missing.IsZero() || !l.at.After(w.last) {
			return false
		}
	}
	return true
}

// othersAnswer reports whether Docker surely answers about other containers while it does not
// answer l.
func (w *dockerWatch) othersAnswer(l *look) bool {
	return w.last.Sub(l.missing) >= longestCheck
}

// waiting are the monitors that wait for an answer.
func (w *dockerWatch) waiting() (ids []int64) {
	for id, l := range w.looks {
		if l.waits() {
			ids = append(ids, id)
		}
	}
	return ids
}

// pick returns the monitor with the earliest (sign 1) or latest (sign -1) time, 0 if none is fit.
func (w *dockerWatch) pick(fit func(*look) bool, key func(*look) time.Time, sign int) (best int64) {
	for _, id := range slices.Sorted(maps.Keys(w.looks)) {
		if l := w.looks[id]; fit(l) && (best == 0 || sign*key(l).Compare(key(w.looks[best])) < 0) {
			best = id
		}
	}
	return best
}

// asked takes the answer to the question whether Docker is there. ask are the questions to ask
// Docker now, each about the containers of a monitor. idle means that there is nothing left to ask for.
//
// Silence here is only a hint, because a proxy may block the question and nothing else: it takes
// checks to make an outage of it.
func (w *dockerWatch) asked(ok bool, now time.Time) (news dockerNews, ask []asking, idle bool) {
	var about []int64
	w.listed = ok
	if ok {
		news = w.heard(now)
	}
	if w.down {
		news = w.repeat()
	}
	// No check can say that Docker is away again: there is no monitor, or only monitors with
	// their own alert, whose checks do not count.
	if !ok && !slices.ContainsFunc(slices.Collect(maps.Values(w.looks)), func(l *look) bool { return !l.alerted }) {
		w.up = time.Time{}
	}
	waiting := w.waiting()
	if len(waiting) == 0 && !w.open {
		w.silent = time.Time{}
		return news, nil, true
	}
	oldest := w.pick((*look).waits, func(l *look) time.Time { return l.at }, 1)
	// others are monitors that lack nothing, to ask whether Docker answers about them: one
	// while one monitor waits, all as soon as that one got no answer either.
	var others []int64
	switch {
	case len(waiting) == 0:
		if !ok || w.down || w.latest().answered.IsZero() {
			others = w.others(1)
		}
	case w.down: // now and then, in case that Docker is back but too slow for the question
		if now.Sub(w.looks[oldest].at) >= longestCheck {
			about = []int64{oldest}
		}
	default:
		// About every monitor that waits, every time: an answer to any of them ends its
		// silence (R2), so that it alerts alone only when Docker really gave none (R3).
		about = waiting
		unsure := slices.ContainsFunc(waiting, func(id int64) bool {
			return now.Sub(w.looks[id].missing) >= longestCheck && !w.othersAnswer(w.looks[id])
		})
		if unsure || !w.silent.IsZero() {
			others = w.others(1)
			if len(waiting) > 1 {
				others = w.others(len(w.looks))
			}
		}
	}
	about = append(about, others...)
	out := 0
	for _, l := range w.looks {
		if l.ask != 0 {
			out++
		}
	}
	about = slices.DeleteFunc(about, func(id int64) bool {
		l := w.looks[id]
		return id == 0 || l.busy || l.ask != 0 || now.Sub(l.at) < time.Second // the same moment
	})
	// If there are too many, those that lack nothing first, then those that have waited longest.
	slices.SortFunc(about, func(a, b int64) int {
		return cmp.Or(cmp.Compare(b2i(w.looks[a].waits()), b2i(w.looks[b].waits())), w.looks[a].at.Compare(w.looks[b].at), cmp.Compare(a, b))
	})
	about = about[:max(0, min(len(about), dockerAsks-out))]
	slices.SortFunc(about, cmp.Compare[int64])
	for _, id := range about {
		w.tokens++
		w.looks[id].ask, w.looks[id].asked = w.tokens, now
		ask = append(ask, asking{id, w.tokens})
	}
	return news, ask, false
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// others are up to n monitors that lack no answer and are neither being checked nor asked about,
// the one that got the latest answer first: its next one says most about Docker.
func (w *dockerWatch) others(n int) (ids []int64) {
	for _, id := range slices.Sorted(maps.Keys(w.looks)) {
		if l := w.looks[id]; l.missing.IsZero() && !l.busy && l.ask == 0 {
			ids = append(ids, id)
		}
	}
	slices.SortStableFunc(ids, func(a, b int64) int { return w.looks[b].answered.Compare(w.looks[a].answered) })
	return ids[:min(n, len(ids))]
}
