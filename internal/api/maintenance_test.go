package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type object = map[string]any

func onceFrom(start, end time.Time) object {
	return object{"type": "once", "startsAt": start.UTC().Format(time.RFC3339Nano), "endsAt": end.UTC().Format(time.RFC3339Nano)}
}

func weeklyIn(zone string) object {
	return object{"type": "weekly", "days": []string{"sun", "mon"}, "startTime": "02:00", "durationMinutes": 60, "timeZone": zone}
}

// tagged creates a push monitor, which stays pending without a signal.
func (c *client) tagged(name string, tags ...string) int64 {
	c.t.Helper()
	var m Monitor
	if res := c.do("POST", "/monitors", object{"name": name, "type": "push", "push": object{}, "tags": append([]string{}, tags...)}, &m); res.StatusCode != 201 {
		c.t.Fatalf("create %s = %d", name, res.StatusCode)
	}
	return m.Id
}

func TestMaintenanceCRUD(t *testing.T) {
	c := loggedIn(t)
	one, two := c.tagged("one", "db"), c.tagged("two")
	inWindow := func(id int64) string {
		t.Helper()
		m, _ := c.monitor(id)
		i := slices.IndexFunc(c.list(), func(m MonitorSummary) bool { return m.Id == id })
		row := c.list()[i].Maintenance
		if (row == nil) != (m.Maintenance == nil) || row != nil && *row != *m.Maintenance {
			t.Errorf("monitor %d: %+v in the list, %+v by itself", id, row, m.Maintenance)
		}
		if row == nil {
			return "none"
		}
		return fmt.Sprintf("%s active=%v", row.Name, row.Active)
	}
	expect := func(step, first, second string) {
		t.Helper()
		if a, b := inWindow(one), inWindow(two); a != first || b != second {
			t.Errorf("%s: %q and %q, want %q and %q", step, a, b, first, second)
		}
	}
	now := time.Now().Truncate(time.Millisecond)
	expect("before", "none", "none")

	var tag, all, w MaintenanceWindow
	if res := c.do("POST", "/maintenance", object{"name": "db work", "note": "disk", "target": object{"type": "tag", "tag": "db"}, "schedule": onceFrom(now, now.Add(time.Hour))}, &tag); res.StatusCode != 201 {
		t.Fatalf("create = %d", res.StatusCode)
	}
	if tag.State != WindowActive || tag.Current == nil || !tag.Current.EndsAt.Equal(now.Add(time.Hour)) || tag.Next != nil || tag.Note != "disk" || *tag.Target.Tag != "db" || tag.Target.MonitorIds != nil {
		t.Errorf("created = %+v", tag)
	}
	expect("tag", "db work active=true", "none")

	if res := c.do("POST", "/maintenance", object{"name": "weekly", "target": object{"type": "all"}, "schedule": weeklyIn("Asia/Bangkok")}, &all); res.StatusCode != 201 {
		t.Fatalf("create weekly = %d", res.StatusCode)
	}
	if s := all.Schedule; s.Type != ScheduleWeekly || !slices.Equal(*s.Days, []MaintenanceScheduleDays{"mon", "sun"}) || *s.StartTime != "02:00" || *s.TimeZone != "Asia/Bangkok" || s.EndDate != nil {
		t.Errorf("weekly schedule = %+v", s)
	}
	// Outside its hour, which the test may run in.
	if all.State == WindowUpcoming {
		expect("weekly for all", "db work active=true", "weekly active=false")
		m, _ := c.monitor(two)
		if m.Maintenance == nil || !m.Maintenance.StartsAt.Equal(all.Next.StartsAt) || !m.Maintenance.Until.Equal(all.Next.EndsAt) || m.Maintenance.WindowId != all.Id {
			t.Errorf("upcoming = %+v, want %+v", m.Maintenance, all.Next)
		}
	}
	if res := c.do("DELETE", fmt.Sprintf("/maintenance/%d", all.Id), nil, nil); res.StatusCode != 204 {
		t.Errorf("delete = %d", res.StatusCode)
	}

	// Other tags count at once, and so does another target.
	if m, _ := c.monitor(two); m.Maintenance != nil {
		t.Errorf("after the delete = %+v", m.Maintenance)
	}
	c.do("PUT", fmt.Sprintf("/monitors/%d", two), object{"name": "two", "type": "push", "push": object{}, "tags": []string{"db"}}, nil)
	expect("tagged later", "db work active=true", "db work active=true")
	path := fmt.Sprintf("/maintenance/%d", tag.Id)
	if res := c.do("PUT", path, object{"name": "chosen", "target": object{"type": "monitors", "monitorIds": []int64{two}}, "schedule": onceFrom(now, now.Add(time.Hour))}, &w); res.StatusCode != 200 || w.Note != "" || !slices.Equal(*w.Target.MonitorIds, []int64{two}) || w.Target.Tag != nil {
		t.Errorf("update = %d %+v", res.StatusCode, w)
	}
	expect("another target", "none", "chosen active=true")

	c.do("POST", fmt.Sprintf("/monitors/%d/pause", two), nil, nil)
	expect("paused", "none", "none")
	c.do("POST", fmt.Sprintf("/monitors/%d/resume", two), nil, nil)

	// End now, twice.
	for range 2 {
		var ended MaintenanceWindow
		if res := c.do("POST", path+"/end", nil, &ended); res.StatusCode != 200 || ended.State != WindowPast || ended.Schedule.EndsAt.After(time.Now()) || w.Id != ended.Id {
			t.Errorf("end = %d %+v", res.StatusCode, ended)
		}
	}
	expect("ended", "none", "none")

	// The window outlives its last monitor, and covers nothing then.
	c.do("DELETE", fmt.Sprintf("/monitors/%d", two), nil, nil)
	if res := c.do("GET", path, nil, &w); res.StatusCode != 200 || w.Target.Type != TargetMonitors || w.Target.MonitorIds == nil || len(*w.Target.MonitorIds) != 0 {
		t.Errorf("without its monitor = %d %+v", res.StatusCode, w)
	}
	var list ListMaintenance200JSONResponse
	if c.do("GET", "/maintenance", nil, &list); len(list.Items) != 1 || list.Items[0].Id != tag.Id {
		t.Errorf("list = %+v", list.Items)
	}

	body := object{"name": "x", "target": object{"type": "all"}, "schedule": weeklyIn("UTC")}
	for _, r := range [][2]string{{"GET", ""}, {"PUT", ""}, {"DELETE", ""}, {"POST", "/end"}} {
		var in any
		if r[0] == "PUT" {
			in = body
		}
		if res := c.do(r[0], "/maintenance/999"+r[1], in, nil); res.StatusCode != 404 {
			t.Errorf("%s /maintenance/999%s = %d, want 404", r[0], r[1], res.StatusCode)
		}
	}
}

