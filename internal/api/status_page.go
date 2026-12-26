package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/FlukeJirayu/NOCT/internal/maintenance"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

const (
	publicStatusPath   = "/public/status"
	publicStatusTTL    = 15 * time.Second // the API description and the README say so too
	publicDays         = 90
	publicIncidentDays = 14
	maxPublicIncidents = 100
	// maxPublicSpans is how many separate times of maintenance within the outages of one entry
	// are left out of them, the latest ones, and maxPublicMaintenance how many windows are on
	// the page: the next ones. maxPublicOutageDays is how far back maintenance is looked for in
	// an outage that is older than the days on the page. The README names all three.
	maxPublicSpans       = 5000
	maxPublicMaintenance = 50
	maxPublicOutageDays  = 366
	// maxPublicJoins is how many outages from before the days of the page are read at a time,
	// and how many times, to join them with one that is on it.
	maxPublicJoins = 100
	// maxPublicOutages bounds the work for one answer. More outages than this in 90 days, of the
	// monitors on the page together, means one every 3 minutes: the oldest are not counted then.
	maxPublicOutages = 50000
	oneDay           = 24 * time.Hour
)

// publicPage is what requests without a login are answered from. mu is also held while the
// answer is worked out, so that any number of visitors cause one set of queries, and while the
// settings change, so that nobody gets the old page once the change is saved.
type publicPage struct {
	mu                  sync.Mutex
	enabled, searchable bool   // in memory: a page that is off must not take longer than an unknown path
	body                []byte // JSON; stale from until on
	until               time.Time
}

func (p *publicPage) set(enabled, searchable bool) {
	p.enabled, p.searchable, p.body = enabled, searchable, nil
}

func (s *Server) loadPublicPage(ctx context.Context) error {
	row, err := store.New(s.Store.R).GetStatusPage(ctx)
	if err != nil {
		return err
	}
	s.public.mu.Lock()
	defer s.public.mu.Unlock()
	s.public.set(row.Enabled != 0, row.Searchable != 0)
	return nil
}

// PublicPage reports whether the status page is on, and whether search engines may list it.
func (s *Server) PublicPage() (enabled, searchable bool) {
	s.public.mu.Lock()
	defer s.public.mu.Unlock()
	return s.public.enabled, s.public.searchable
}

// servePublicStatus answers any method and reads nothing of the request but the method. contract
// calls it before authentication, for this path only.
func (s *Server) servePublicStatus(w http.ResponseWriter, r *http.Request) {
	var body []byte
	var searchable bool
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		var err error
		// A visitor who leaves must not fail the others, who wait for the same answer.
		if body, searchable, err = s.publicStatus(context.WithoutCancel(r.Context()), time.Now()); err != nil {
			s.Log.Error("public status page", "err", err)
			writeProblem(w, http.StatusInternalServerError, "Internal server error", "")
			return
		}
	}
	if body == nil {
		writeProblem(w, http.StatusNotFound, "Not found", "")
		return
	}
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", fmt.Sprintf("public, max-age=%d", int(publicStatusTTL.Seconds())))
	if !searchable {
		h.Set("X-Robots-Tag", "noindex")
	}
	_, _ = w.Write(body)
}

// publicStatus returns the answer for visitors, or nil while the page is off.
func (s *Server) publicStatus(ctx context.Context, now time.Time) (body []byte, searchable bool, err error) {
	p := &s.public
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.enabled {
		return nil, false, nil
	}
	if p.body == nil || !now.Before(p.until) {
		began := time.Now()
		page, err := s.buildPublicStatus(ctx, now)
		if err != nil {
			return nil, false, err
		}
		if p.body, err = json.Marshal(page); err != nil {
			return nil, false, err
		}
		// From when it is ready: working it out may take long, and must not start over at once.
		p.until = now.Add(publicStatusTTL + time.Since(began))
	}
	return p.body, p.searchable, nil
}

