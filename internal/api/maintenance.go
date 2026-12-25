package api

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/maintenance"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

const maxOnce = 7 * 24 * time.Hour

func windowNotFound() NotFoundApplicationProblemPlusJSONResponse {
	return NotFoundApplicationProblemPlusJSONResponse{Title: "Maintenance window not found", Status: http.StatusNotFound}
}

// maintenanceState is what the row of a monitor says. It asks the windows that the runner uses,
// so that the page and the alerts cannot disagree.
func (s *Server) maintenanceState(row store.Monitor, tags []string) *MonitorMaintenance {
	if row.Status == string(Paused) {
		return nil
	}
	st := maintenance.StateAt(s.Runner.Windows(), row.ID, tags, time.Now())
	if st == nil {
		return nil
	}
	return &MonitorMaintenance{Active: st.Active, StartsAt: st.Start.UTC(), Until: st.Until.UTC(), WindowId: st.Window.ID, Name: st.Window.Name}
}

func (s *Server) loadWindows(ctx context.Context, q *store.Queries) ([]maintenance.Window, error) {
	return maintenance.Load(ctx, q, func(id int64, err error) { s.Log.Error("maintenance window left out", "window", id, "err", err) })
}

// findWindow returns sql.ErrNoRows when there is no such window.
func (s *Server) findWindow(ctx context.Context, q *store.Queries, id int64) (maintenance.Window, error) {
	windows, err := s.loadWindows(ctx, q)
	if err != nil {
		return maintenance.Window{}, err
	}
	i := slices.IndexFunc(windows, func(w maintenance.Window) bool { return w.ID == id })
	if i < 0 {
		return maintenance.Window{}, sql.ErrNoRows
	}
	return windows[i], nil
}

func toWindow(w maintenance.Window, now time.Time) MaintenanceWindow {
	out := MaintenanceWindow{Id: w.ID, Name: w.Name, Note: w.Note, State: WindowPast,
		CreatedAt: time.UnixMilli(w.CreatedAt).UTC(), UpdatedAt: time.UnixMilli(w.UpdatedAt).UTC(),
		Target: MaintenanceTarget{Type: MaintenanceTargetType(w.Target), Tag: w.Tag}}
	if w.Target == maintenance.Monitors {
		ids := w.MonitorIDs
		if ids == nil {
			ids = []int64{}
		}
		out.Target.MonitorIds = &ids
	}
	if w.Kind == maintenance.Once {
		start, end := time.UnixMilli(*w.StartsAt).UTC(), time.UnixMilli(*w.EndsAt).UTC()
		out.Schedule = MaintenanceSchedule{Type: ScheduleOnce, StartsAt: &start, EndsAt: &end}
	} else {
		var days []MaintenanceScheduleDays
		_ = json.Unmarshal([]byte(*w.Days), &days) // maintenance.New read it before
		out.Schedule = MaintenanceSchedule{Type: ScheduleWeekly, Days: &days, StartTime: w.StartTime,
			DurationMinutes: new(int(*w.DurationMin)), TimeZone: w.Zone, EndDate: w.EndDate}
	}
	if span, ok := w.Next(now); ok {
		out.State, out.Next = WindowUpcoming, &MaintenanceSpan{StartsAt: span.Start.UTC(), EndsAt: span.End.UTC()}
	}
	if span, ok := w.At(now); ok {
		out.State, out.Current = WindowActive, &MaintenanceSpan{StartsAt: span.Start.UTC(), EndsAt: span.End.UTC()}
	}
	return out
}

