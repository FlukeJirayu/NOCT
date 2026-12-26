package runner

import (
	"slices"
	"testing"
	"time"
)

func at(s int) time.Time { return time.Unix(int64(1000+s), 0) }

// An outage is not over while a monitor has not got an answer yet, however long the others have:
// its check may hang for its whole timeout.
func TestDockerWatchWaitsForAll(t *testing.T) {
	var w dockerWatch
	w.missed(1, false, at(0), false)
	w.missed(2, false, at(5), false)
	if news, _ := w.missed(1, false, at(20), false); news != (dockerNews{}) {
		t.Fatalf("after 20 s of silence: %v, but what monitor 2 missed is 15 s old: Docker may be back", news)
	}
	if news, _ := w.missed(2, false, at(21), false); !news.down.Equal(at(0)) {
		t.Fatalf("after 20 s of silence for both: %v, want an outage since the first", news)
	}
	for s := 30; s <= 140; s += 10 {
		if news, _ := w.answered(1, at(s), at(s), false, false); news != (dockerNews{}) {
			t.Fatalf("after %d s: %v, but monitor 2 has no answer yet", s, news)
		}
	}
	if news, _ := w.answered(2, at(141), at(141), false, false); !news.up.Equal(at(30)) {
		t.Errorf("all answer: %v, want back since the first answer", news)
	}
}

// A monitor that alone gets no answer alerts after two minutes, and not before.
func TestDockerWatchAlone(t *testing.T) {
	for _, tc := range []struct {
		checks []int // when they end
		want   bool
	}{
		{[]int{0, 60, 119}, false},
		{[]int{0, 60, 120}, true},
		{[]int{0, 200}, false}, // two checks are too few
	} {
		var w dockerWatch
		alone := false
		for _, s := range tc.checks {
			w.answered(2, at(s), at(s), false, false)
			_, alone = w.missed(1, false, at(s), false)
		}
		if alone != tc.want {
			t.Errorf("no answer at %v: alone %v, want %v", tc.checks, alone, tc.want)
		}
	}
	// The other one may have been answered before Docker went away for both.
	var w dockerWatch
	w.answered(2, at(-1), at(-1), false, false)
	for _, s := range []int{0, 60, 120} {
		if _, alone := w.missed(1, false, at(s), false); alone {
			t.Errorf("alone after %d s, but the other was not asked again", s)
		}
	}
	if _, ask, _ := w.asked(true, at(130)); len(ask) != 2 {
		t.Errorf("asks about %v, want both", ask)
	}
	// A monitor that is gone has no say.
	w = dockerWatch{}
	w.answered(2, at(0), at(0), false, false)
	w.forget(2)
	w.missed(1, false, at(1), false)
	if news, _ := w.missed(1, false, at(21), false); news.down.IsZero() {
		t.Error("the only monitor left gets no answer for 20 s, want an outage")
	}
}