// buildPublicStatus decides what visitors see. Every value here is public: add none that says
// how or where a monitor checks, or that depends on a monitor that is not on the page.
func (s *Server) buildPublicStatus(ctx context.Context, now time.Time) (PublicStatus, error) {
	q := store.New(s.Store.R)
	page, err := q.GetStatusPage(ctx)
	if err != nil {
		return PublicStatus{}, err
	}
	rows, err := q.ListStatusPageEntries(ctx)
	if err != nil {
		return PublicStatus{}, err
	}
	today := now.UTC().Truncate(oneDay)
	firstDay := today.AddDate(0, 0, 1-publicDays)
	// From the day before: a day counts when it or the day before has a result, so that the
	// first check of a day does not show.
	dayOf := func(t time.Time) int64 { return t.Unix() / int64(oneDay.Seconds()) }
	days, err := q.StatusPageDays(ctx, store.StatusPageDaysParams{FirstDay: dayOf(firstDay) - 1, LastDay: dayOf(today)})
	if err != nil {
		return PublicStatus{}, err
	}
	incidents, err := q.StatusPageIncidents(ctx, store.StatusPageIncidentsParams{Since: firstDay.UnixMilli(), Max: maxPublicOutages})
	if err != nil {
		return PublicStatus{}, err
	}

	out := PublicStatus{Title: page.Title, Description: page.Description, UpdatedAt: now.UTC().Truncate(time.Millisecond), FirstDay: openapi_types.Date{Time: firstDay},
		Entries: make([]PublicStatusEntry, len(rows)), Maintenance: []PublicStatusMaintenance{}, Incidents: []PublicStatusIncident{}}
	windows, stalled := s.Runner.Windows(), s.Runner.Stalled()
	position := make(map[int64]int, len(rows))
	tags := make([][]string, len(rows))
	for i, row := range rows {
		position[row.MonitorID] = i
		if err := json.Unmarshal([]byte(row.Tags), &tags[i]); err != nil {
			return PublicStatus{}, err
		}
		out.Entries[i] = PublicStatusEntry{DisplayName: row.DisplayName, Group: row.GroupName, Days: make([]*PublicStatusDay, publicDays),
			Status: publicEntryStatus(row, maintenance.Active(windows, row.MonitorID, tags[i], now), stalled)}
	}
	out.Status = publicOverall(out.Entries)

	// The end of today, as far as it has come: with the minute that is running, because outages
	// are known to the minute. So one that is over never ends after the day does, and one that
	// goes on has the minutes that began.
	horizon := now.UTC().Truncate(time.Minute).Add(time.Minute)
	// What visitors may know of the outages: to the minute, because the exact times of the checks
	// would tell their interval, and a minute at least, so that each is downtime too. Outages
	// that then overlap or touch are one, so that no minute counts twice.
	outages := make([][]publicOutage, len(rows))
	oldest := firstDay
	add := func(i int, started int64, ended *int64) {
		o := publicOutage{start: time.UnixMilli(started).UTC().Truncate(time.Minute), end: horizon, ongoing: ended == nil}
		if !o.start.Before(horizon) { // the clock was set back
			return
		}
		if ended != nil {
			if o.end = time.UnixMilli(*ended).UTC().Truncate(time.Minute); o.end.Before(o.start.Add(time.Minute)) {
				o.end = o.start.Add(time.Minute)
			}
		}
		outages[i] = append(outages[i], o)
		if o.start.Before(oldest) {
			oldest = o.start
		}
	}
	for _, in := range incidents {
		if i, ok := position[in.MonitorID]; ok {
			add(i, in.StartedAt, in.EndedAt)
		}
	}
	// An outage that began before the days of the page may be one with outages that ended
	// before them. Those are read too, as far as they join, so that it keeps its start.
	for i, row := range rows {
		first := horizon
		for _, o := range outages[i] {
			if o.start.Before(first) {
				first = o.start
			}
		}
		// One that ended in the minute before the first start may touch it. They are read from
		// the one that ended last on, as long as the chain goes on: after one that does not
		// touch, none does, also if the clock was set back and outages lie in each other.
		goesOn := first.Add(-time.Minute).Before(firstDay)
		ended, last := firstDay.UnixMilli(), int64(0) // the first read: all that ended before the first day
		for n := 0; goesOn && n < maxPublicJoins; n++ {
			earlier, err := q.StatusPageIncidentsBefore(ctx, store.StatusPageIncidentsBeforeParams{
				MonitorID: row.MonitorID, Ended: ended, ID: last, Max: maxPublicJoins})
			if err != nil {
				return PublicStatus{}, err
			}
			for _, in := range earlier {
				ended, last = *in.EndedAt, in.ID
				if goesOn = ended >= first.Add(-time.Minute).UnixMilli(); !goesOn {
					break
				}
				add(i, in.StartedAt, in.EndedAt)
				if at := time.UnixMilli(in.StartedAt).UTC().Truncate(time.Minute); at.Before(first) {
					first = at
				}
			}
			goesOn = goesOn && len(earlier) == maxPublicJoins
		}
	}
	// The occurrences of a window, also before the days of the page: an outage that began
	// earlier is listed with its whole length. Only of windows that cover an entry with outages.
	if limit := horizon.Add(-maxPublicOutageDays * oneDay); oldest.Before(limit) {
		oldest = limit
	}
	spans := make([][]maintenance.Span, len(windows))
	known := make([]bool, len(windows))
	spansOf := func(k int) []maintenance.Span {
		if !known[k] {
			spans[k], known[k] = windows[k].Spans(oldest, horizon), true
			for n := range spans[k] { // what is before the limit counts as downtime
				if spans[k][n].Start.Before(oldest) {
					spans[k][n].Start = oldest
				}
			}
		}
		return spans[k]
	}
	// The maintenance of the entries that the same windows cover is the same, so it is worked
	// out once for them: many services in the windows for all cost as much as one.
	shared := map[string][]maintenance.Span{}
	maintained := func(i int) []maintenance.Span {
		key := make([]byte, len(windows))
		for k := range windows {
			if windows[k].Covers(rows[i].MonitorID, tags[i]) {
				key[k] = 1
			}
		}
		all, ok := shared[string(key)]
		if !ok {
			for k := range windows {
				if key[k] == 1 {
					all = append(all, spansOf(k)...)
				}
			}
			all = joined(all)
			shared[string(key)] = all
		}
		return all
	}

	// Uptime is time without an outage, and not the share of checks that passed: a number that
	// moves with every check tells how often they are. Time in a maintenance window is no
	// outage, also of an outage that began before it.
	lost := make([][publicDays]time.Duration, len(rows))
	var listed []publicOutage
	for i := range rows {
		if len(outages[i]) == 0 {
			continue
		}
		slices.SortFunc(outages[i], func(a, b publicOutage) int { return a.start.Compare(b.start) })
		var merged []publicOutage
		for _, o := range outages[i] {
			if n := len(merged); n > 0 && !o.start.After(merged[n-1].end) {
				if o.end.After(merged[n-1].end) {
					merged[n-1].end = o.end
				}
				merged[n-1].ongoing = merged[n-1].ongoing || o.ongoing
				continue
			}
			merged = append(merged, o)
		}
		// The maintenance within these outages. If that is more than maxPublicSpans separate
		// times, the latest count, so that what the page says about now is right.
		quiet := during(maintained(i), merged, maxPublicSpans)
		for _, o := range merged {
			o.entry = i
			if o.end.After(horizon) {
				o.end = horizon
			}
			for _, piece := range without(maintenance.Span{Start: o.start, End: o.end}, quiet) {
				o.down += piece.End.Sub(piece.Start)
				for n := max(0, int(piece.Start.Sub(firstDay)/oneDay)); n < publicDays; n++ {
					from := firstDay.AddDate(0, 0, n)
					if !from.Before(piece.End) {
						break
					}
					lost[i][n] += overlap(piece, from, from.Add(oneDay))
				}
			}
			if o.ongoing || !o.end.Before(now.Add(-publicIncidentDays*oneDay)) {
				listed = append(listed, o)
			}
		}
	}
	// The ongoing ones first, then the latest.
	slices.SortStableFunc(listed, func(a, b publicOutage) int {
		return cmp.Or(cmp.Compare(b2i(!a.ongoing), b2i(!b.ongoing)), b.start.Compare(a.start), cmp.Compare(a.entry, b.entry))
	})
	for _, o := range listed[:min(len(listed), maxPublicIncidents)] {
		item := PublicStatusIncident{Entry: o.entry, StartedAt: o.start, DurationMinutes: int(o.down.Minutes())}
		if !o.ongoing {
			item.EndedAt = &o.end
		}
		out.Incidents = append(out.Incidents, item)
	}

	has := make([][publicDays + 1]bool, len(rows)) // from the day before the first
	for _, d := range days {
		i, ok := position[d.MonitorID]
		n := int(d.Day-firstDay.Unix()/int64(oneDay.Seconds())) + 1
		if ok && n >= 0 && n <= publicDays { // else listed between the queries, or the clock was set back
			has[i][n] = true
		}
	}
	for i := range rows {
		var whole, down time.Duration
		for n := range publicDays {
			if !has[i][n] && !has[i][n+1] {
				continue
			}
			from := firstDay.AddDate(0, 0, n)
			length := min(oneDay, horizon.Sub(from))
			out.Entries[i].Days[n] = publicDay(length, lost[i][n])
			whole, down = whole+length, down+lost[i][n]
		}
		out.Entries[i].UptimePercent = publicPct(whole, down)
	}

	for _, w := range windows {
		covered := []int{}
		for i, row := range rows {
			if row.Status != string(Paused) && w.Covers(row.MonitorID, tags[i]) {
				covered = append(covered, i)
			}
		}
		if len(covered) == 0 {
			continue
		}
		add := func(span maintenance.Span, active bool) {
			out.Maintenance = append(out.Maintenance, PublicStatusMaintenance{StartsAt: span.Start.UTC(), EndsAt: span.End.UTC(), Active: active, Entries: covered})
		}
		if span, ok := w.At(now); ok {
			add(span, true)
		}
		if span, ok := w.Next(now); ok && span.End.After(span.Start) {
			add(span, false)
		}
	}
	slices.SortStableFunc(out.Maintenance, func(a, b PublicStatusMaintenance) int {
		return cmp.Or(a.StartsAt.Compare(b.StartsAt), a.EndsAt.Compare(b.EndsAt))
	})
	out.Maintenance = out.Maintenance[:min(len(out.Maintenance), maxPublicMaintenance)]

	return out, nil
}