func TestStartMaintenance(t *testing.T) {
	c := loggedIn(t)
	one, two := c.tagged("one"), c.tagged("two")
	var w MaintenanceWindow
	before := time.Now()
	if res := c.do("POST", "/maintenance/start", object{"monitorIds": []int64{one, two}, "minutes": 15}, &w); res.StatusCode != 201 {
		t.Fatalf("start = %d", res.StatusCode)
	}
	if w.State != WindowActive || w.Name == "" || w.Current.EndsAt.Sub(w.Current.StartsAt) != 15*time.Minute || w.Current.StartsAt.Before(before.Truncate(time.Millisecond)) || len(*w.Target.MonitorIds) != 2 {
		t.Errorf("started = %+v", w)
	}
	var p Problem
	if res := c.do("POST", "/maintenance/start", object{"monitorIds": []int64{one, 999}, "minutes": 15}, &p); res.StatusCode != 422 || p.Errors == nil || (*p.Errors)[0].Field != "monitorIds.1" {
		t.Errorf("unknown monitor = %d %+v", res.StatusCode, p)
	}
}

func TestMaintenanceValidation(t *testing.T) {
	c := loggedIn(t)
	id := c.tagged("one")
	now := time.Now()
	all := object{"type": "all"}
	with := func(base object, key string, v any) object {
		o := object{}
		for k, v := range base {
			o[k] = v
		}
		if o[key] = v; v == nil {
			delete(o, key)
		}
		return o
	}
	once, weekly := onceFrom(now, now.Add(time.Hour)), weeklyIn("Asia/Bangkok")
	for _, tt := range []struct {
		name             string
		target, schedule object
		field            string // "" when accepted
	}{
		{"tag without one", object{"type": "tag"}, once, "target.tag"},
		{"monitors without one", object{"type": "monitors", "monitorIds": []int64{}}, once, "target.monitorIds"},
		{"unknown monitor", object{"type": "monitors", "monitorIds": []int64{id, 77}}, once, "target.monitorIds.1"},
		{"all with a tag", object{"type": "all", "tag": "x"}, once, "target.tag"},
		{"no start", all, with(once, "startsAt", nil), "schedule.startsAt"},
		{"once with days", all, with(once, "days", []string{"sun"}), "schedule.days"},
		{"once with an end date", all, with(once, "endDate", "2990-01-01"), "schedule.endDate"},
		{"59 seconds", all, onceFrom(now, now.Add(59*time.Second)), "schedule.endsAt"},
		{"1 minute", all, onceFrom(now, now.Add(time.Minute)), ""},
		{"end before the start", all, onceFrom(now.Add(time.Hour), now), "schedule.endsAt"},
		{"7 days", all, onceFrom(now, now.Add(7*24*time.Hour)), ""},
		{"longer", all, onceFrom(now, now.Add(7*24*time.Hour+time.Second)), "schedule.endsAt"},
		{"over already", all, onceFrom(now.Add(-2*time.Hour), now.Add(-time.Hour)), "schedule.endsAt"},
		{"weekly without a zone", all, with(weekly, "timeZone", nil), "schedule.timeZone"},
		{"a zone in another case", all, with(weekly, "timeZone", "asia/bangkok"), "schedule.timeZone"},
		{"no such zone", all, with(weekly, "timeZone", "Asia/Nowhere"), "schedule.timeZone"},
		{"the zone of the server", all, with(weekly, "timeZone", "Local"), "schedule.timeZone"},
		{"no days", all, with(weekly, "days", []string{}), "schedule.days"},
		{"no such time", all, with(weekly, "startTime", "24:00"), "schedule.startTime"},
		{"over a day", all, with(weekly, "durationMinutes", 1441), "schedule.durationMinutes"},
		{"a day", all, with(weekly, "durationMinutes", 1440), ""},
		{"no such date", all, with(weekly, "endDate", "2990-02-30"), "schedule.endDate"},
		{"no day left", all, with(weekly, "endDate", "2020-01-01"), "schedule.endDate"},
	} {
		var p Problem
		res := c.do("POST", "/maintenance", object{"name": "w", "target": tt.target, "schedule": tt.schedule}, &p)
		if tt.field == "" && res.StatusCode != 201 || tt.field != "" && (res.StatusCode != 422 || p.Errors == nil || (*p.Errors)[0].Field != tt.field) {
			t.Errorf("%s = %d %+v, want field %q", tt.name, res.StatusCode, p.Errors, tt.field)
		}
	}

	var w MaintenanceWindow
	if c.do("POST", "/maintenance", object{"name": " w ", "target": all, "schedule": once}, &w); w.Name != "w" {
		t.Errorf("name = %q, want it trimmed", w.Name)
	}
	blank := object{"name": " \t", "target": all, "schedule": once}
	for _, r := range []struct {
		method, path string
		body         object
	}{
		{"POST", "/maintenance", blank},
		{"PUT", fmt.Sprintf("/maintenance/%d", w.Id), blank},
		{"POST", "/maintenance/start", object{"name": " \t", "monitorIds": []int64{id}, "minutes": 5}},
	} {
		var p Problem
		if res := c.do(r.method, r.path, r.body, &p); res.StatusCode != 422 || p.Errors == nil || (*p.Errors)[0].Field != "name" {
			t.Errorf("%s %s with a blank name = %d %+v", r.method, r.path, res.StatusCode, p.Errors)
		}
	}
}