func TestDockerWatchLimits(t *testing.T) {
	outage := func() (w dockerWatch) {
		w.answered(2, at(-1), at(-1), false, false)
		for _, s := range []int{0, 20, 60, 120} {
			w.missed(1, false, at(s), false)
			w.missed(2, false, at(s), false)
		}
		return w
	}
	w := outage()
	w.answered(1, at(130), at(130), false, false)
	w.answered(2, at(130), at(130), false, false)
	if news, _, _ := w.asked(true, at(219)); !news.up.IsZero() {
		t.Error("back after 89 s of answers, want 90")
	}
	if news, _, _ := w.asked(true, at(220)); news.up.IsZero() {
		t.Error("not back after 90 s of answers")
	}

	// During the outage Docker was the reason, so a monitor is not alone right after it.
	w = outage()
	w.answered(2, at(130), at(130), false, false)
	if _, alone := w.missed(1, false, at(131), false); alone {
		t.Error("alone a second after the outage")
	}

	// After a restart the list alone does not end it, however long a check takes.
	w = dockerWatch{open: true, since: at(-600)}
	w.look(1)
	w.asked(true, at(0))
	if news, _, _ := w.asked(true, at(100)); news != (dockerNews{}) {
		t.Errorf("%v, but no check got an answer yet", news)
	}

	// One monitor is no proof that Docker answers none, while there is another to ask.
	w = dockerWatch{}
	w.look(2)
	for _, s := range []int{0, 60, 120, 180} {
		if news, alone := w.missed(1, false, at(s), false); news != (dockerNews{}) || alone {
			t.Errorf("after %d s: %v, alone %v, but nobody asked about the other", s, news, alone)
		}
	}
	ask := func(w *dockerWatch, s int) []asking { _, a, _ := w.asked(false, at(s)); return a }
	first := ask(&w, 190)
	if len(first) != 2 {
		t.Fatalf("asks about %v, want both", first)
	}

	// A question that is out is not asked again, and its answer counts once.
	if again := ask(&w, 200); len(again) != 0 {
		t.Errorf("asks about %v while both questions are out", again)
	}
	if ok := w.told(first[0]); !ok {
		t.Error("the answer to a question that is out is not taken")
	}
	if ok := w.told(first[0]); ok {
		t.Error("the same answer is taken twice")
	}
	// Also when a check of the monitor began since: an answer is an answer (R2).
	w.begins(first[1].id, at(0))
	if ok := w.told(first[1]); !ok {
		t.Error("the answer to a question is not taken because a check of the monitor began since")
	}
	// And a monitor that was paused and resumed is another one.
	w = dockerWatch{}
	w.look(2)
	w.missed(1, false, at(0), false)
	next := ask(&w, 10)
	if len(next) != 2 {
		t.Fatalf("asks about %v, want both", next)
	}
	w.forget(1)
	w.look(1)
	for _, a := range next {
		if ok := w.told(a); ok != (a.id != 1) {
			t.Errorf("the answer about monitor %d is taken: %v", a.id, ok)
		}
	}

	// No more questions wait for Docker at a time than dockerAsks, and the oldest go first.
	w = dockerWatch{}
	for id := int64(1); id <= dockerAsks+20; id++ {
		w.missed(id, false, at(int(id)), false)
	}
	there := func(w *dockerWatch, s int) []asking { _, a, _ := w.asked(true, at(s)); return a }
	got := there(&w, 500)
	if len(got) != dockerAsks || got[0].id != 1 || got[len(got)-1].id != dockerAsks {
		t.Errorf("%d questions, from %v, want the %d oldest", len(got), got[0], dockerAsks)
	}
	if more := there(&w, 510); len(more) != 0 {
		t.Errorf("%d more questions while %d are out", len(more), dockerAsks)
	}
	w.told(got[0])
	w.missed(got[0].id, false, at(511), false)
	if more := there(&w, 520); len(more) != 1 {
		t.Errorf("%d more questions after one came back, want 1", len(more))
	}
}

// The monitor that got the latest answer is being checked, and the check takes long. However
// many others get no answer meanwhile, it is no outage before that check ends without one.
func TestDockerWatchWaitsForTheLatest(t *testing.T) {
	var w dockerWatch
	for id := int64(1); id <= 4; id++ {
		w.answered(id, at(int(id)-40), at(int(id)-40), false, false)
	}
	w.missed(1, false, at(-20), false)
	w.begins(4, at(0))
	asked := map[int64]bool{}
	for s := 10; s <= 60; s += 10 {
		_, ask, _ := w.asked(false, at(s))
		for _, a := range ask {
			asked[a.id] = true
			if !w.told(a) {
				t.Fatalf("after %d s: the answer about monitor %d is not taken", s, a.id)
			}
			if news, _ := w.missed(a.id, false, at(s+5), true); news != (dockerNews{}) {
				t.Fatalf("after %d s: %+v, but the check of the monitor that got the latest answer is not over", s+5, news)
			}
		}
	}
	if !asked[1] || !asked[2] || !asked[3] || asked[4] {
		t.Errorf("asked about %v, want all but the one that is being checked", asked)
	}
	if news, _ := w.missed(4, false, at(70), false); !news.down.Equal(at(-20)) {
		t.Errorf("%+v, want an outage since the first check without an answer", news)
	}
}

// silentWatch is a watch of n monitors that all got an answer, the one with the highest id last,
// and whose monitor 1 then got none at 0 s.
func silentWatch(n int64) (w dockerWatch) {
	for id := int64(1); id <= n; id++ {
		w.answered(id, at(int(id)-20), at(int(id)-20), false, false)
	}
	w.missed(1, false, at(0), false)
	return w
}