// publicOutage is an outage as visitors may know it.
type publicOutage struct {
	entry      int
	start, end time.Time
	ongoing    bool
	down       time.Duration // without the time in maintenance windows
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// joined returns the spans in the order of their start, with those that overlap or touch as one.
func joined(spans []maintenance.Span) (out []maintenance.Span) {
	slices.SortFunc(spans, func(a, b maintenance.Span) int { return a.Start.Compare(b.Start) })
	for _, s := range spans {
		if n := len(out); n > 0 && !s.Start.After(out[n-1].End) {
			if s.End.After(out[n-1].End) {
				out[n-1].End = s.End
			}
			continue
		}
		out = append(out, s)
	}
	return out
}

// during returns those of the spans that overlap one of the outages, the latest ones if there
// are more than most. Both are in order and apart, and so is the result.
func during(spans []maintenance.Span, outages []publicOutage, most int) (in []maintenance.Span) {
	ends := func(s maintenance.Span, t time.Time) int {
		if s.End.After(t) {
			return 1
		}
		return -1
	}
	begins := func(s maintenance.Span, t time.Time) int {
		if s.Start.Before(t) {
			return -1
		}
		return 1
	}
	rest := spans // those before the ones that are taken
	for n := len(outages) - 1; n >= 0 && len(in) < most; n-- {
		to, _ := slices.BinarySearchFunc(rest, outages[n].end, begins)
		from, _ := slices.BinarySearchFunc(rest[:to], outages[n].start, ends)
		for k := to - 1; k >= from && len(in) < most; k-- {
			in = append(in, rest[k])
		}
		rest = rest[:from]
	}
	slices.Reverse(in)
	return in
}

// without is what is left of span outside the windows, which are joined.
func without(span maintenance.Span, windows []maintenance.Span) (left []maintenance.Span) {
	first, _ := slices.BinarySearchFunc(windows, span.Start, func(w maintenance.Span, t time.Time) int {
		if w.End.After(t) {
			return 1
		}
		return -1
	})
	for _, w := range windows[first:] {
		if !w.Start.Before(span.End) {
			break
		}
		if w.Start.After(span.Start) {
			left = append(left, maintenance.Span{Start: span.Start, End: w.Start})
		}
		span.Start = w.End
	}
	if span.End.After(span.Start) {
		left = append(left, span)
	}
	return left
}

// overlap is how much of span is between from and to.
func overlap(span maintenance.Span, from, to time.Time) time.Duration {
	if span.Start.After(from) {
		from = span.Start
	}
	if span.End.Before(to) {
		to = span.End
	}
	return max(0, to.Sub(from))
}

func publicEntryStatus(row store.ListStatusPageEntriesRow, inMaintenance, stalled bool) PublicStatusEntryStatus {
	switch {
	case row.Status == string(Paused):
		return EntryNotMonitored
	case stalled: // the stored status is old
		return EntryUnknown
	case inMaintenance || row.Status == string(Maintenance):
		return EntryMaintenance
	case row.Status == string(Down):
		return EntryDown
	case row.LatestCheck == "unknown": // it could not tell, so the stored status is the one before
		return EntryUnknown
	case row.Status == string(Up), row.Status == string(Pending) && row.LastChange == string(Up): // a retry is not an outage yet
		return EntryOperational
	default:
		return EntryUnknown
	}
}

func publicOverall(entries []PublicStatusEntry) PublicStatusStatus {
	has := map[PublicStatusEntryStatus]bool{}
	for _, e := range entries {
		has[e.Status] = true
	}
	switch {
	case has[EntryDown]:
		return PageDown
	case has[EntryMaintenance]:
		return PageMaintenance
	case has[EntryUnknown] || !has[EntryOperational]:
		return PageUnknown
	default:
		return PageOperational
	}
}

// publicDay is a day, or of today the part that is over, of which down was in an outage.
func publicDay(whole, down time.Duration) *PublicStatusDay {
	switch {
	case down == 0:
		return new(DayOperational)
	case down*10 < whole:
		return new(DayPartial)
	default:
		return new(DayDown)
	}
}

// publicPct is the share of whole that was not in an outage, to one decimal. It is 100 only
// without any outage.
func publicPct(whole, down time.Duration) *float32 {
	if whole == 0 {
		return nil
	}
	down = min(down, whole)
	v := math.Round(1000*float64(whole-down)/float64(whole)) / 10
	if down > 0 {
		v = min(v, 99.9)
	}
	if down < whole {
		v = max(v, 0.1)
	}
	return new(float32(v))
}

func (s *Server) statusPage(ctx context.Context, q *store.Queries) (StatusPage, error) {
	row, err := q.GetStatusPage(ctx)
	if err != nil {
		return StatusPage{}, err
	}
	entries, err := q.ListStatusPageEntries(ctx)
	if err != nil {
		return StatusPage{}, err
	}
	out := StatusPage{Enabled: row.Enabled != 0, Title: row.Title, Description: row.Description, Searchable: row.Searchable != 0, Entries: make([]StatusPageEntry, len(entries))}
	for i, e := range entries {
		out.Entries[i] = StatusPageEntry{MonitorId: e.MonitorID, DisplayName: e.DisplayName, Group: e.GroupName}
	}
	return out, nil
}

func (s *Server) GetStatusPage(ctx context.Context, _ GetStatusPageRequestObject) (GetStatusPageResponseObject, error) {
	page, err := s.statusPage(ctx, store.New(s.Store.R))
	if err != nil {
		return nil, err
	}
	return GetStatusPage200JSONResponse(page), nil
}

func (s *Server) UpdateStatusPage(ctx context.Context, req UpdateStatusPageRequestObject) (UpdateStatusPageResponseObject, error) {
	in := *req.Body
	var page StatusPage
	var errs []fieldError
	s.public.mu.Lock()
	defer s.public.mu.Unlock()
	err := s.Store.Tx(ctx, func(q *store.Queries) error {
		// In the transaction, so that a monitor cannot be deleted in between.
		monitors, err := q.ListMonitors(ctx)
		if err != nil {
			return err
		}
		if errs = statusPageErrors(in, monitors); errs != nil {
			return nil
		}
		if err := q.UpdateStatusPage(ctx, store.UpdateStatusPageParams{Enabled: boolInt(in.Enabled), Title: strings.TrimSpace(in.Title),
			Description: strings.TrimSpace(val(in.Description)), Searchable: boolInt(val(in.Searchable))}); err != nil {
			return err
		}
		if err := q.ClearStatusPageEntries(ctx); err != nil {
			return err
		}
		for i, e := range in.Entries {
			if err := q.AddStatusPageEntry(ctx, store.AddStatusPageEntryParams{MonitorID: e.MonitorId, Position: int64(i),
				DisplayName: strings.TrimSpace(e.DisplayName), GroupName: strings.TrimSpace(val(e.Group))}); err != nil {
				return err
			}
		}
		page, err = s.statusPage(ctx, q)
		return err
	})
	if err != nil {
		return nil, err
	}
	if errs != nil {
		return UpdateStatusPage422ApplicationProblemPlusJSONResponse{ValidationErrorApplicationProblemPlusJSONResponse(validation(errs))}, nil
	}
	s.public.set(page.Enabled, page.Searchable)
	return UpdateStatusPage200JSONResponse(page), nil
}

func statusPageErrors(in StatusPageInput, monitors []store.Monitor) (errs []fieldError) {
	if strings.TrimSpace(in.Title) == "" {
		errs = append(errs, fieldError{"title", "must not be blank"})
	}
	free := make(map[int64]bool, len(monitors)) // false once an entry has it
	for _, m := range monitors {
		free[m.ID] = true
	}
	for i, e := range in.Entries {
		at := fmt.Sprintf("entries.%d.", i)
		if ok, exists := free[e.MonitorId]; !exists {
			errs = append(errs, fieldError{at + "monitorId", "monitor does not exist"})
		} else if !ok {
			errs = append(errs, fieldError{at + "monitorId", "monitor is listed twice"})
		} else {
			free[e.MonitorId] = false
		}
		if strings.TrimSpace(e.DisplayName) == "" {
			errs = append(errs, fieldError{at + "displayName", "must not be blank"})
		}
	}
	return errs
}

// GetPublicStatus is never reached: contract answers this path itself.
func (s *Server) GetPublicStatus(context.Context, GetPublicStatusRequestObject) (GetPublicStatusResponseObject, error) {
	return nil, errors.New("GET /public/status is served by servePublicStatus")
}
