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
//     meanwhile, and a request about this one that began after that answer got none, else of
//     Docker, for all. The alert of Docker comes sooner, once every monitor
//     was asked in vain dockerConfirm or more after the silence began (R5): it says nothing
//     about a container. The silence begins when a monitor that lacked nothing gets no answer.
//     An answer to a question of the watch about the monitor is an answer too (R2), also while
//     a check of it is under way: while Docker gives those, the monitor does not alert,
//     although its checks may go without one.
//   - R4: nothing has to be restarted. Once Docker behaves, every monitor shows what a new
//     process would show, after its interval and timeout plus the times above.
//   - R5: an outage is alerted only when no monitor can be checked: every one of them was
//     checked or asked about since the latest answer about any container, and got none, also
//     not about one of several containers. While a check or a question of a monitor that lacks
//     nothing is on its way, it is no outage, and a monitor that is new or resumed is told of
//     one only when it got no answer itself. So when one monitor gets no answer the watch asks
//     about one that lacks nothing, and when that fails too, about all the others at once, also
//     those with their own alert. An answer ends the claim. So all docker monitors are affected, and their
//     channels are the ones to tell. The outage is over when Docker answered every check and
//     every question that began within dockerSteady.
//   - R6: a monitor in a maintenance window is evidence like any other, but nobody is told for
//     its sake: not about it alone, and not on its channels about Docker. What it missed in the
//     window does not count after it. Its channels hear of an outage that goes on from its first
//     check after the window.
//   - R7: the watch never has a monitor checked to learn whether Docker is there. It asks
//     Docker itself (Runner.askMonitor), with the timeout of the monitor, and such a question
//     uses up no retry and no uptime, and changes not what the next check finds. Its answer
//     changes no status; going without one for so long that the monitor alerts alone (R3) is
//     that alert, without a further check. A monitor is checked when its check is due, and one
//     time more in one case: when Docker answers the watch about a monitor whose latest check
//     had no answer, or that alerted alone. For that the watch goes on asking about a monitor
//     with its own alert, every longestCheck. So what Docker says about a container is used once per interval, however
//     often the watch asks.
//
// It has no clock and no lock.
type dockerWatch struct {
	looks  map[int64]*look // every active docker monitor
	silent time.Time       // when a monitor that lacked nothing got no answer, zero since any answer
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
	from     time.Time // when it began
	knew     time.Time // while busy: Docker's latest answer about any container when the check began
	known    time.Time // while ask is not 0: the same for the question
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

// begins takes that a check of monitor id starts. A question that is still out stays: its
// answer is an answer too (R2).
func (w *dockerWatch) begins(id int64, now time.Time) {
	l := w.look(id)
	l.busy, l.began, l.knew = true, now, w.last
}

// told takes that question a has its result. It is false if nobody waits for it any more: the
// monitor was paused, edited or deleted meanwhile, or the watch asked about it anew.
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
func (w *dockerWatch) forget(id int64) { delete(w.looks, id) }

// uncounted takes that the maintenance window of monitor id is over: what it missed in the
// window does not count after it (R6), also not at a question that ends before its next check.
func (w *dockerWatch) uncounted(id int64) {
	if l := w.looks[id]; l != nil {
		l.missing, l.misses, l.alerted = time.Time{}, 0, false
	}
}

// covered takes whether a maintenance window covers monitor id. The first check after a window
// says that it is over; what the monitor missed in it is gone since the window ended, see
// uncounted.
func (w *dockerWatch) covered(id int64, on bool) {
	if l := w.looks[id]; l != nil {
		l.quiet = on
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

// answered takes a check of monitor id that got an answer, or with ask a question about it. at
// is when the answer came, which is before now, when the check ended, if it waited for another
// container; gap means that it did so in vain. unchecked means that the latest check of the
// monitor had no answer, and that none is under way.
func (w *dockerWatch) answered(id int64, at, now time.Time, gap, ask bool) (news dockerNews, unchecked bool) {
	l := w.look(id)
	unchecked = !l.unchecked.IsZero()
	next := look{at: now, answered: at, quiet: l.quiet}
	if !ask { // a question that is out stays: what comes of it counts too
		next.ask, next.asked, next.known = l.ask, l.asked, l.known
	}
	if ask && l.busy { // the check that is under way says the rest
		next.busy, next.began, next.knew, next.unchecked, unchecked = true, l.began, l.knew, l.unchecked, false
	}
	*l = next
	if at.After(w.last) {
		w.last = at
	}
	if gap {
		// The answer counted when it came, see any. Since then a request about a container
		// got none: that is a break in Docker's answers, and no answer of this moment.
		w.up = time.Time{}
		return w.repeat(), unchecked
	}
	w.deaf = false
	return w.heard(now), unchecked
}

// dropped takes a check of monitor id whose result nobody uses.
func (w *dockerWatch) dropped(id int64) {
	if l := w.looks[id]; l != nil {
		l.busy = false
	}
}

// any takes an answer about a container of which nothing else is known yet, or ever: of a
// check or a question that is still under way for other containers, or whose result is not used.
func (w *dockerWatch) any(now time.Time) dockerNews {
	w.deaf, w.last = false, now
	return w.heard(now)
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
	// A monitor with its own alert may never get an answer: nobody waits for it.
	unheard := w.latest().answered.IsZero() && slices.ContainsFunc(slices.Collect(maps.Values(w.looks)), func(l *look) bool { return !l.alerted })
	if now.Sub(w.up) < dockerSteady || len(w.waiting()) > 0 || unheard {
		return dockerNews{}
	}
	// A check or a question that began in those dockerSteady and is still on its way may end
	// without an answer: then Docker was not steady.
	steady := w.up.Add(dockerSteady)
	for _, l := range w.looks {
		if l.alerted { // nobody waits for it
			continue
		}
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
// alone means that the monitor has to alert. A question says so only while no check of the
// monitor is under way: else that check does.
func (w *dockerWatch) missed(id int64, partly bool, now time.Time, ask bool) (news dockerNews, alone bool) {
	l := w.look(id)
	if ask && !l.asked.IsZero() && !l.asked.After(l.answered) {
		// Docker answered about the monitor after this question began, so it says nothing
		// about the monitor. It is a break in Docker's answers all the same.
		w.up = time.Time{}
		return w.repeat(), false
	}
	first := l.missing.IsZero()
	// seen is Docker's latest answer about any container that this request began after.
	seen := l.knew
	l.at, l.from = now, l.began
	if ask {
		l.from, seen = l.asked, l.known
	}
	if l.from.IsZero() || l.from.After(now) {
		l.from, seen = now, w.last
	}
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
	// With partly, Docker answered about another container of the monitor (R2). That counted
	// when it came, see any, which may be a timeout ago: it is no answer of this moment.
	if l.alerted {
		return w.repeat(), false
	}
	w.up = time.Time{}
	if !partly {
		// The silence begins when a monitor that lacked nothing gets no answer. One that
		// waited already says nothing new, Docker may have answered another a moment ago,
		// unless its request began after Docker's latest answer about any container.
		if w.silent.IsZero() && (first || l.from.After(w.last)) {
			w.silent = now
		}
	}
	long := l.misses >= dockerMisses && now.Sub(l.missing) >= dockerBlind
	switch all := !partly && w.nobodyAnswered(); {
	case w.down:
	case all && !w.silent.IsZero() && w.allSince(w.silent.Add(dockerConfirm)):
		w.lost(w.silent, false)
	case long && (partly || w.othersAnswer(l, seen, now)):
		// Before the next case: Docker answered about another container since this monitor
		// got no answer, so what the others missed lately may be a short break.
		if ask && l.busy { // the check that is under way says it
			break
		}
		l.alerted = true
		if l.unchecked.IsZero() { // so that the monitor is checked when Docker answers about it
			l.unchecked = now
		}
		return news, true
	case all && long:
		w.lost(l.missing, w.listed)
	}
	if news != (dockerNews{}) {
		return news, false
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
// check or to a question that began after the latest answer about any container, be it one of
// several of a monitor. A request that began before that answer says nothing about the time
// after it. One that lacks nothing, also one whose check or question is on its way, means that
// it is not known yet.
func (w *dockerWatch) nobodyAnswered() bool {
	for _, l := range w.looks {
		if l.missing.IsZero() || !l.from.After(w.last) {
			return false
		}
	}
	return true
}

// allSince reports whether the latest check or question of every monitor began at t or later.
// With nobodyAnswered, that the silence is that old for each of them: a request that began
// sooner does not confirm it, however long it went on, Docker may be back since.
func (w *dockerWatch) allSince(t time.Time) bool {
	for _, l := range w.looks {
		if l.from.Before(t) {
			return false
		}
	}
	return true
}

// othersAnswer reports whether Docker surely answers about other containers while it does not
// answer l: it did after every request that began before l got no answer has ended, which is
// seen, and then a request about l that began after that answer got none. And it did not long
// ago, since the watch asks about another container at every turn. An answer that comes while
// the request about l is on its way does not say so: Docker may be back only since.
func (w *dockerWatch) othersAnswer(l *look, seen, now time.Time) bool {
	return seen.Sub(l.missing) >= longestCheck && now.Sub(w.last) < longestCheck+2*dockerAsk
}

// alerted are the monitors that have their own alert.
func (w *dockerWatch) alerted() (ids []int64) {
	for id, l := range w.looks {
		if l.alerted {
			ids = append(ids, id)
		}
	}
	return ids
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
		// With only monitors left that have their own alert, no check can end the outage:
		// the list does, also when it was the list alone that answered before.
		if !slices.ContainsFunc(slices.Collect(maps.Values(w.looks)), func(l *look) bool { return !l.alerted }) {
			w.deaf = false
		}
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
	waiting, alerted := w.waiting(), w.alerted()
	if len(waiting) == 0 && len(alerted) == 0 && !w.open {
		w.silent = time.Time{}
		return news, nil, true
	}
	// A monitor with its own alert is asked about now and then, so that it is checked as soon
	// as Docker answers about it, and not only after its interval.
	for _, id := range alerted {
		if now.Sub(w.looks[id].at) >= longestCheck {
			about = append(about, id)
		}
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
			about = append(about, oldest)
		}
	default:
		// About every monitor that waits, every time: an answer to any of them ends its
		// silence (R2), so that it alerts alone only when Docker really gave none (R3).
		about = append(about, waiting...)
		// And about one that lacks nothing, so that it is known at every turn whether Docker
		// answers about another container. About all as soon as two wait, also those with
		// their own alert: an outage takes that every monitor was asked in vain, and their
		// checks may be far apart.
		others = w.others(1)
		if len(waiting) > 1 {
			others = append(w.others(len(w.looks)), w.alerted()...)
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
	// If there are too many, in turns: first those that were checked or asked about longest
	// ago. So nobody is left out, whether it waits for an answer or lacks none.
	slices.Sort(about)
	about = slices.Compact(about)
	slices.SortFunc(about, func(a, b int64) int {
		return cmp.Or(w.looks[a].at.Compare(w.looks[b].at), cmp.Compare(a, b))
	})
	about = about[:max(0, min(len(about), dockerAsks-out))]
	slices.SortFunc(about, cmp.Compare[int64])
	for _, id := range about {
		w.tokens++
		w.looks[id].ask, w.looks[id].asked, w.looks[id].known = w.tokens, now, w.last
		ask = append(ask, asking{id, w.tokens})
	}
	return news, ask, false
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