// tick asks the watch at s seconds, with a list that does not answer, and returns the monitors
// that it wants to ask about. The questions get no answer 5 s later, except about those in
// answered.
func tick(t *testing.T, w *dockerWatch, s int, answered ...int64) (ids []int64, news dockerNews) {
	t.Helper()
	news, ask, _ := w.asked(false, at(s))
	for _, a := range ask {
		ids = append(ids, a.id)
		if !w.told(a) {
			t.Fatalf("after %d s: the answer about monitor %d is not taken", s, a.id)
		}
		if slices.Contains(answered, a.id) {
			w.answered(a.id, at(s+5), at(s+5), false, true)
		} else {
			w.missed(a.id, false, at(s+5), true)
		}
	}
	return ids, news
}

// The watch picks another monitor to ask about at every turn, also while the question about the
// one before is still out: a Docker that hangs is found in seconds, not in timeouts.
func TestDockerWatchAsksSideBySide(t *testing.T) {
	w := silentWatch(5)
	_, first, _ := w.asked(false, at(10))
	_, second, _ := w.asked(false, at(20))
	if len(first) != 2 || len(second) != 1 || first[1].id != 5 || second[0].id != 4 {
		t.Errorf("asks %v, then %v, want about 1 and 5, the latest to answer, then about 4", first, second)
	}
}

// R5: it is an outage only when every monitor was asked in vain. Then the watch goes on asking,
// and one answer ends the claim.
func TestDockerWatchOutageEndsWithAnAnswer(t *testing.T) {
	w := silentWatch(6)
	var news dockerNews
	asked := map[int64]bool{1: true}
	for s := 10; news.down.IsZero(); s += 10 {
		if s > 60 {
			t.Fatal("no outage after a minute in which no question was answered")
		}
		if len(asked) < 6 && w.down {
			t.Fatalf("after %d s it is an outage, but the watch asked only about %v", s, asked)
		}
		var ids []int64
		ids, news = tick(t, &w, s)
		for _, id := range ids {
			asked[id] = true
		}
	}
	if len(asked) != 6 {
		t.Fatalf("it is an outage, but the watch asked only about %v", asked)
	}
	var again []int64
	for s := 100; len(again) == 0; s += 10 {
		if s > 200 {
			t.Fatal("in the outage the watch asks about no monitor any more")
		}
		again, _ = tick(t, &w, s, 1, 2, 3, 4, 5, 6)
	}
	if _, news = tick(t, &w, 300); !news.down.IsZero() || w.down {
		t.Errorf("%+v after Docker answered about monitor %v, want no outage any more", news, again)
	}
}

// R5: while a question about a monitor that lacks nothing is on its way, it is no outage, however
// many others got no answer and however long ago. It is one when that question fails too.
func TestDockerWatchWaitsForEveryQuestion(t *testing.T) {
	w := silentWatch(4)
	var slow asking
	for s := 20; s <= 50; s += 10 { // what is asked sooner does not count, see allSince
		_, ask, _ := w.asked(false, at(s))
		for _, a := range ask {
			if a.id == 4 {
				slow = a
				continue // its answer takes long
			}
			if !w.told(a) {
				t.Fatalf("the answer about monitor %d is not taken", a.id)
			}
			if news, _ := w.missed(a.id, false, at(s+5), true); news != (dockerNews{}) {
				t.Fatalf("after %d s: %+v, but the question about monitor 4 is still out", s+5, news)
			}
		}
	}
	if slow.id == 0 {
		t.Fatal("the watch never asked about monitor 4")
	}
	other := w
	other.looks = map[int64]*look{}
	for id, l := range w.looks {
		other.looks[id] = new(*l)
	}
	if !other.told(slow) {
		t.Fatal("the answer about monitor 4 is not taken")
	}
	if news, _ := other.missed(4, false, at(60), true); news.down.IsZero() {
		t.Error("no outage although every monitor was asked in vain")
	}
	w.told(slow)
	if news, _ := w.answered(4, at(60), at(60), false, true); news != (dockerNews{}) || w.down {
		t.Errorf("%+v after Docker answered about monitor 4", news)
	}
}