// windowRow checks in and returns it as stored, with the monitors of a target that lists them.
func windowRow(in MaintenanceInput, monitors []store.Monitor, now time.Time) (store.MaintenanceWindow, []int64, []fieldError) {
	var errs []fieldError
	add := func(field, msg string) { errs = append(errs, fieldError{field, msg}) }
	// only refuses fields that belong to another type, and asks for those of this one.
	only := func(field string, set, wanted bool, kind string) {
		if set && !wanted {
			add(field, "not allowed for type "+kind)
		} else if !set && wanted {
			add(field, "required for type "+kind)
		}
	}
	t, sch := in.Target, in.Schedule
	row := store.MaintenanceWindow{Name: strings.TrimSpace(in.Name), Note: val(in.Note), Target: string(t.Type), Tag: t.Tag, Kind: string(sch.Type)}

	if row.Name == "" {
		add("name", "must not be blank")
	}
	only("target.tag", t.Tag != nil, t.Type == TargetTag, row.Target)
	only("target.monitorIds", len(val(t.MonitorIds)) > 0, t.Type == TargetMonitors, row.Target)
	errs = append(errs, unknownMonitors("target.monitorIds", val(t.MonitorIds), monitors)...)

	once := sch.Type == ScheduleOnce
	only("schedule.startsAt", sch.StartsAt != nil, once, row.Kind)
	only("schedule.endsAt", sch.EndsAt != nil, once, row.Kind)
	only("schedule.days", sch.Days != nil, !once, row.Kind)
	only("schedule.startTime", sch.StartTime != nil, !once, row.Kind)
	only("schedule.durationMinutes", sch.DurationMinutes != nil, !once, row.Kind)
	only("schedule.timeZone", sch.TimeZone != nil, !once, row.Kind)
	if once {
		only("schedule.endDate", sch.EndDate != nil, false, row.Kind)
	}
	if len(errs) > 0 {
		return row, nil, errs
	}

	if once {
		row.StartsAt, row.EndsAt = new(sch.StartsAt.UnixMilli()), new(sch.EndsAt.UnixMilli())
		switch length := sch.EndsAt.Sub(*sch.StartsAt); {
		case length < time.Minute:
			add("schedule.endsAt", "must be at least 1 minute after startsAt")
		case length > maxOnce:
			add("schedule.endsAt", "must be at most 7 days after startsAt")
		case !sch.EndsAt.After(now):
			add("schedule.endsAt", "must be in the future")
		}
		return row, val(t.MonitorIds), errs
	}

	days := slices.Clone(*sch.Days)
	slices.SortFunc(days, func(a, b MaintenanceScheduleDays) int { return cmp.Compare(weekday(a), weekday(b)) })
	list, _ := json.Marshal(days)
	row.Days, row.StartTime, row.DurationMin = new(string(list)), sch.StartTime, new(int64(*sch.DurationMinutes))
	row.Zone, row.EndDate = sch.TimeZone, sch.EndDate
	if _, err := maintenance.LoadZone(*sch.TimeZone); err != nil {
		add("schedule.timeZone", "must be an IANA time zone, e.g. Asia/Bangkok")
	}
	if sch.EndDate != nil {
		if _, err := time.Parse(time.DateOnly, *sch.EndDate); err != nil {
			add("schedule.endDate", "must be a date")
		}
	}
	if len(errs) > 0 {
		return row, nil, errs
	}
	if w, err := maintenance.New(row, nil); err != nil {
		add("schedule", err.Error())
	} else if toWindow(w, now).State == WindowPast {
		add("schedule.endDate", "leaves no day on which the window starts")
	}
	return row, val(t.MonitorIds), errs
}

// weekday sorts Monday first, as the API lists the days.
func weekday(d MaintenanceScheduleDays) int {
	return (slices.Index(maintenance.Weekdays[:], string(d)) + 6) % 7
}

func unknownMonitors(field string, ids []int64, monitors []store.Monitor) (errs []fieldError) {
	for i, id := range ids {
		if !slices.ContainsFunc(monitors, func(m store.Monitor) bool { return m.ID == id }) {
			errs = append(errs, fieldError{fmt.Sprintf("%s.%d", field, i), "monitor does not exist"})
		}
	}
	return errs
}

// applyWindows makes the runner follow the stored windows and publishes the monitors that any of
// the changed ones covers: the old version and the new one.
func (s *Server) applyWindows(ctx context.Context, changed ...maintenance.Window) error {
	if err := s.Runner.ReloadMaintenance(ctx); err != nil {
		return err
	}
	monitors, err := store.New(s.Store.R).ListMonitors(ctx)
	if err != nil {
		return err
	}
	var ids []int64
	for _, m := range monitors {
		var tags []string
		if err := json.Unmarshal([]byte(m.Tags), &tags); err != nil {
			return err
		}
		if slices.ContainsFunc(changed, func(w maintenance.Window) bool { return w.Covers(m.ID, tags) }) {
			ids = append(ids, m.ID)
		}
	}
	s.publishMonitor(ctx, ids...)
	return nil
}

