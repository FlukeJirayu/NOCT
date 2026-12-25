// Package maintenance decides when a maintenance window is active and which monitors it covers.
// Everything but Load is pure.
package maintenance

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/store"
)

// Values of maintenance_windows.target and kind.
const (
	All      = "all"
	Tag      = "tag"
	Monitors = "monitors"

	Once   = "once"
	Weekly = "weekly"
)

// MaxWeekly is the longest occurrence of a weekly window. At relies on it to look back only 2 days.
const MaxWeekly = 24 * time.Hour

// Weekdays are the values of maintenance_windows.days, indexed by time.Weekday.
var Weekdays = [7]string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}

// Span is one occurrence of a window: from Start up to, but not including, End.
type Span struct{ Start, End time.Time }

func (s Span) contains(t time.Time) bool { return !t.Before(s.Start) && t.Before(s.End) }

// Window is a stored window, ready to ask about.
type Window struct {
	store.MaintenanceWindow
	MonitorIDs []int64 // of target 'monitors', sorted

	zone         *time.Location
	hour, minute int
	days         [7]bool
}

// New parses the schedule of row.
func New(row store.MaintenanceWindow, monitorIDs []int64) (Window, error) {
	w := Window{MaintenanceWindow: row, MonitorIDs: monitorIDs}
	if row.Kind == Once {
		return w, nil
	}
	var err error
	if w.zone, err = LoadZone(*row.Zone); err != nil {
		return Window{}, err
	}
	start, err := time.Parse("15:04", *row.StartTime)
	if err != nil {
		return Window{}, err
	}
	w.hour, w.minute = start.Hour(), start.Minute()
	var days []string
	if err := json.Unmarshal([]byte(*row.Days), &days); err != nil {
		return Window{}, err
	}
	for _, d := range days {
		i := slices.Index(Weekdays[:], d)
		if i < 0 {
			return Window{}, fmt.Errorf("unknown day %q", d)
		}
		w.days[i] = true
	}
	return w, nil
}

// zones lists the time zones that Go embeds in the binary. TestZones says how to update it.
//
//go:embed zones.txt
var zones string

// LoadZone accepts only names from the IANA database, spelled as there. time.LoadLocation alone
// depends on the machine: it takes "Local", and where file names ignore case also "asia/bangkok".
func LoadZone(name string) (*time.Location, error) {
	if !slices.Contains(strings.Fields(zones), name) {
		return nil, fmt.Errorf("%q is not an IANA time zone", name)
	}
	return time.LoadLocation(name)
}

// Load reads every window. One that it cannot use, such as one with a time zone that this machine
// does not know, goes to broken and must not keep the others, or Noct, from working.
func Load(ctx context.Context, q *store.Queries, broken func(id int64, err error)) ([]Window, error) {
	rows, err := q.ListMaintenanceWindows(ctx)
	if err != nil {
		return nil, err
	}
	links, err := q.ListMaintenanceMonitors(ctx)
	if err != nil {
		return nil, err
	}
	targets := map[int64][]int64{}
	for _, l := range links {
		targets[l.WindowID] = append(targets[l.WindowID], l.MonitorID)
	}
	windows := make([]Window, 0, len(rows))
	for _, row := range rows {
		w, err := New(row, targets[row.ID])
		if err != nil {
			broken(row.ID, err)
			continue
		}
		windows = append(windows, w)
	}
	return windows, nil
}

// Covers reports whether the window is about this monitor. It reads the tags of the monitor as
// they are now, so a monitor tagged during the window is covered from then on. A window for
// chosen monitors that has none left covers nothing.
func (w Window) Covers(monitorID int64, tags []string) bool {
	switch w.Target {
	case All:
		return true
	case Tag:
		return slices.Contains(tags, *w.Tag)
	default:
		_, ok := slices.BinarySearch(w.MonitorIDs, monitorID)
		return ok
	}
}

// occurrences lists the spans that start on the local days from the day of from minus back to
// the day of from plus ahead, in order. The span of a one-time window is always listed.
func (w Window) occurrences(from time.Time, back, ahead int) []Span {
	if w.Kind == Once {
		return []Span{{time.UnixMilli(*w.StartsAt), time.UnixMilli(*w.EndsAt)}}
	}
	var spans []Span
	y, m, d := from.In(w.zone).Date()
	for i := -back; i <= ahead; i++ {
		day := time.Date(y, m, d+i, 0, 0, 0, 0, time.UTC) // only a calendar date
		if !w.days[day.Weekday()] || w.EndDate != nil && day.Format(time.DateOnly) > *w.EndDate {
			continue
		}
		s := Span{Start: localTime(day, w.hour, w.minute, w.zone)}
		s.End = s.Start.Add(time.Duration(*w.DurationMin) * time.Minute)
		if w.CutAt != nil {
			if cut := time.UnixMilli(*w.CutAt); s.contains(cut) {
				s.End = cut
			}
		}
		spans = append(spans, s)
	}
	return spans
}