// The outage is over when Docker answered for dockerSteady, and every check and question that
// began in that time has ended: one of them that hangs is a break.
func TestDockerWatchSteadyNeedsEveryAnswer(t *testing.T) {
	outage := func() (w dockerWatch) {
		w = silentWatch(2)
		for s := 10; !w.down; s += 10 {
			if s > 60 {
				t.Fatal("no outage")
			}
			tick(t, &w, s)
		}
		return w
	}
	// A check that began after 35 s of answers hangs for a minute.
	w := outage()
	w.answered(1, at(100), at(100), false, false)
	w.answered(2, at(101), at(101), false, false)
	w.begins(2, at(135))
	for s := 110; s <= 190; s += 10 {
		if news, _, _ := w.asked(true, at(s)); !news.up.IsZero() {
			t.Fatalf("after %d s: back, while a check that began 35 s after the first answer is still out", s)
		}
	}
	w.missed(2, false, at(195), false)
	if news, _, _ := w.asked(true, at(200)); !news.up.IsZero() || !w.open {
		t.Errorf("back at 200 s, 5 s after a check got no answer")
	}
	// The same check gets its answer: back, since the first answer.
	w = outage()
	w.answered(1, at(100), at(100), false, false)
	w.answered(2, at(101), at(101), false, false)
	w.begins(2, at(135))
	w.asked(true, at(190))
	if news, _ := w.answered(2, at(195), at(195), false, false); !news.up.Equal(at(100)) {
		t.Errorf("%+v, want back since 100 s", news)
	}
	// A check that began after the 90 s does not hold it up.
	w = outage()
	w.answered(1, at(100), at(100), false, false)
	w.answered(2, at(101), at(101), false, false)
	w.begins(2, at(191))
	if news, _, _ := w.asked(true, at(192)); !news.up.Equal(at(100)) {
		t.Errorf("%+v, want back since 100 s", news)
	}
	// Nor does a question that began after them, nor a check whose result nobody uses.
	w = outage()
	w.answered(1, at(100), at(100), false, false)
	w.answered(2, at(101), at(101), false, false)
	w.begins(2, at(150))
	w.dropped(2)
	if _, ask, _ := w.asked(false, at(191)); len(ask) != 1 {
		t.Fatalf("asks %v when the list goes unanswered, want about one monitor", ask)
	}
	if news, _, _ := w.asked(true, at(192)); !news.up.Equal(at(100)) {
		t.Errorf("%+v, want back since 100 s", news)
	}
}

// A check whose result nobody uses is over: the watch asks about its monitor again.
func TestDockerWatchAsksAfterADroppedCheck(t *testing.T) {
	w := silentWatch(2)
	w.begins(2, at(5))
	if _, ask, _ := w.asked(false, at(10)); len(ask) != 1 || ask[0].id != 1 {
		t.Fatalf("asks %v, want only about monitor 1: monitor 2 is being checked", ask)
	}
	w.dropped(2)
	if _, ask, _ := w.asked(false, at(20)); len(ask) != 1 || ask[0].id != 2 {
		t.Errorf("asks %v, want about monitor 2, whose check was dropped", ask)
	}
}

// With no monitor left whose checks count, a list that does not answer is a break (R2 the
// other way round): else an outage could end after two answers that are far apart.
func TestDockerWatchSteadyWithOnlyAlertedMonitors(t *testing.T) {
	var w dockerWatch
	w.answered(1, at(-300), at(-300), false, false)
	w.answered(2, at(-200), at(-200), false, false)
	for _, s := range []int{-180, -120, -60, 0} { // monitor 1 alerts alone
		w.missed(1, false, at(s), false)
		w.answered(2, at(s+1), at(s+1), false, false)
	}
	if !w.looks[1].alerted {
		t.Fatal("monitor 1 has no alert of its own")
	}
	for s := 10; !w.down; s += 10 { // then Docker is away for all
		if s > 400 {
			t.Fatal("no outage")
		}
		if _, ask, _ := w.asked(false, at(s)); len(ask) > 0 {
			for _, a := range ask {
				w.told(a)
				w.missed(a.id, false, at(s+5), true)
			}
		}
		w.missed(2, false, at(s+6), false)
		w.missed(1, false, at(s+7), false)
	}
	w.forget(2)
	w.asked(true, at(1000))
	w.asked(false, at(1010))
	w.missed(1, false, at(1050), false)
	if news, _, _ := w.asked(true, at(1100)); !news.up.IsZero() {
		t.Errorf("%+v: back after two answers 100 s apart, with silence in between", news)
	}
	for s := 1110; s < 1190; s += 10 {
		w.asked(true, at(s))
	}
	if news, _, _ := w.asked(true, at(1190)); !news.up.Equal(at(1100)) {
		t.Errorf("%+v, want back since 1100 s", news)
	}
}