func setWindowMonitors(ctx context.Context, q *store.Queries, id int64, monitors []int64) error {
	if err := q.ClearMaintenanceMonitors(ctx, id); err != nil {
		return err
	}
	for _, m := range monitors {
		if err := q.AddMaintenanceMonitor(ctx, store.AddMaintenanceMonitorParams{WindowID: id, MonitorID: m}); err != nil {
			return err
		}
	}
	return nil
}

// addWindow stores a window and starts it if it is time.
func (s *Server) addWindow(ctx context.Context, in MaintenanceInput, now time.Time) (MaintenanceWindow, []fieldError, error) {
	var w maintenance.Window
	var errs []fieldError
	err := s.Store.Tx(ctx, func(q *store.Queries) error {
		// In the transaction, so that a monitor cannot be deleted in between.
		monitors, err := q.ListMonitors(ctx)
		if err != nil {
			return err
		}
		row, ids, invalid := windowRow(in, monitors, now)
		if errs = invalid; errs != nil {
			return nil
		}
		row, err = q.CreateMaintenanceWindow(ctx, store.CreateMaintenanceWindowParams{Name: row.Name, Note: row.Note, Target: row.Target, Tag: row.Tag,
			Kind: row.Kind, StartsAt: row.StartsAt, EndsAt: row.EndsAt, Days: row.Days, StartTime: row.StartTime, DurationMin: row.DurationMin,
			Zone: row.Zone, EndDate: row.EndDate, CreatedAt: now.UnixMilli(), UpdatedAt: now.UnixMilli()})
		if err != nil {
			return err
		}
		if err := setWindowMonitors(ctx, q, row.ID, ids); err != nil {
			return err
		}
		w, err = s.findWindow(ctx, q, row.ID)
		return err
	})
	if err != nil || errs != nil {
		return MaintenanceWindow{}, errs, err
	}
	return toWindow(w, time.Now()), nil, s.applyWindows(ctx, w)
}

func (s *Server) ListMaintenance(ctx context.Context, _ ListMaintenanceRequestObject) (ListMaintenanceResponseObject, error) {
	windows, err := s.loadWindows(ctx, store.New(s.Store.R))
	if err != nil {
		return nil, err
	}
	items := make([]MaintenanceWindow, len(windows))
	now := time.Now()
	for i, w := range windows {
		items[i] = toWindow(w, now)
	}
	return ListMaintenance200JSONResponse{Items: items}, nil
}

func (s *Server) GetMaintenance(ctx context.Context, req GetMaintenanceRequestObject) (GetMaintenanceResponseObject, error) {
	w, err := s.findWindow(ctx, store.New(s.Store.R), req.WindowId)
	if errors.Is(err, sql.ErrNoRows) {
		return GetMaintenance404ApplicationProblemPlusJSONResponse{windowNotFound()}, nil
	}
	if err != nil {
		return nil, err
	}
	return GetMaintenance200JSONResponse(toWindow(w, time.Now())), nil
}

func (s *Server) CreateMaintenance(ctx context.Context, req CreateMaintenanceRequestObject) (CreateMaintenanceResponseObject, error) {
	w, errs, err := s.addWindow(ctx, *req.Body, time.Now())
	if errs != nil {
		return CreateMaintenance422ApplicationProblemPlusJSONResponse{ValidationErrorApplicationProblemPlusJSONResponse(validation(errs))}, nil
	}
	if err != nil {
		return nil, err
	}
	return CreateMaintenance201JSONResponse(w), nil
}

func (s *Server) StartMaintenance(ctx context.Context, req StartMaintenanceRequestObject) (StartMaintenanceResponseObject, error) {
	in, now := *req.Body, time.Now()
	name := val(in.Name)
	if name == "" {
		name = "Maintenance" // spec default; request validation normally fills it
	}
	end := now.Add(time.Duration(in.Minutes) * time.Minute)
	w, errs, err := s.addWindow(ctx, MaintenanceInput{Name: name, Note: in.Note, Target: MaintenanceTarget{Type: TargetMonitors, MonitorIds: &in.MonitorIds},
		Schedule: MaintenanceSchedule{Type: ScheduleOnce, StartsAt: &now, EndsAt: &end}}, now)
	for i := range errs { // here the ids are not in a target
		errs[i].Field = strings.TrimPrefix(errs[i].Field, "target.")
	}
	if errs != nil {
		return StartMaintenance422ApplicationProblemPlusJSONResponse{ValidationErrorApplicationProblemPlusJSONResponse(validation(errs))}, nil
	}
	if err != nil {
		return nil, err
	}
	return StartMaintenance201JSONResponse(w), nil
}

