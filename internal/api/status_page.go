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
	incidents, err := q.StatusPageIncidents(ctx, store.StatusPageIncidentsParams{
		Since: now.AddDate(0, 0, -publicIncidentDays).UnixMilli(), Max: maxPublicIncidents})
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

	up, down := make([]int64, len(rows)), make([]int64, len(rows))
	for _, d := range days {
		i, ok := position[d.MonitorID]
		n := int(d.Day - firstDay.Unix()/int64(oneDay.Seconds()))
		if !ok || n >= publicDays { // listed between the queries, or the clock was set back
			continue
		}
		out.Entries[i].Days[n] = publicDay(d.Up, d.Down)
		up[i], down[i] = up[i]+d.Up, down[i]+d.Down
	}
	for i := range rows {
		out.Entries[i].UptimePercent = publicPct(up[i], down[i])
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

	for _, in := range incidents {
		i, ok := position[in.MonitorID]
		if !ok {
			continue
		}
		// To the minute: the exact times of the checks would tell their interval.
		item := PublicStatusIncident{Entry: i, StartedAt: time.UnixMilli(in.StartedAt).UTC().Truncate(time.Minute)}
		end := now
		if in.EndedAt != nil {
			end = time.UnixMilli(*in.EndedAt).UTC().Truncate(time.Minute)
			item.EndedAt = &end
		}
		item.DurationMinutes = int(max(0, end.Sub(item.StartedAt)).Minutes())
		out.Incidents = append(out.Incidents, item)
	}
	return out, nil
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

// publicDay is not a percentage: a day with one failed check would give away how many checks a
// day has, and so the interval.
func publicDay(up, down int64) *PublicStatusDay {
	switch {
	case up+down == 0:
		return nil
	case down == 0:
		return new(DayOperational)
	case down*10 < up+down:
		return new(DayPartial)
	default:
		return new(DayDown)
	}
}

// publicPct is pct to one decimal. More would tell the number of checks sooner.
func publicPct(up, down int64) *float32 {
	if up+down == 0 {
		return nil
	}
	v := math.Round(1000*float64(up)/float64(up+down)) / 10
	if down > 0 {
		v = min(v, 99.9)
	}
	if up > 0 {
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