// What a monitor missed in a window, or while Docker was away for all, does not count when its
// checks go without an answer afterwards (R3, R6).
func TestDockerWatchStartsOverForUncheckedMonitors(t *testing.T) {
	// In a window.
	var w dockerWatch
	w.look(1)
	w.answered(2, at(-1), at(-1), false, false)
	w.covered(1, true)
	for _, s := range []int{0, 60, 120, 180} {
		w.missed(1, false, at(s), false)
		w.answered(1, at(s+10), at(s+10), false, true)
	}
	w.covered(1, false)
	if _, alone := w.missed(1, false, at(240), false); alone {
		t.Error("alone at the first check after the window")
	}
	// In an outage.
	w = dockerWatch{}
	for _, s := range []int{0, 60, 120, 180} {
		w.missed(1, false, at(s), false)
	}
	if !w.down {
		t.Fatal("the only monitor got no answer for 3 minutes, and it is no outage")
	}
	w.answered(1, at(190), at(190), false, true)
	if _, alone := w.missed(1, false, at(191), false); alone {
		t.Error("alone at the first check after the outage")
	}
}

// An outage is not over while there are monitors and none of them got an answer: the container
// list alone does not say that checks work again.
func TestDockerWatchBackNeedsAnAnsweredMonitor(t *testing.T) {
	w := silentWatch(2)
	for s := 10; !w.down; s += 10 {
		if s > 60 {
			t.Fatal("no outage")
		}
		tick(t, &w, s)
	}
	w.forget(1)
	w.forget(2)
	w.asked(true, at(100))
	w.begins(3, at(195)) // a new monitor, whose first check takes long
	for s := 200; s <= 240; s += 10 {
		if news, _, _ := w.asked(true, at(s)); !news.up.IsZero() {
			t.Fatalf("back after %d s, but the only monitor got no answer yet", s)
		}
	}
	if news, _ := w.answered(3, at(245), at(245), false, false); !news.up.Equal(at(100)) {
		t.Errorf("%+v when the monitor got its answer, want back since 100 s", news)
	}
}

// R5: after an answer, what monitors missed before it is no evidence of an outage any more.
// Every one of them has to go without an answer again.
func TestDockerWatchAsksEveryoneAgainAfterAnAnswer(t *testing.T) {
	w := silentWatch(3)
	for s := 10; !w.down; s += 10 {
		if s > 60 {
			t.Fatal("no outage")
		}
		tick(t, &w, s)
	}
	w.answered(3, at(100), at(100), false, true) // Docker is there after all
	if w.down {
		t.Fatal("an outage although Docker answered")
	}
	if news, _ := w.missed(3, false, at(130), false); !news.down.IsZero() {
		t.Fatalf("%+v: an outage again, but nobody asked about monitors 1 and 2 since Docker answered", news)
	}
	for _, l := range w.looks { // the questions that end next began after the answer
		l.asked = at(150)
	}
	w.missed(1, false, at(151), true)
	if news, _ := w.missed(2, false, at(152), true); !news.down.IsZero() {
		t.Fatalf("%+v: an outage again, but what monitor 3 missed is from the beginning of the silence", news)
	}
	if news, _ := w.missed(3, false, at(153), true); news.down.IsZero() {
		t.Error("no outage although every monitor went without an answer again, 20 s into the silence")
	}
}

