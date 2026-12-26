package maintenance

import (
	"testing"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/store"
)

func TestSpans(t *testing.T) {
	utc := func(s string) time.Time {
		at, err := time.Parse("2006-01-02 15:04", s)
		if err != nil {
			t.Fatal(err)
		}
		return at
	}
	ms := func(s string) *int64 { return new(utc(s).UnixMilli()) }
	weekly := func(zone string, made string, cut *int64) Window {
		w, err := New(store.MaintenanceWindow{Kind: "weekly", Days: new(`["mon","thu"]`), StartTime: new("02:00"), DurationMin: new(int64(120)),
			Zone: &zone, CutAt: cut, CreatedAt: utc(made).UnixMilli()}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return w
	}
	once, err := New(store.MaintenanceWindow{Kind: Once, StartsAt: ms("2026-03-03 10:00"), EndsAt: ms("2026-03-03 12:00"), CreatedAt: utc("2026-03-01 00:00").UnixMilli()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name     string
		w        Window
		from, to string
		want     []string // start and end, in UTC
	}{
		{"once, inside", once, "2026-03-01 00:00", "2026-03-10 00:00", []string{"2026-03-03 10:00", "2026-03-03 12:00"}},
		{"once, partly", once, "2026-03-03 11:00", "2026-03-10 00:00", []string{"2026-03-03 10:00", "2026-03-03 12:00"}},
		{"once, before", once, "2026-03-03 12:00", "2026-03-10 00:00", nil},
		{"once, after", once, "2026-03-01 00:00", "2026-03-03 10:00", nil},
		// Monday 2 March and Thursday 5 March 2026, at 02:00 in Bangkok, which is 19:00 UTC the day before.
		{"weekly in a zone", weekly("Asia/Bangkok", "2026-01-01 00:00", nil), "2026-03-01 00:00", "2026-03-08 00:00",
			[]string{"2026-03-01 19:00", "2026-03-01 21:00", "2026-03-04 19:00", "2026-03-04 21:00"}},
		{"not before it was made", weekly("UTC", "2026-03-05 03:00", nil), "2026-03-01 00:00", "2026-03-10 00:00",
			[]string{"2026-03-05 03:00", "2026-03-05 04:00", "2026-03-09 02:00", "2026-03-09 04:00"}},
		{"ended early", weekly("UTC", "2026-01-01 00:00", ms("2026-03-05 02:30")), "2026-03-01 00:00", "2026-03-08 00:00",
			[]string{"2026-03-02 02:00", "2026-03-02 04:00", "2026-03-05 02:00", "2026-03-05 02:30"}},
		{"90 days", weekly("UTC", "2025-01-01 00:00", nil), "2025-12-10 00:00", "2026-03-10 00:00", make([]string, 2*26)},
	} {
		got := tc.w.Spans(utc(tc.from), utc(tc.to))
		if len(got) != len(tc.want)/2 {
			t.Errorf("%s: %d spans %v, want %d", tc.name, len(got), got, len(tc.want)/2)
			continue
		}
		for i, s := range got {
			if tc.want[2*i] != "" && (!s.Start.Equal(utc(tc.want[2*i])) || !s.End.Equal(utc(tc.want[2*i+1]))) {
				t.Errorf("%s: span %d = %v to %v, want %s to %s", tc.name, i, s.Start.UTC(), s.End.UTC(), tc.want[2*i], tc.want[2*i+1])
			}
			if i > 0 && s.Start.Before(got[i-1].Start) {
				t.Errorf("%s: span %d begins before the one in front of it", tc.name, i)
			}
		}
	}
}