// localTime is the instant at which clocks in zone first show hour:minute on day. When they
// skip that time, it is the moment they skip it.
func localTime(day time.Time, hour, minute int, zone *time.Location) time.Time {
	y, m, d := day.Date()
	// time.Date does not say which side of a change of the clocks it takes, so try the offset
	// on both sides of the changes around it.
	t := time.Date(y, m, d, hour, minute, 0, 0, zone)
	wall := time.Date(y, m, d, hour, minute, 0, 0, time.UTC)
	from, to := t.ZoneBounds()
	near := []time.Time{t}
	if !from.IsZero() {
		near = append(near, from.Add(-time.Second))
	}
	if !to.IsZero() {
		near = append(near, to)
	}
	var first time.Time
	for _, n := range near {
		_, offset := n.Zone()
		at := wall.Add(-time.Duration(offset) * time.Second)
		if _, o := at.In(zone).Zone(); o == offset && (first.IsZero() || at.Before(first)) {
			first = at
		}
	}
	if !first.IsZero() {
		return first
	}
	// No clock shows it. t is an hour or so to one side of the change.
	if _, offset := t.Zone(); t.Add(time.Duration(offset) * time.Second).After(wall) {
		return from
	}
	return to
}

// Spans lists the occurrences that overlap the time from from to to, in the order of their
// start, as the window is stored now: it does not know how it was before somebody changed it.
// None begins before the window was made.
func (w Window) Spans(from, to time.Time) (spans []Span) {
	made := time.UnixMilli(w.CreatedAt)
	for _, s := range w.occurrences(to, int(to.Sub(from)/(24*time.Hour))+3, 1) {
		if s.Start.Before(made) {
			s.Start = made
		}
		if s.End.After(s.Start) && s.End.After(from) && s.Start.Before(to) {
			spans = append(spans, s)
		}
	}
	return spans
}

// At is the occurrence that is going on at t. Of two that overlap (a 24-hour window on a day of
// 23 hours) it is the one that ends last.
func (w Window) At(t time.Time) (Span, bool) {
	var found Span
	for _, s := range w.occurrences(t, 2, 0) { // 24 hours can span a whole day of 23 hours
		if s.contains(t) && s.End.After(found.End) {
			found = s
		}
	}
	return found, !found.End.IsZero()
}

// Next is the first occurrence that starts after t.
func (w Window) Next(t time.Time) (Span, bool) {
	for _, s := range w.occurrences(t, 1, 8) { // yesterday: a zone can skip a whole day
		if s.Start.After(t) {
			return s, true
		}
	}
	return Span{}, false
}

// touched reports whether the window was active at some time after from, up to t.
func (w Window) touched(from, t time.Time) bool {
	if _, ok := w.At(from); ok {
		return true
	}
	s, ok := w.Next(from)
	return ok && !s.Start.After(t) && s.End.After(s.Start)
}

// Active reports whether a window covers the monitor at t.
func Active(windows []Window, monitorID int64, tags []string, t time.Time) bool {
	return slices.ContainsFunc(windows, func(w Window) bool {
		if !w.Covers(monitorID, tags) {
			return false
		}
		_, ok := w.At(t)
		return ok
	})
}

// Touched reports whether a window covered the monitor at some time after from, up to t.
func Touched(windows []Window, monitorID int64, tags []string, from, t time.Time) bool {
	return slices.ContainsFunc(windows, func(w Window) bool { return w.Covers(monitorID, tags) && w.touched(from, t) })
}

// NextEdge is the next time after t at which a window starts or ends, or the zero time.
func NextEdge(windows []Window, t time.Time) time.Time {
	var edge time.Time
	add := func(at time.Time) {
		if at.After(t) && (edge.IsZero() || at.Before(edge)) {
			edge = at
		}
	}
	for _, w := range windows {
		if s, ok := w.At(t); ok {
			add(s.End)
		}
		if s, ok := w.Next(t); ok {
			add(s.Start)
		}
	}
	return edge
}

// chainLimit bounds how far ahead State follows windows that join up: a daily 24-hour window
// has no end.
const chainLimit = 31 * 24 * time.Hour

// State is what to show for a monitor: the maintenance it is in, or else the next one.
type State struct {
	Active bool
	Window Window // the one that ends last of those active now, or the next one
	Start  time.Time
	Until  time.Time // the end, over windows that overlap or join up
}

// StateAt is the state at t, or nil when no window is active or planned for the monitor.
func StateAt(windows []Window, monitorID int64, tags []string, t time.Time) *State {
	covering := make([]Window, 0, len(windows))
	for _, w := range windows {
		if w.Covers(monitorID, tags) {
			covering = append(covering, w)
		}
	}
	var st *State
	for _, w := range covering {
		if s, ok := w.At(t); ok && (st == nil || s.End.After(st.Until)) {
			st = &State{Active: true, Window: w, Start: s.Start, Until: s.End}
		}
	}
	if st == nil {
		for _, w := range covering {
			if s, ok := w.Next(t); ok && s.End.After(s.Start) && (st == nil || s.Start.Before(st.Start)) {
				st = &State{Window: w, Start: s.Start, Until: s.End}
			}
		}
	}
	if st == nil {
		return nil
	}
	for extended := true; extended && st.Until.Sub(t) < chainLimit; {
		extended = false
		for _, w := range covering {
			if s, ok := w.At(st.Until); ok && s.End.After(st.Until) {
				st.Until, extended = s.End, true
			}
		}
	}
	return st
}