// The silence begins when a monitor that had its answers gets none. What a monitor misses that
// waited already says nothing new, and what the others missed at the beginning of the silence
// does not confirm it 20 s later: Docker may be back.
func TestDockerWatchSilenceBeginsWithAnAnsweredMonitor(t *testing.T) {
	var w dockerWatch
	for id := int64(1); id <= 3; id++ {
		w.answered(id, at(80), at(80), false, false)
	}
	w.missed(1, false, at(90), false)
	w.look(1).asked = at(92)
	w.answered(2, at(95), at(95), false, true)
	w.missed(1, false, at(100), true) // it waited already, and was asked about before that answer
	w.look(1).asked = time.Time{}
	w.missed(2, false, at(110), false)
	w.missed(3, false, at(110), false)
	for id := int64(1); id <= 3; id++ {
		if news, _ := w.missed(id, false, at(120), true); news != (dockerNews{}) {
			t.Fatalf("%+v at 120 s, but monitors 2 and 3 had their answers until 110 s", news)
		}
	}
	w.missed(1, false, at(130), true)
	w.missed(2, false, at(130), true)
	if news, _ := w.missed(3, false, at(130), true); !news.down.Equal(at(110)) {
		t.Errorf("%+v at 130 s, want an outage since 110 s", news)
	}
}

// One monitor went without an answer for 2 minutes, and the others for a moment: that is no
// outage, the one alerts alone.
func TestDockerWatchLongForOneOnly(t *testing.T) {
	var w dockerWatch
	for id := int64(1); id <= 3; id++ {
		w.answered(id, at(0), at(0), false, false)
	}
	w.missed(1, false, at(10), false)
	w.missed(1, false, at(70), true)
	w.answered(2, at(100), at(100), false, true)
	w.asked(true, at(121)) // the list answers
	w.missed(2, false, at(125), true)
	w.missed(3, false, at(125), true)
	news, alone := w.missed(1, false, at(130), false)
	if news != (dockerNews{}) || !alone {
		t.Errorf("news %+v, alone %v: want monitor 1 alone, the others missed one answer", news, alone)
	}
}

// An outage ends by the list alone when the only monitors left have their own alert: nobody
// waits for an answer about them.
func TestDockerWatchEndsWithOnlyAlertedMonitors(t *testing.T) {
	w := dockerWatch{open: true, since: at(0)}
	l := w.look(1)
	l.missing, l.misses, l.alerted, l.at = at(0), 5, true, at(0)
	var news dockerNews
	for s := 10; s <= 120 && news.up.IsZero(); s += 10 {
		news, _, _ = w.asked(true, at(s))
	}
	if !news.up.Equal(at(10)) {
		t.Errorf("%+v, want back since the list answered", news)
	}
}

// A question does not make a monitor alert while a check of it is under way: that check does.
func TestDockerWatchQuestionDuringCheck(t *testing.T) {
	var w dockerWatch
	w.answered(1, at(-10), at(-10), false, false)
	w.answered(2, at(-10), at(-10), false, false)
	w.missed(1, false, at(0), false)
	w.missed(1, false, at(60), true)
	w.answered(2, at(100), at(100), false, true)
	w.begins(1, at(110))
	if _, alone := w.missed(1, false, at(120), true); alone {
		t.Fatal("a question makes the monitor alert while its check is under way")
	}
	if _, alone := w.missed(1, false, at(125), false); !alone {
		t.Error("the check does not make the monitor alert")
	}
}

// The silence has to last dockerConfirm for every monitor, not a second less: only a question
// that began that long after its beginning counts, however long one from before went on. Docker
// may be back since, and still not answer a request that it has dropped.
func TestDockerWatchConfirmsAfterTwentySeconds(t *testing.T) {
	var w dockerWatch
	w.answered(1, at(80), at(80), false, false)
	w.answered(2, at(80), at(80), false, false)
	w.missed(1, false, at(100), false) // the silence begins
	w.missed(2, false, at(101), false)
	for _, l := range w.looks {
		l.asked = at(119)
	}
	w.missed(1, false, at(170), true)
	if w.missed(2, false, at(170), true); w.down {
		t.Fatal("an outage from questions that began 19 s into the silence")
	}
	for _, l := range w.looks {
		l.asked = at(120)
	}
	w.missed(1, false, at(171), true)
	if w.missed(2, false, at(171), true); !w.down {
		t.Error("no outage from questions that began 20 s into the silence")
	}
}

