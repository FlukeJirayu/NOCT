package runner

import (
	"testing"
	"time"
)

func at(s int) time.Time { return time.Unix(int64(1000+s), 0) }

// An outage is not over while a monitor has not got an answer yet, however long the others have:
// its check may hang for its whole timeout.
func TestDockerWatchWaitsForAll(t *testing.T) {
	var w dockerWatch
	w.missed(1, false, at(0))
	w.missed(2, false, at(5))
	if news, _ := w.missed(1, false, at(20)); !news.down.Equal(at(0)) {
		t.Fatalf("after 20 s of silence: %v, want an outage since the first", news)
	}
	for s := 30; s <= 140; s += 10 {
		if news := w.answered(1, at(s)); news != (dockerNews{}) {
			t.Fatalf("after %d s: %v, but monitor 2 has no answer yet", s, news)
		}
	}
	if news := w.answered(2, at(141)); !news.up.Equal(at(30)) {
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
			w.answered(2, at(s))
			_, alone = w.missed(1, false, at(s))
		}
		if alone != tc.want {
			t.Errorf("no answer at %v: alone %v, want %v", tc.checks, alone, tc.want)
		}
	}
	// The other one may have been answered before Docker went away for both.
	var w dockerWatch
	w.answered(2, at(-1))
	for _, s := range []int{0, 60, 120} {
		if _, alone := w.missed(1, false, at(s)); alone {
			t.Errorf("alone after %d s, but the other was not asked again", s)
		}
	}
	if _, recheck, _ := w.asked(true, at(130)); len(recheck) != 2 {
		t.Errorf("checks %v again, want both", recheck)
	}
	// A monitor that is gone has no say.
	w = dockerWatch{}
	w.answered(2, at(0))
	w.forget(2)
	w.missed(1, false, at(1))
	if news, _ := w.missed(1, false, at(21)); news.down.IsZero() {
		t.Error("the only monitor left gets no answer for 20 s, want an outage")
	}
}

func TestDockerWatchLimits(t *testing.T) {
	outage := func() (w dockerWatch) {
		w.answered(2, at(-1))
		for _, s := range []int{0, 20, 60, 120} {
			w.missed(1, false, at(s))
			w.missed(2, false, at(s))
		}
		return w
	}
	w := outage()
	w.answered(1, at(130))
	w.answered(2, at(130))
	if news, _, _ := w.asked(true, at(219)); !news.up.IsZero() {
		t.Error("back after 89 s of answers, want 90")
	}
	if news, _, _ := w.asked(true, at(220)); news.up.IsZero() {
		t.Error("not back after 90 s of answers")
	}

	// During the outage Docker was the reason, so a monitor is not alone right after it.
	w = outage()
	w.answered(2, at(130))
	if _, alone := w.missed(1, false, at(131)); alone {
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
		if news, alone := w.missed(1, false, at(s)); news != (dockerNews{}) || alone {
			t.Errorf("after %d s: %v, alone %v, but nobody asked about the other", s, news, alone)
		}
	}
	if _, recheck, _ := w.asked(false, at(190)); len(recheck) != 2 {
		t.Errorf("checks %v again, want both", recheck)
	}
}