func (s *Server) UpdateMaintenance(ctx context.Context, req UpdateMaintenanceRequestObject) (UpdateMaintenanceResponseObject, error) {
	now := time.Now()
	var old, w maintenance.Window
	var errs []fieldError
	err := s.Store.Tx(ctx, func(q *store.Queries) error {
		var err error
		if old, err = s.findWindow(ctx, q, req.WindowId); err != nil {
			return err
		}
		monitors, err := q.ListMonitors(ctx)
		if err != nil {
			return err
		}
		row, ids, invalid := windowRow(*req.Body, monitors, now)
		if errs = invalid; errs != nil {
			return nil
		}
		// The occurrence that somebody ended must not start again because of a new name.
		if row.Kind == old.Kind && val(row.Days) == val(old.Days) && val(row.StartTime) == val(old.StartTime) &&
			val(row.DurationMin) == val(old.DurationMin) && val(row.Zone) == val(old.Zone) {
			row.CutAt = old.CutAt
		}
		if _, err := q.UpdateMaintenanceWindow(ctx, store.UpdateMaintenanceWindowParams{Name: row.Name, Note: row.Note, Target: row.Target, Tag: row.Tag,
			Kind: row.Kind, StartsAt: row.StartsAt, EndsAt: row.EndsAt, Days: row.Days, StartTime: row.StartTime, DurationMin: row.DurationMin,
			Zone: row.Zone, EndDate: row.EndDate, CutAt: row.CutAt, UpdatedAt: now.UnixMilli(), ID: old.ID}); err != nil {
			return err
		}
		if err := setWindowMonitors(ctx, q, old.ID, ids); err != nil {
			return err
		}
		w, err = s.findWindow(ctx, q, old.ID)
		return err
	})
	if errors.Is(err, sql.ErrNoRows) {
		return UpdateMaintenance404ApplicationProblemPlusJSONResponse{windowNotFound()}, nil
	}
	if err != nil {
		return nil, err
	}
	if errs != nil {
		return UpdateMaintenance422ApplicationProblemPlusJSONResponse{ValidationErrorApplicationProblemPlusJSONResponse(validation(errs))}, nil
	}
	if err := s.applyWindows(ctx, old, w); err != nil {
		return nil, err
	}
	return UpdateMaintenance200JSONResponse(toWindow(w, time.Now())), nil
}

func (s *Server) EndMaintenance(ctx context.Context, req EndMaintenanceRequestObject) (EndMaintenanceResponseObject, error) {
	now := time.Now()
	var w maintenance.Window
	err := s.Store.Tx(ctx, func(q *store.Queries) error {
		var err error
		if w, err = s.findWindow(ctx, q, req.WindowId); err != nil {
			return err
		}
		if _, active := w.At(now); !active {
			return nil
		}
		if err := q.EndMaintenanceWindow(ctx, store.EndMaintenanceWindowParams{At: now.UnixMilli(), ID: w.ID}); err != nil {
			return err
		}
		w, err = s.findWindow(ctx, q, w.ID)
		return err
	})
	if errors.Is(err, sql.ErrNoRows) {
		return EndMaintenance404ApplicationProblemPlusJSONResponse{windowNotFound()}, nil
	}
	if err != nil {
		return nil, err
	}
	if err := s.applyWindows(ctx, w); err != nil {
		return nil, err
	}
	return EndMaintenance200JSONResponse(toWindow(w, time.Now())), nil
}

func (s *Server) DeleteMaintenance(ctx context.Context, req DeleteMaintenanceRequestObject) (DeleteMaintenanceResponseObject, error) {
	old, err := s.findWindow(ctx, store.New(s.Store.R), req.WindowId)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	// Also when it was left out above, so that a window nobody can use can still be deleted.
	n, err := s.Store.DeleteMaintenanceWindow(ctx, req.WindowId)
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return DeleteMaintenance404ApplicationProblemPlusJSONResponse{windowNotFound()}, nil
	}
	if err := s.applyWindows(ctx, old); err != nil {
		return nil, err
	}
	return DeleteMaintenance204Response{}, nil
}