// A monitor about which a question is out is not known to be without an answer.
func TestDockerWatchWaitsForTheQuestionOfAnother(t *testing.T) {
	var w dockerWatch
	w.answered(1, at(80), at(80), false, false)
	w.answered(2, at(80), at(80), false, false)
	w.missed(1, false, at(100), false)
	for s := 110; s <= 230; s += 10 {
		_, ask, _ := w.asked(false, at(s))
		for _, a := range ask {
			if a.id == 1 && w.told(a) {
				w.missed(1, false, at(s+1), true)
			}
		}
		if w.down {
			t.Fatalf("an outage at %d s, while the question about monitor 2 is out", s)
		}
	}
}

// A monitor alerts alone only if Docker answered about another a minute or more after it got
// none, and lately.
func TestDockerWatchAloneNeedsALateAndFreshAnswer(t *testing.T) {
	for _, c := range []struct {
		name            string
		answer, verdict int
		alone           bool
	}{
		{"an answer 50 s after the first miss", 150, 225, false},
		{"an answer 65 s after it, 60 s ago", 165, 225, true},
		{"an answer 65 s after it, 135 s ago", 165, 300, false},
	} {
		var w dockerWatch
		w.answered(1, at(80), at(80), false, false)
		w.answered(2, at(80), at(80), false, false)
		w.missed(1, false, at(100), false)
		w.missed(1, false, at(120), false)
		w.answered(2, at(c.answer), at(c.answer), false, false)
		w.missed(1, false, at(c.answer+10), false)
		if _, alone := w.missed(1, false, at(c.verdict), false); alone != c.alone || w.down {
			t.Errorf("%s: alone %v and outage %v at %d s, want alone %v and no outage", c.name, alone, w.down, c.verdict, c.alone)
		}
	}
}

// R3: a monitor alerts alone only by a request that began after Docker answered about another
// one. An answer that comes while the request is on its way, be it at the moment when it times
// out, may be Docker's first after a silence for all.
func TestDockerWatchAloneNeedsARequestAfterTheAnswer(t *testing.T) {
	var w dockerWatch
	w.answered(1, at(-10), at(-10), false, false)
	w.answered(2, at(-10), at(-10), false, false)
	w.listed = true
	for s := 0; s <= 100; s += 20 {
		w.begins(1, at(s-10))
		w.missed(1, false, at(s), false)
	}
	w.begins(1, at(110))
	w.any(at(120)) // about monitor 2, for the first time since the silence began
	if _, alone := w.missed(1, false, at(120), false); alone {
		t.Fatal("the monitor alerts alone by a check that began before Docker answered about another")
	}
	w.begins(1, at(130))
	if _, alone := w.missed(1, false, at(140), false); !alone {
		t.Error("the monitor does not alert alone by a check that began after Docker answered about another")
	}
}

// R2: while Docker answered only the container list, an answer about one container ends the
// outage like any other, also when its check goes on for the next container.
func TestDockerWatchAnyAnswerEndsADeafOutage(t *testing.T) {
	w := silentWatch(2)
	w.lost(at(0), true)
	if w.any(at(30)); w.down || w.deaf {
		t.Errorf("down %v, deaf %v after an answer about a container", w.down, w.deaf)
	}
}

// Docker's last answer comes when every monitor is without one already, so none of them is the
// first to miss anything afterwards. The silence then begins with the first request that began
// after that answer and got none, and it is an outage 20 s later, not only after 2 minutes.
func TestDockerWatchSilenceBeginsAnewAfterTheLastAnswer(t *testing.T) {
	var w dockerWatch
	for id := int64(1); id <= 3; id++ {
		w.answered(id, at(80), at(80), false, false)
	}
	for id := int64(1); id <= 3; id++ {
		w.missed(id, false, at(90), false)
	}
	w.any(at(95)) // about one container of several, and none about the next
	ask := func(began, ended int) {
		for id := int64(1); id <= 3; id++ {
			w.look(id).asked = at(began)
			w.missed(id, false, at(ended), true)
		}
	}
	if ask(94, 100); !w.silent.IsZero() {
		t.Fatal("the silence begins with a request from before the answer")
	}
	if ask(100, 101); !w.silent.Equal(at(101)) {
		t.Fatalf("silent since %v, want since the first request after the answer that got none", w.silent)
	}
	if ask(120, 120); w.down {
		t.Fatal("an outage 19 s into the silence")
	}
	if ask(121, 121); !w.down || !w.since.Equal(at(101)) {
		t.Errorf("down %v since %v, want an outage since 101 s", w.down, w.since)
	}
}