// Another name keeps an occurrence that somebody ended ended; another time starts it again.
func TestEndedWeeklyStaysEnded(t *testing.T) {
	c := loggedIn(t)
	now := time.Now().UTC()
	body := func(name string, minutes int) object {
		return object{"name": name, "target": object{"type": "all"}, "schedule": object{"type": "weekly", "timeZone": "UTC", "durationMinutes": minutes,
			"startTime": now.Add(-time.Minute).Format("15:04"), "days": []string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"}}}
	}
	var w MaintenanceWindow
	c.do("POST", "/maintenance", body("a", 600), &w)
	path := fmt.Sprintf("/maintenance/%d", w.Id)
	if w.State != WindowActive {
		t.Fatalf("created = %+v", w)
	}
	if c.do("POST", path+"/end", nil, &w); w.State != WindowUpcoming || w.Current != nil || w.Next == nil {
		t.Errorf("ended = %+v", w)
	}
	if c.do("PUT", path, body("b", 600), &w); w.State != WindowUpcoming || w.Name != "b" {
		t.Errorf("renamed = %+v", w)
	}
	if c.do("PUT", path, body("b", 601), &w); w.State != WindowActive {
		t.Errorf("with another length = %+v", w)
	}
}

// The whole way: checks, page, metrics, live stream and alerts, with the real clock.
func TestMaintenanceEndToEnd(t *testing.T) {
	var down atomic.Bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if down.Load() {
			w.WriteHeader(500)
		}
	}))
	defer target.Close()
	c := loggedIn(t)
	hook := c.webhook("one")
	var m Monitor
	if res := c.do("POST", "/monitors", object{"name": "web", "type": "http", "retries": 0, "notificationIds": []int64{hook}, "http": object{"url": target.URL}}, &m); res.StatusCode != 201 {
		t.Fatalf("create = %d", res.StatusCode)
	}
	waitFor(t, "up", func() bool { m, _ := c.monitor(m.Id); return m.Status == Up })
	key := newKey(t, c, object{"name": "ro", "scope": "read"}).Token
	metric := func(name string) bool {
		_, body := withKey(t, c, "GET", "/metrics", key)
		return strings.Contains(body, fmt.Sprintf(`%s{id="%d",name="web",type="http"} 1`, name, m.Id))
	}
	alerts := func() (n int) {
		if err := c.store().R.QueryRow("SELECT count(*) FROM notify_jobs").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	events := c.stream(t)

	var w MaintenanceWindow
	c.do("POST", "/maintenance/start", object{"monitorIds": []int64{m.Id}, "minutes": 5}, &w)
	var e MonitorUpdatedEvent
	for e.Monitor.Maintenance == nil { // the first check can still be on its way
		next(t, events, eventMonitorUpdated, &e)
	}
	if !e.Monitor.Maintenance.Active || e.Monitor.Status != Up {
		t.Errorf("event at the start = %+v", e.Monitor)
	}
	if !metric("noct_monitor_up") || !metric("noct_monitor_maintenance") {
		t.Error("metrics: a healthy monitor in maintenance is up and in maintenance")
	}

	// A resume checks at once, so the test need not wait for the interval.
	down.Store(true)
	c.do("POST", fmt.Sprintf("/monitors/%d/pause", m.Id), nil, nil)
	c.do("POST", fmt.Sprintf("/monitors/%d/resume", m.Id), nil, nil)
	waitFor(t, "maintenance", func() bool { m, _ := c.monitor(m.Id); return m.Status == Maintenance })
	if metric("noct_monitor_up") || !metric("noct_monitor_maintenance") {
		t.Error("metrics: a failing monitor in maintenance is not up")
	}
	if n := alerts(); n != 0 {
		t.Errorf("%d alerts in the window", n)
	}

	c.do("POST", fmt.Sprintf("/maintenance/%d/end", w.Id), nil, nil)
	waitFor(t, "down", func() bool { m, _ := c.monitor(m.Id); return m.Status == Down })
	if n := alerts(); n > 1 { // 0 when it was already delivered
		t.Errorf("%d alerts after the window, want 1", n)
	}
	var incidents ListIncidents200JSONResponse
	if c.do("GET", "/incidents", nil, &incidents); len(incidents.Items) != 1 || !incidents.Items[0].StartedAt.After(*w.Schedule.StartsAt) {
		t.Errorf("incidents = %+v", incidents.Items)
	}
	if metric("noct_monitor_maintenance") {
		t.Error("metrics: still in maintenance after the end")
	}
}
