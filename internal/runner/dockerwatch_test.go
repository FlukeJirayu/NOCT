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
	if news, _ := w.missed(1, false, at(20), false); !news.down.Equal(at(0)) {
		t.Fatalf("after 20 s of silence: %v, want an outage since the first", news)
	}
	for s := 30; s <= 140; s += 10 {
		if news, _ := w.answered(1, at(s), false); news != (dockerNews{}) {
			t.Fatalf("after %d s: %v, but monitor 2 has no answer yet", s, news)
		}
	}
	if news, _ := w.answered(2, at(141), false); !news.up.Equal(at(30)) {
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
			w.answered(2, at(s), false)
			_, alone = w.missed(1, false, at(s), false)
		}
		if alone != tc.want {
			t.Errorf("no answer at %v: alone %v, want %v", tc.checks, alone, tc.want)
		}
	}
	// The other one may have been answered before Docker went away for both.
	var w dockerWatch
	w.answered(2, at(-1), false)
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
	w.answered(2, at(0), false)
	w.forget(2)
	w.missed(1, false, at(1), false)
	if news, _ := w.missed(1, false, at(21), false); news.down.IsZero() {
		t.Error("the only monitor left gets no answer for 20 s, want an outage")
	}
}

func TestDockerWatchLimits(t *testing.T) {
	outage := func() (w dockerWatch) {
		w.answered(2, at(-1), false)
		for _, s := range []int{0, 20, 60, 120} {
			w.missed(1, false, at(s), false)
			w.missed(2, false, at(s), false)
		}
		return w
	}
	w := outage()
	w.answered(1, at(130), false)
	w.answered(2, at(130), false)
	if news, _, _ := w.asked(true, at(219)); !news.up.IsZero() {
		t.Error("back after 89 s of answers, want 90")
	}
	if news, _, _ := w.asked(true, at(220)); news.up.IsZero() {
		t.Error("not back after 90 s of answers")
	}

	// During the outage Docker was the reason, so a monitor is not alone right after it.
	w = outage()
	w.answered(2, at(130), false)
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
	// A check says more than a question that began before it.
	w.begins(first[1].id)
	if ok := w.told(first[1]); ok {
		t.Error("the answer to a question is taken although a check of the monitor began since")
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
		w.answered(id, at(int(id)-10), false)
	}
	w.begins(4)
	w.missed(1, false, at(0), false)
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
	if news, _ := w.missed(4, false, at(70), false); !news.down.Equal(at(0)) {
		t.Errorf("%+v, want an outage since the first check without an answer", news)
	}
}

// silentWatch is a watch of n monitors that all got an answer, the one with the highest id last,
// and whose monitor 1 then got none at 0 s.
func silentWatch(n int64) (w dockerWatch) {
	for id := int64(1); id <= n; id++ {
		w.answered(id, at(int(id)-20), false)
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
			w.answered(a.id, at(s+5), true)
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

// R5: when it is an outage the watch goes on asking about monitors that lack nothing, and one
// answer ends the claim.
func TestDockerWatchOutageEndsWithAnAnswer(t *testing.T) {
	w := silentWatch(6)
	var news dockerNews
	for s := 10; news.down.IsZero(); s += 10 {
		if s > 60 {
			t.Fatal("no outage after a minute in which no question was answered")
		}
		_, news = tick(t, &w, s)
	}
	asked, news := tick(t, &w, 100, 2)
	if !slices.Contains(asked, 2) && !slices.Contains(asked, 3) {
		t.Fatalf("in the outage the watch asks about %v, want one that was not asked yet", asked)
	}
	for s := 110; !slices.Contains(asked, 2); s += 10 {
		if s > 150 {
			t.Fatal("the watch never asks about monitor 2")
		}
		asked, _ = tick(t, &w, s, 2)
	}
	if _, news = tick(t, &w, 200); !news.down.IsZero() {
		t.Errorf("%+v after Docker answered about monitor 2, want no outage any more", news)
	}
}

// What a monitor missed in a window, or while Docker was away for all, does not count when its
// checks go without an answer afterwards (R3, R6).
func TestDockerWatchStartsOverForUncheckedMonitors(t *testing.T) {
	// In a window.
	var w dockerWatch
	w.look(1)
	w.answered(2, at(-1), false)
	w.covered(1, true)
	for _, s := range []int{0, 60, 120, 180} {
		w.missed(1, false, at(s), false)
		w.answered(1, at(s+10), true)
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
	w.answered(1, at(190), true)
	if _, alone := w.missed(1, false, at(191), false); alone {
		t.Error("alone at the first check after the outage")
	}
}

// Monitors that were picked and asked in vain count until Docker answers about any monitor, and
// not after it.
func TestDockerWatchForgetsThePicked(t *testing.T) {
	w := silentWatch(5)
	w.begins(5)
	tick(t, &w, 10)
	tick(t, &w, 20)
	if w.probes != 2 {
		t.Fatalf("%d picked monitors were asked in vain, want 2", w.probes)
	}
	w.answered(5, at(30), false)
	w.missed(5, false, at(100), false)
	if news, _ := w.missed(1, false, at(125), false); news != (dockerNews{}) {
		t.Errorf("%+v, but monitor 2 lacks nothing and was not asked since Docker answered", news)
	}
}
