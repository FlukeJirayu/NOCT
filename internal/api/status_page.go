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
	oneDay             = 24 * time.Hour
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
		page, err := s.buildPublicStatus(ctx, now)
		if err != nil {
			return nil, false, err
		}
		if p.body, err = json.Marshal(page); err != nil {
			return nil, false, err
		}
		p.until = now.Add(publicStatusTTL)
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
	days, err := q.StatusPageDays(ctx, firstDay.UnixMilli())
	if err != nil {
		return PublicStatus{}, err
	}
	incidents, err := q.StatusPageIncidents(ctx, firstDay.UnixMilli())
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

	// The outages, to the minute: the exact times of the checks would tell their interval.
	outages := make([][]publicOutage, len(rows))
	for _, in := range incidents {
		i, ok := position[in.MonitorID]
		if !ok {
			continue
		}
		o := publicOutage{entry: i, start: time.UnixMilli(in.StartedAt).UTC().Truncate(time.Minute), end: now}
		if in.EndedAt != nil {
			o.end, o.over = time.UnixMilli(*in.EndedAt).UTC().Truncate(time.Minute), true
		}
		outages[i] = append(outages[i], o)
		if len(out.Incidents) < maxPublicIncidents && !o.end.Before(now.AddDate(0, 0, -publicIncidentDays)) {
			item := PublicStatusIncident{Entry: i, StartedAt: o.start, DurationMinutes: int(max(0, o.end.Sub(o.start)).Minutes())}
			if o.over {
				item.EndedAt = &o.end
			}
			out.Incidents = append(out.Incidents, item)
		}
	}

	// Uptime is time without an outage, and not the share of checks that passed: a number that
	// moves with every check tells how often they are.
	whole, lost := make([]time.Duration, len(rows)), make([]time.Duration, len(rows))
	for _, d := range days {
		i, ok := position[d.MonitorID]
		n := int(d.Day - firstDay.Unix()/int64(oneDay.Seconds()))
		if !ok || n < 0 || n >= publicDays { // listed between the queries, or the clock was set back
			continue
		}
		from := firstDay.AddDate(0, 0, n)
		to := from.Add(oneDay)
		if to.After(now) { // today
			if to = now; to.Before(from.Add(time.Minute)) {
				to = from.Add(time.Minute)
			}
		}
		var down time.Duration
		for _, o := range outages[i] {
			down += o.within(from, to)
		}
		out.Entries[i].Days[n] = publicDay(to.Sub(from), down)
		whole[i], lost[i] = whole[i]+to.Sub(from), lost[i]+down
	}
	for i := range rows {
		out.Entries[i].UptimePercent = publicPct(whole[i], lost[i])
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

	return out, nil
}

// publicOutage is an outage as visitors may know it: to the minute. end is now while it goes on.
type publicOutage struct {
	entry      int
	start, end time.Time
	over       bool
}

// within is how much of the outage is between from and to. An outage counts as a minute at
// least, so that a day with an outage on the page is not a day without downtime.
func (o publicOutage) within(from, to time.Time) time.Duration {
	end := o.end
	if end.Before(o.start.Add(time.Minute)) {
		end = o.start.Add(time.Minute)
	}
	if o.start.After(from) {
		from = o.start
	}
	if end.Before(to) {
		to = end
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

// publicDay is a day of which down was in an outage.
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
