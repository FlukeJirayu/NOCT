package maintenance

import (
	"archive/zip"
	"encoding/json"
	"math/rand/v2"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	_ "time/tzdata"

	"github.com/FlukeJirayu/NOCT/internal/store"
)

func at(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func weekly(t *testing.T, zone, start string, minutes int64, days ...string) Window {
	t.Helper()
	list, _ := json.Marshal(days)
	w, err := New(store.MaintenanceWindow{ID: 1, Target: All, Kind: Weekly, Zone: &zone, StartTime: &start, DurationMin: &minutes, Days: new(string(list))}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func once(id int64, start, end time.Time) Window {
	return Window{MaintenanceWindow: store.MaintenanceWindow{ID: id, Target: All, Kind: Once, StartsAt: new(start.UnixMilli()), EndsAt: new(end.UnixMilli())}}
}

func every() []string { return Weekdays[:] }

func TestWeeklyOccurrences(t *testing.T) {
	for _, c := range []struct {
		name       string
		w          Window
		after      string
		start, end string // "" when there is none
	}{
		{"no daylight saving", weekly(t, "Asia/Bangkok", "02:00", 60, "sun"), "2026-12-25T00:00:00Z", "2026-12-26T19:00:00Z", "2026-12-26T20:00:00Z"},
		{"the same day, later", weekly(t, "Asia/Bangkok", "02:00", 60, "sun"), "2026-12-26T18:59:59Z", "2026-12-26T19:00:00Z", "2026-12-26T20:00:00Z"},
		{"at the start, the one after", weekly(t, "Asia/Bangkok", "02:00", 60, "sun"), "2026-12-26T19:00:00Z", "2027-01-02T19:00:00Z", "2027-01-02T20:00:00Z"},
		{"across the end of a year", weekly(t, "Asia/Bangkok", "23:30", 120, "thu"), "2026-12-30T00:00:00Z", "2026-12-31T16:30:00Z", "2026-12-31T18:30:00Z"},
		{"across the end of a leap month", weekly(t, "UTC", "23:30", 60, "tue"), "2028-02-28T00:00:00Z", "2028-02-29T23:30:00Z", "2028-03-01T00:30:00Z"},

		// Berlin goes from 02:00 to 03:00 on 29 March 2026 and from 03:00 back to 02:00 on 25 October.
		{"north, before the change", weekly(t, "Europe/Berlin", "02:30", 60, "sun"), "2026-03-16T00:00:00Z", "2026-03-22T01:30:00Z", "2026-03-22T02:30:00Z"},
		{"north, a time that does not exist", weekly(t, "Europe/Berlin", "02:30", 60, "sun"), "2026-03-23T00:00:00Z", "2026-03-29T01:00:00Z", "2026-03-29T02:00:00Z"},
		{"north, after the change", weekly(t, "Europe/Berlin", "02:30", 60, "sun"), "2026-03-30T00:00:00Z", "2026-04-05T00:30:00Z", "2026-04-05T01:30:00Z"},
		{"north, a time that comes twice", weekly(t, "Europe/Berlin", "02:30", 60, "sun"), "2026-10-20T00:00:00Z", "2026-10-25T00:30:00Z", "2026-10-25T01:30:00Z"},
		{"north, not again an hour later", weekly(t, "Europe/Berlin", "02:30", 60, "sun"), "2026-10-25T00:30:00Z", "2026-11-01T01:30:00Z", "2026-11-01T02:30:00Z"},
		{"north, elapsed length across the change", weekly(t, "Europe/Berlin", "01:00", 180, "sun"), "2026-03-23T00:00:00Z", "2026-03-29T00:00:00Z", "2026-03-29T03:00:00Z"},

		// Sydney goes from 02:00 to 03:00 on 4 October 2026 and from 03:00 back to 02:00 on 5 April.
		{"south, a time that does not exist", weekly(t, "Australia/Sydney", "02:30", 60, "sun"), "2026-10-01T00:00:00Z", "2026-10-03T16:00:00Z", "2026-10-03T17:00:00Z"},
		{"south, a time that comes twice", weekly(t, "Australia/Sydney", "02:30", 60, "sun"), "2026-04-01T00:00:00Z", "2026-04-04T15:30:00Z", "2026-04-04T16:30:00Z"},
		// Lord Howe moves its clocks by 30 minutes: 02:00 to 02:30 on 4 October 2026.
		{"half an hour", weekly(t, "Australia/Lord_Howe", "02:15", 60, "sun"), "2026-10-01T00:00:00Z", "2026-10-03T15:30:00Z", "2026-10-03T16:30:00Z"},
		// Samoa had no 30 December 2011.
		{"a day that does not exist", weekly(t, "Pacific/Apia", "12:00", 60, "fri"), "2011-12-29T00:00:00Z", "2011-12-30T10:00:00Z", "2011-12-30T11:00:00Z"},
	} {
		s, ok := c.w.Next(at(t, c.after))
		if !ok || !s.Start.Equal(at(t, c.start)) || !s.End.Equal(at(t, c.end)) {
			t.Errorf("%s: %v to %v (%v), want %s to %s", c.name, s.Start.UTC(), s.End.UTC(), ok, c.start, c.end)
		}
	}
}

func TestEndDateAndCut(t *testing.T) {
	w := weekly(t, "Asia/Bangkok", "23:00", 120, "mon", "wed")
	w.EndDate = new("2026-12-30") // a Wednesday
	last := at(t, "2026-12-30T16:00:00Z")
	if s, ok := w.Next(at(t, "2026-12-28T16:00:00Z")); !ok || !s.Start.Equal(last) {
		t.Errorf("the last day = %v (%v), want %v", s.Start, ok, last)
	}
	if _, ok := w.At(last.Add(119 * time.Minute)); !ok {
		t.Error("the last occurrence must run past the end date")
	}
	if s, ok := w.Next(last); ok {
		t.Errorf("an occurrence after the end date: %v", s)
	}

	w.EndDate = nil
	w.CutAt = new(last.Add(10 * time.Minute).UnixMilli())
	if _, ok := w.At(last.Add(9 * time.Minute)); !ok {
		t.Error("not active before the cut")
	}
	if _, ok := w.At(last.Add(10 * time.Minute)); ok {
		t.Error("active at the cut")
	}
	if s, ok := w.Next(last.Add(10 * time.Minute)); !ok || s.End.Sub(s.Start) != 2*time.Hour {
		t.Errorf("the next occurrence is cut too: %v (%v)", s, ok)
	}
}

// Against an oracle that walks the clock minute by minute: an occurrence of day D starts at the
// first minute at which the clocks in the zone show D and the start time, or later.
func TestWeeklyAgainstTheClock(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	plays := 0
	for _, z := range []string{"Asia/Bangkok", "America/New_York", "Europe/Berlin", "Australia/Sydney", "Australia/Lord_Howe", "America/Santiago", "Africa/Casablanca", "UTC"} {
		zone, err := time.LoadLocation(z)
		if err != nil {
			t.Fatal(err)
		}
		from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		walls := make([]int64, 380*24*60) // what the clocks show each minute, as a UTC minute count
		for i := range walls {
			_, offset := from.Add(time.Duration(i) * time.Minute).In(zone).Zone()
			walls[i] = from.Unix()/60 + int64(i) + int64(offset/60)
		}
		for range 40 {
			plays++
			hour, minute := rng.IntN(5), rng.IntN(60) // where the clocks change
			if rng.IntN(4) == 0 {
				hour = rng.IntN(24)
			}
			length := 1 + rng.IntN(1440)
			days := slices.DeleteFunc(slices.Clone(every()), func(string) bool { return rng.IntN(3) == 0 })
			w := weekly(t, z, time.Date(0, 1, 1, hour, minute, 0, 0, time.UTC).Format("15:04"), int64(length), days...)

			active := make([]bool, len(walls))
			var starts []int
			i := 0
			for d := range 375 {
				day := time.Date(2026, 1, 2+d, hour, minute, 0, 0, time.UTC)
				for walls[i] < day.Unix()/60 {
					i++
				}
				if !slices.Contains(days, Weekdays[day.Weekday()]) {
					continue
				}
				starts = append(starts, i)
				for j := i; j < min(i+length, len(active)); j++ {
					active[j] = true
				}
			}
			for range 600 {
				m := 3*1440 + rng.IntN(360*1440)
				if rng.IntN(2) == 0 && len(starts) > 0 { // near a start or an end
					m = max(3*1440, min(363*1440, starts[rng.IntN(len(starts))]+rng.IntN(2)*length+rng.IntN(3)-1))
				}
				now := from.Add(time.Duration(m) * time.Minute)
				if _, ok := w.At(now); ok != active[m] {
					t.Fatalf("%s %s %d min on %v: active at %v = %v", z, *w.StartTime, length, days, now, ok)
				}
				n, _ := slices.BinarySearch(starts, m+1)
				s, ok := w.Next(now)
				if ok != (len(starts) > 0) || ok && !s.Start.Equal(from.Add(time.Duration(starts[n])*time.Minute)) {
					t.Fatalf("%s %s on %v: next after %v = %v (%v)", z, *w.StartTime, days, now, s.Start.UTC(), ok)
				}
			}
		}
	}
	t.Logf("%d windows", plays)
}

func TestCovers(t *testing.T) {
	tagged := Window{MaintenanceWindow: store.MaintenanceWindow{Target: Tag, Tag: new("db")}}
	chosen := Window{MaintenanceWindow: store.MaintenanceWindow{Target: Monitors}, MonitorIDs: []int64{2, 5}}
	empty := Window{MaintenanceWindow: store.MaintenanceWindow{Target: Monitors}}
	all := Window{MaintenanceWindow: store.MaintenanceWindow{Target: All}}
	for _, c := range []struct {
		name string
		w    Window
		id   int64
		tags []string
		want bool
	}{
		{"all", all, 1, nil, true},
		{"tag", tagged, 1, []string{"web", "db"}, true},
		{"another tag", tagged, 1, []string{"dbx"}, false},
		{"chosen", chosen, 5, nil, true},
		{"not chosen", chosen, 3, []string{"db"}, false},
		{"none left", empty, 1, nil, false},
	} {
		if got := c.w.Covers(c.id, c.tags); got != c.want {
			t.Errorf("%s = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestStateAt(t *testing.T) {
	t0 := time.UnixMilli(at(t, "2026-05-01T00:00:00Z").UnixMilli())
	h := func(n int) time.Time { return t0.Add(time.Duration(n) * time.Hour) }
	windows := []Window{once(1, h(0), h(2)), once(2, h(1), h(4)), once(3, h(4), h(5)), once(4, h(7), h(8))}
	check := func(name string, windows []Window, now time.Time, active bool, id int64, start, until time.Time) {
		t.Helper()
		st := StateAt(windows, 1, nil, now)
		if st == nil || st.Active != active || st.Window.ID != id || !st.Start.Equal(start) || !st.Until.Equal(until) {
			t.Errorf("%s = %+v, want active %v, window %d, %v to %v", name, st, active, id, start, until)
		}
	}
	check("one of a chain", windows, h(0), true, 1, h(0), h(5))
	check("two active", windows, h(1), true, 2, h(1), h(5))
	check("between", windows, h(5), false, 4, h(7), h(8))
	if st := StateAt(windows, 1, nil, h(8)); st != nil {
		t.Errorf("after the last = %+v", st)
	}
	check("the next one joins up", windows, h(-1), false, 1, h(0), h(5))

	// A window with no end must not loop for ever.
	if st := StateAt([]Window{weekly(t, "Europe/Berlin", "00:00", 1440, every()...)}, 1, nil, h(0)); st == nil || !st.Active || st.Until.Sub(h(0)) < chainLimit {
		t.Errorf("every day, all day = %+v", st)
	}

	if e := NextEdge(windows, h(1)); !e.Equal(h(2)) {
		t.Errorf("next edge = %v, want %v", e, h(2))
	}
	if e := NextEdge(windows, h(8)); !e.IsZero() {
		t.Errorf("an edge after the last window: %v", e)
	}
	if !Touched(windows, 1, nil, h(6), h(9)) || Touched(windows, 1, nil, h(5), h(7).Add(-1)) || !Touched(windows, 1, nil, h(4), h(6)) {
		t.Error("Touched misses a window that started and ended in between, or sees one that did not")
	}
}

func TestNewRefuses(t *testing.T) {
	for _, zone := range []string{"", "Local", "Mars/Olympus"} {
		if _, err := New(store.MaintenanceWindow{Kind: Weekly, Zone: &zone, StartTime: new("01:00"), Days: new(`["sun"]`), DurationMin: new(int64(1))}, nil); err == nil {
			t.Errorf("time zone %q was accepted", zone)
		}
	}
}

// The same names on every machine, whatever zone files it has.
func TestZones(t *testing.T) {
	for _, name := range []string{"Asia/Bangkok", "Asia/Calcutta", "America/Argentina/Buenos_Aires", "UTC"} {
		if z, err := LoadZone(name); err != nil || z.String() != name {
			t.Errorf("%s = %v, %v", name, z, err)
		}
	}
	for _, name := range []string{"", "Local", "asia/bangkok", "ASIA/BANGKOK", "utc", "posixrules", "posix/UTC", "zone.tab", "Asia", "../UTC", "UTC\nGMT"} {
		if z, err := LoadZone(name); err == nil {
			t.Errorf("%q = %v, want an error", name, z)
		}
	}

	root, err := exec.Command("go", "env", "GOROOT").Output()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(strings.TrimSpace(string(root)), "lib/time/zoneinfo.zip")
	embedded, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = embedded.Close() }()
	var want []string
	for _, f := range embedded.File {
		want = append(want, f.Name)
	}
	slices.Sort(want)
	if !slices.Equal(strings.Fields(zones), want) {
		t.Errorf("zones.txt is not the list of this Go version: unzip -Z1 %s | LC_ALL=C sort > internal/maintenance/zones.txt", path)
	}
}
