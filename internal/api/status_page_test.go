package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/store"
)

const publicURL = "/public/status"

func publicEntry(id int64, name string) object { return object{"monitorId": id, "displayName": name} }

// publish turns the page on with these entries.
func (c *client) publish(entries ...object) {
	c.t.Helper()
	if res := c.do("PUT", "/status-page", object{"enabled": true, "title": "Service status", "entries": append([]object{}, entries...)}, nil); res.StatusCode != 200 {
		c.t.Fatalf("publish = %d", res.StatusCode)
	}
}

// anonymous sends a request without any credential or header of the web UI.
func anonymous(t *testing.T, c *client, method, path string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest(method, c.srv.URL+basePath+path, nil)
	res, err := c.srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res, string(b)
}

func (c *client) setStatus(id int64, status string) {
	c.t.Helper()
	if _, err := c.store().W.Exec("UPDATE monitors SET status = ? WHERE id = ?", status, id); err != nil {
		c.t.Fatal(err)
	}
}

func (c *client) hourly(id int64, at time.Time, up, down, maint int) {
	c.t.Helper()
	if _, err := c.store().W.Exec("INSERT INTO heartbeats_1h (monitor_id, bucket, up, down, maintenance) VALUES (?, ?, ?, ?, ?)",
		id, floorMs(at, time.Hour), up, down, maint); err != nil {
		c.t.Fatal(err)
	}
}

// build is the page at now, without the cache.
func (c *client) build(now time.Time) PublicStatus {
	c.t.Helper()
	page, err := c.server().buildPublicStatus(context.Background(), now)
	if err != nil {
		c.t.Fatal(err)
	}
	return page
}

func TestStatusPageSettings(t *testing.T) {
	c := loggedIn(t)
	one, two := c.tagged("one"), c.tagged("two")

	var page StatusPage
	if res := c.do("GET", "/status-page", nil, &page); res.StatusCode != 200 || page.Enabled || page.Searchable || page.Title != "" || page.Entries == nil || len(page.Entries) != 0 {
		t.Fatalf("before the first change = %d %+v, want it off and empty", res.StatusCode, page)
	}
	in := object{"enabled": true, "title": " T ", "description": "D", "searchable": true,
		"entries": []object{{"monitorId": two, "displayName": " Shop ", "group": "Web"}, publicEntry(one, "Mail")}}
	c.do("PUT", "/status-page", in, nil)
	c.do("GET", "/status-page", nil, &page)
	want := StatusPage{Enabled: true, Title: "T", Description: "D", Searchable: true,
		Entries: []StatusPageEntry{{MonitorId: two, DisplayName: "Shop", Group: "Web"}, {MonitorId: one, DisplayName: "Mail"}}}
	if got := toJSON(t, page); got != toJSON(t, want) {
		t.Errorf("saved = %s, want %s", got, toJSON(t, want))
	}

	for field, body := range map[string]object{
		"title":                 {"enabled": true, "title": " ", "entries": []object{}},
		"entries.0.displayName": {"enabled": true, "title": "x", "entries": []object{publicEntry(one, " ")}},
		"entries.1.monitorId":   {"enabled": true, "title": "x", "entries": []object{publicEntry(one, "a"), publicEntry(one, "b")}},
		"entries.0.monitorId":   {"enabled": true, "title": "x", "entries": []object{publicEntry(999, "a")}},
	} {
		var p Problem
		if res := c.do("PUT", "/status-page", body, &p); res.StatusCode != 422 || p.Errors == nil || (*p.Errors)[0].Field != field {
			t.Errorf("%s: %d %+v, want 422 for that field", field, res.StatusCode, p)
		}
	}
	if c.do("GET", "/status-page", nil, &page); toJSON(t, page) != toJSON(t, want) {
		t.Errorf("a refused change was saved: %+v", page)
	}

	c.do("DELETE", "/monitors/"+itoa(two), nil, nil)
	if got := c.build(time.Now()).Entries; len(got) != 1 || got[0].DisplayName != "Mail" {
		t.Errorf("after its monitor went, the page has %+v", got)
	}

	ro := newKey(t, c, map[string]any{"name": "ro", "scope": "read"}).Token
	if res := bearer(t, c, "GET", basePath+"/status-page", ro); res.StatusCode != 200 {
		t.Errorf("a read-only key reads the settings: %d, want 200", res.StatusCode)
	}
	if res := bearer(t, c, "PUT", basePath+"/status-page", ro); res.StatusCode != 403 {
		t.Errorf("a read-only key changes the settings: %d, want 403", res.StatusCode)
	}
}

// Off, the endpoint must not differ from a path that nobody has heard of, for any method and
// after it has been on. On, only GET and HEAD work.
func TestPublicStatusOff(t *testing.T) {
	c := loggedIn(t)
	same := func(when, method, path string) {
		t.Helper()
		page, body := anonymous(t, c, method, path)
		unknown, wantBody := anonymous(t, c, method, strings.Replace(path, "status", "nobody", 1))
		for _, h := range []http.Header{page.Header, unknown.Header} {
			if len(h.Get("X-Request-Id")) != 16 {
				t.Errorf("X-Request-Id = %q", h.Get("X-Request-Id"))
			}
			h.Del("X-Request-Id")
			h.Del("Date")
		}
		if page.StatusCode != unknown.StatusCode || body != wantBody || !maps.EqualFunc(page.Header, unknown.Header, slices.Equal) {
			t.Errorf("%s: %s %s = %d %s %v, an unknown path = %d %s %v", when, method, path, page.StatusCode, body, page.Header, unknown.StatusCode, wantBody, unknown.Header)
		}
	}
	methods := []string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"}
	for _, when := range []string{"never on", "off again"} {
		for _, m := range methods {
			same(when, m, publicURL)
		}
		same(when, "GET", publicURL+"/")
		same(when, "GET", publicURL+"?x=1")
		c.publish()
		for _, m := range methods[2:] {
			same("on", m, publicURL)
		}
		if res, body := anonymous(t, c, "HEAD", publicURL); res.StatusCode != 200 || body != "" {
			t.Errorf("HEAD = %d %q", res.StatusCode, body)
		}
		c.do("PUT", "/status-page", object{"enabled": false, "title": "x", "entries": []object{}}, nil)
	}
}

func TestPublicStatusHeaders(t *testing.T) {
	c := loggedIn(t)
	c.publish(publicEntry(c.tagged("one"), "Shop"))
	res, body := anonymous(t, c, "GET", publicURL)
	for name, want := range map[string]string{"Content-Type": "application/json", "Cache-Control": "public, max-age=15", "X-Robots-Tag": "noindex", "Set-Cookie": ""} {
		if got := res.Header.Get(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	var asAdmin json.RawMessage
	if in := c.do("GET", publicURL, nil, &asAdmin); in.Header.Get("Set-Cookie") != "" || string(asAdmin) != body {
		t.Errorf("with a session = %s, without = %s", asAdmin, body)
	}
	if in := bearer(t, c, "GET", basePath+publicURL, "noct_wrong"); in.StatusCode != 200 {
		t.Errorf("with a wrong key = %d, want 200", in.StatusCode)
	}
	c.do("PUT", "/status-page", object{"enabled": true, "searchable": true, "title": "x", "entries": []object{}}, nil)
	if res, _ := anonymous(t, c, "GET", publicURL); res.Header.Values("X-Robots-Tag") != nil {
		t.Error("noindex on a page that may be listed")
	}
}

// Everything in openapi.yaml that is not on this list, also what is added later, must answer 401.
func TestOnlyTheseOperationsArePublic(t *testing.T) {
	c := loggedIn(t)
	c.publish()
	public := []string{"GetHealth", "GetPublicStatus", "Login", "PushHeartbeat", "PushHeartbeatPost", "Setup"}
	if got := slices.Sorted(maps.Keys(publicOperations)); !slices.Equal(got, public) {
		t.Errorf("public operations = %q, want %q: think about a visitor before adding one", got, public)
	}
	spec, err := GetSwagger()
	if err != nil {
		t.Fatal(err)
	}
	anon, checked := newClient(t, c.srv), 0
	for path, item := range spec.Paths.Map() {
		for method, op := range item.Operations() {
			if free := op.Security != nil && len(*op.Security) == 0; free != slices.Contains(public, op.OperationID) {
				t.Errorf("%s %s: openapi.yaml says public = %v", method, path, free)
			}
			if slices.Contains(public, op.OperationID) {
				continue
			}
			checked++
			if res := anon.do(method, pathParam.ReplaceAllString(path, "1"), nil, nil); res.StatusCode != 401 {
				t.Errorf("%s %s without a login = %d, want 401", method, path, res.StatusCode)
			}
		}
	}
	if checked < 30 {
		t.Errorf("only %d operations checked", checked)
	}
}

// Everything about a monitor that a visitor must not learn has a marker in it. seedMarked returns
// two monitors: one for the page, one that is not on it.
func seedMarked(t *testing.T, c *client) (listed, unlisted int64) {
	t.Helper()
	const m = "zqmarker"
	var channel Notification
	if res := c.do("POST", "/notifications", object{"name": m + "-channel", "type": "webhook", "webhook": object{"url": "http://127.0.0.1:1/" + m}}, &channel); res.StatusCode != 201 {
		t.Fatalf("channel = %d", res.StatusCode)
	}
	ids := make([]int64, 2)
	for i := range ids {
		var mon Monitor
		if res := c.do("POST", "/monitors", object{"name": m + "-name", "type": "http", "intervalSeconds": 7777, "tags": []string{m + "-tag"}, "notificationIds": []int64{channel.Id},
			"http": object{"url": "http://" + m + ".invalid:47811/" + m, "keyword": m, "headers": object{"X-" + m: m}}}, &mon); res.StatusCode != 201 {
			t.Fatalf("monitor = %d", res.StatusCode)
		}
		ids[i] = mon.Id
		db := c.store().W
		now := time.Now()
		for _, q := range []string{
			"UPDATE monitors SET cert_issuer = 'zqmarker-ca', auto_containers = '[\"zqmarker-container\"]' WHERE id = ?1",
			"INSERT INTO status_changes (monitor_id, time, status, previous_status, message) VALUES (?1, 1, 'down', 'up', 'zqmarker-error 503')",
			"INSERT INTO heartbeats_raw (monitor_id, time, status, response_ms, message, retries, down_count) VALUES (?1, 1, 'down', 48123, 'zqmarker-error 503', 0, 0)",
		} {
			if _, err := db.Exec(q, mon.Id); err != nil {
				t.Fatalf("%s: %v", q, err)
			}
		}
		if _, err := db.Exec("INSERT INTO heartbeats_1h (monitor_id, bucket, up, down, maintenance, avg_ms, min_ms, max_ms) VALUES (?, ?, 5, 5, 0, 48123, 48123, 48123)", mon.Id, floorMs(now.Add(-48*time.Hour), time.Hour)); err != nil {
			t.Fatal(err)
		}
		if err := c.store().EndIncident(context.Background(), store.EndIncidentParams{MonitorID: mon.Id, At: now.UnixMilli()}); err != nil {
			t.Fatal(err)
		}
		if err := c.store().StartIncident(context.Background(), store.StartIncidentParams{MonitorID: mon.Id, StartedAt: now.Add(-time.Hour).UnixMilli(), Cause: new(m + "-error 503")}); err != nil {
			t.Fatal(err)
		}
	}
	// One window for both, one for the unlisted monitor alone.
	for _, target := range [][]int64{ids, ids[1:]} {
		if res := c.do("POST", "/maintenance", object{"name": m + "-window", "note": m + "-note", "target": object{"type": "monitors", "monitorIds": target},
			"schedule": onceFrom(time.Now().Add(time.Hour), time.Now().Add(2*time.Hour))}, nil); res.StatusCode != 201 {
			t.Fatalf("window = %d", res.StatusCode)
		}
	}
	return ids[0], ids[1]
}

func TestPublicStatusLeaksNothing(t *testing.T) {
	c := loggedIn(t)
	c.server().Version = "9.8.7-zqmarker"
	for range 40 { // so that the id of a monitor is no number that occurs by chance
		c.do("DELETE", "/monitors/"+itoa(c.tagged("x")), nil, nil)
	}
	listed, _ := seedMarked(t, c)
	c.publish(publicEntry(listed, "Shop"))

	res, body := anonymous(t, c, "GET", publicURL)
	var page PublicStatus
	if err := json.Unmarshal([]byte(body), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Entries) != 1 || len(page.Incidents) == 0 || len(page.Maintenance) != 1 || page.Entries[0].UptimePercent == nil {
		t.Fatalf("the page lacks what the test is about: %s", body)
	}
	head, _ := anonymous(t, c, "HEAD", publicURL)
	off, offBody := anonymous(t, c, "POST", publicURL)
	for _, r := range []*http.Response{res, head, off} {
		r.Header.Del("X-Request-Id") // random
	}
	all := strings.ToLower(body + offBody + toJSON(t, res.Header) + toJSON(t, head.Header) + toJSON(t, off.Header))
	for _, marker := range []string{"zqmarker", ".invalid", "47811", "7777", "48123", "9.8.7", "admin", "127.0.0.1", "http"} {
		if strings.Contains(strings.ReplaceAll(all, "application/problem+json", ""), marker) {
			t.Errorf("a public answer has %q in it: %s", marker, all)
		}
	}

	// The whole of what is public. Think about a visitor before adding to it.
	want := []string{"description", "entries", "entries.days", "entries.displayName", "entries.group", "entries.status", "entries.uptimePercent",
		"firstDay", "incidents", "incidents.durationMinutes", "incidents.endedAt", "incidents.entry", "incidents.startedAt",
		"maintenance", "maintenance.active", "maintenance.endsAt", "maintenance.entries", "maintenance.startsAt", "status", "title", "updatedAt"}
	var tree any
	_ = json.Unmarshal([]byte(body), &tree)
	got := map[string]bool{}
	var walk func(v any, prefix string)
	walk = func(v any, prefix string) {
		switch v := v.(type) {
		case []any:
			for _, x := range v {
				walk(x, prefix)
			}
		case object:
			for k, x := range v {
				got[prefix+k] = true
				walk(x, prefix+k+".")
			}
		}
	}
	walk(tree, "")
	if keys := slices.Sorted(maps.Keys(got)); !slices.Equal(keys, want) {
		t.Errorf("public fields = %q, want %q", keys, want)
	}
}

func TestPublicStatusHidesUnlisted(t *testing.T) {
	c := loggedIn(t)
	listed, unlisted := seedMarked(t, c)
	c.publish(publicEntry(listed, "Shop"))
	now := time.Now()
	with := toJSON(t, c.build(now))
	c.do("DELETE", "/monitors/"+itoa(unlisted), nil, nil)
	if without := toJSON(t, c.build(now)); with != without {
		t.Errorf("a monitor that is not on the page changes it:\n%s\n%s", with, without)
	}
}

func TestPublicStatusContent(t *testing.T) {
	c := loggedIn(t)
	now := time.Now()
	names := []string{"up", "down", "in window", "paused", "new", "retrying"}
	ids := map[string]int64{}
	var entries []object
	for _, n := range names {
		ids[n] = c.tagged("internal " + n)
		entries = append(entries, publicEntry(ids[n], n))
	}
	c.publish(entries...)
	statuses := func() []PublicStatusEntryStatus {
		var out []PublicStatusEntryStatus
		for _, e := range c.build(now).Entries {
			out = append(out, e.Status)
		}
		return out
	}
	if res := c.do("POST", "/maintenance/start", object{"monitorIds": []int64{ids["in window"]}, "minutes": 30}, nil); res.StatusCode != 201 {
		t.Fatal(res.StatusCode)
	}
	now = time.Now()
	c.setStatus(ids["up"], "up")
	c.setStatus(ids["down"], "down")
	c.setStatus(ids["in window"], "down")
	c.setStatus(ids["paused"], "paused")
	if err := c.store().InsertStatusChange(context.Background(), store.InsertStatusChangeParams{MonitorID: ids["retrying"], Time: 1, Status: "up"}); err != nil {
		t.Fatal(err)
	}
	if got, want := statuses(), []PublicStatusEntryStatus{EntryOperational, EntryDown, EntryMaintenance, EntryNotMonitored, EntryUnknown, EntryOperational}; !slices.Equal(got, want) {
		t.Errorf("statuses = %v, want %v", got, want)
	}
	// A check that could not tell leaves the status as it was: the page must not go on saying
	// that the service works. One that is down or in a window stays that.
	for _, n := range []string{"up", "down", "in window", "paused", "retrying"} {
		if _, err := c.store().W.Exec("INSERT INTO heartbeats_raw (monitor_id, time, status, retries, down_count) VALUES (?, ?, 'unknown', 0, 0)", ids[n], now.UnixMilli()); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := statuses(), []PublicStatusEntryStatus{EntryUnknown, EntryDown, EntryMaintenance, EntryNotMonitored, EntryUnknown, EntryUnknown}; !slices.Equal(got, want) {
		t.Errorf("statuses after checks that could not tell = %v, want %v", got, want)
	}
	if _, err := c.store().W.Exec("DELETE FROM heartbeats_raw WHERE status = 'unknown'"); err != nil {
		t.Fatal(err)
	}

	// Days: the first of the strip and the one before it, and three in between. The page is
	// built at noon, so that today is half a day.
	q := c.store().Queries
	today := now.UTC().Truncate(oneDay)
	noon := today.Add(12 * time.Hour)
	day := func(n int) time.Time { return today.AddDate(0, 0, n-89) }
	c.hourly(ids["up"], today, 1999, 1, 0)                 // a failed check without an outage
	c.hourly(ids["up"], today.AddDate(0, 0, -1), 0, 0, 60) // only checks in maintenance
	c.hourly(ids["up"], day(87), 1, 0, 0)
	c.hourly(ids["up"], day(50), 1, 0, 0)
	c.hourly(ids["up"], day(49), 1, 0, 0)
	c.hourly(ids["up"], day(40), 1, 0, 0)
	c.hourly(ids["up"], day(0), 30, 30, 500)
	c.hourly(ids["up"], day(-1), 0, 1000, 0)
	outage(t, q, ids["up"], day(-1).Add(time.Hour), day(0).Add(3*time.Hour))                              // 3 hours of the first day
	outage(t, q, ids["up"], day(40).Add(time.Hour+10*time.Second), day(40).Add(time.Hour+20*time.Second)) // less than a minute
	outage(t, q, ids["up"], day(49).Add(23*time.Hour), day(50).Add(30*time.Minute))                       // an hour, then half an hour
	outage(t, q, ids["up"], day(60), day(61))                                                             // a day without any result
	page := c.build(now)
	half := c.build(noon)
	e := half.Entries[0]
	// A day counts when it or the day before has a result.
	want := map[int]PublicStatusDay{0: DayDown, 1: DayOperational, 40: DayPartial, 41: DayOperational, 49: DayPartial, 50: DayPartial,
		51: DayOperational, 87: DayOperational, 88: DayOperational, 89: DayOperational}
	for n, d := range e.Days {
		if w, ok := want[n]; ok != (d != nil) || ok && *d != w {
			t.Errorf("day %d = %s, want %q (%v)", n, toJSON(t, d), w, ok)
		}
	}
	// 9.5 days, of which 3 h, 1 min, 1 h and 30 min were in an outage.
	if e.UptimePercent == nil || *e.UptimePercent != 98 || half.Entries[1].UptimePercent != nil {
		t.Errorf("uptime = %s and %s, want 98 and null", toJSON(t, e.UptimePercent), toJSON(t, half.Entries[1].UptimePercent))
	}
	if len(e.Days) != 90 {
		t.Errorf("%d days", len(e.Days))
	}
	if got, want := page.FirstDay.String(), today.AddDate(0, 0, -89).Format(time.DateOnly); got != want {
		t.Errorf("first day = %s, want %s", got, want)
	}
	if len(page.Maintenance) != 1 || !page.Maintenance[0].Active || !slices.Equal(page.Maintenance[0].Entries, []int{2}) {
		t.Errorf("maintenance = %+v", page.Maintenance)
	}

	// Incidents: one that is over, those from too long ago, one that goes on since before.
	outage(t, q, ids["up"], now.Truncate(time.Hour).Add(-2*time.Hour+20*time.Second), now.Truncate(time.Hour).Add(-time.Hour+50*time.Second))
	if err := q.StartIncident(context.Background(), store.StartIncidentParams{MonitorID: ids["down"], StartedAt: now.Add(-30 * oneDay).UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	in := c.build(now).Incidents
	if len(in) != 2 || in[0].Entry != 1 || in[0].EndedAt != nil || in[0].DurationMinutes < 30*24*60 ||
		in[1].Entry != 0 || in[1].DurationMinutes != 60 || in[1].StartedAt.Second() != 0 || in[1].EndedAt.Second() != 0 {
		t.Errorf("incidents = %s", toJSON(t, in))
	}
}

func TestPublicOverall(t *testing.T) {
	for want, statuses := range map[PublicStatusStatus][][]PublicStatusEntryStatus{
		PageOperational: {{EntryOperational}, {EntryOperational, EntryNotMonitored}},
		PageDown:        {{EntryMaintenance, EntryDown, EntryUnknown}},
		PageMaintenance: {{EntryOperational, EntryUnknown, EntryMaintenance}},
		PageUnknown:     {{}, {EntryNotMonitored}, {EntryOperational, EntryUnknown}},
	} {
		for _, list := range statuses {
			entries := make([]PublicStatusEntry, len(list))
			for i, s := range list {
				entries[i].Status = s
			}
			if got := publicOverall(entries); got != want {
				t.Errorf("%v = %s, want %s", list, got, want)
			}
		}
	}
}

// Any number of visitors cause one set of queries per period; a change shows at once.
func TestPublicStatusCache(t *testing.T) {
	c := loggedIn(t)
	id := c.tagged("one")
	c.publish(publicEntry(id, "Shop"))
	s, start := c.server(), time.Now()
	updated := func(at time.Time) string {
		body, _, err := s.publicStatus(context.Background(), at)
		var page PublicStatus
		if err != nil || json.Unmarshal(body, &page) != nil {
			t.Errorf("page = %s, %v", body, err)
		}
		return page.UpdatedAt.Format(time.RFC3339Nano) // one for each time it is worked out
	}
	var mu sync.Mutex
	seen := map[string]bool{}
	var wg sync.WaitGroup
	for i := range 200 {
		wg.Go(func() {
			at := updated(start.Add(time.Duration(i) * time.Millisecond))
			mu.Lock()
			defer mu.Unlock()
			seen[at] = true
		})
	}
	wg.Wait()
	if len(seen) != 1 {
		t.Errorf("worked out %d times for 200 visitors, want once", len(seen))
	}
	if later := updated(start.Add(publicStatusTTL + time.Second)); seen[later] {
		t.Error("the page is still the old one after the period")
	}
	c.publish(publicEntry(id, "Renamed"))
	if _, body := anonymous(t, c, "GET", publicURL); !strings.Contains(body, "Renamed") {
		t.Errorf("a change does not show: %s", body)
	}
}

// A visitor must not learn the check interval. The page is the same whether a day had four checks
// or thousands, and however many of them failed without an outage: nothing on it moves with a
// single check.
func TestPublicStatusHidesCheckCounts(t *testing.T) {
	c := loggedIn(t)
	id := c.tagged("counted")
	c.publish(publicEntry(id, "Shop"))
	now := time.Now().UTC().Truncate(oneDay).Add(12 * time.Hour)
	outage(t, c.store().Queries, id, now.Add(-3*time.Hour), now.Add(-2*time.Hour))
	pages := map[string]bool{}
	for _, n := range [][2]int{{3, 1}, {4, 1}, {10, 1}, {11, 1}, {666, 1}, {667, 1}, {4000, 1}, {4000, 300}, {1, 0}} {
		if _, err := c.store().W.Exec("DELETE FROM heartbeats_1h"); err != nil {
			t.Fatal(err)
		}
		c.hourly(id, now.Add(-3*time.Hour), n[0], n[1], 0)
		c.hourly(id, now.Add(-30*time.Hour), n[0], 0, 0)
		pages[toJSON(t, c.build(now))] = true
	}
	if len(pages) != 1 {
		t.Errorf("the page differs with the number of checks:\n%s", strings.Join(slices.Sorted(maps.Keys(pages)), "\n"))
	}
	for page := range pages {
		if !strings.Contains(page, `"uptimePercent":97.2`) { // 36 hours, one of them in an outage
			t.Errorf("page = %s, want an uptime of 97.2", page)
		}
	}
}

// The first check of a day must not show on the page: a visitor who sees it every day learns how
// often the checks are.
func TestPublicStatusHidesFirstCheckOfDay(t *testing.T) {
	c := loggedIn(t)
	id := c.tagged("daily")
	c.publish(publicEntry(id, "Shop"))
	today := time.Now().UTC().Truncate(oneDay)
	c.hourly(id, today.Add(-3*time.Hour), 1, 0, 0)
	at := today.Add(10 * time.Minute)
	before := toJSON(t, c.build(at))
	c.hourly(id, today, 1, 0, 0)
	if after := toJSON(t, c.build(at)); after != before {
		t.Errorf("the first check of the day changes the page:\n%s\n%s", before, after)
	}
	if !strings.Contains(before, `"uptimePercent":100`) {
		t.Errorf("page = %s, want today counted before its first check", before)
	}
}

// Time in a maintenance window is no downtime, also when the outage began before the window and
// goes on in it.
func TestPublicStatusMaintenanceIsNoDowntime(t *testing.T) {
	c := loggedIn(t)
	id := c.tagged("worked on")
	c.publish(publicEntry(id, "Shop"))
	now := time.Now()
	start := now.Add(-time.Hour).Truncate(time.Minute)
	if err := c.store().StartIncident(context.Background(), store.StartIncidentParams{MonitorID: id, StartedAt: start.UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	c.hourly(id, now, 1, 1, 0)
	c.hourly(id, now.Add(24*time.Hour), 1, 1, 0)
	later := now.Add(6 * time.Hour)
	plain := c.build(later)
	if got := plain.Incidents[0].DurationMinutes; got != int(later.Truncate(time.Minute).Add(time.Minute).Sub(start).Minutes()) {
		t.Fatalf("an outage of 7 hours has %d minutes", got)
	}
	from, to := now.Add(time.Second).Truncate(time.Second), now.Add(4*time.Hour).Truncate(time.Second)
	if res := c.do("POST", "/maintenance", object{"name": "work", "target": object{"type": "monitors", "monitorIds": []int64{id}}, "schedule": onceFrom(from, to)}, nil); res.StatusCode != 201 {
		t.Fatalf("window = %d", res.StatusCode)
	}
	page := c.build(later)
	want := int((later.Truncate(time.Minute).Add(time.Minute).Sub(start) - to.Sub(from)).Minutes())
	if got := page.Incidents[0].DurationMinutes; got != want || page.Incidents[0].EndedAt != nil || !page.Incidents[0].StartedAt.Equal(start) {
		t.Errorf("incident = %s, want %d minutes: 7 hours without the 4 in the window", toJSON(t, page.Incidents[0]), want)
	}
	if a, b := *plain.Entries[0].UptimePercent, *page.Entries[0].UptimePercent; b <= a {
		t.Errorf("uptime %v with the window, %v without it", b, a)
	}
	// In the window the downtime does not grow.
	in1, in2 := c.build(now.Add(time.Hour)), c.build(now.Add(3*time.Hour))
	if a, b := in1.Incidents[0].DurationMinutes, in2.Incidents[0].DurationMinutes; a != b || a != int(from.Sub(start).Minutes()) {
		t.Errorf("the outage has %d minutes after one hour of the window and %d after three, want %d", a, b, int(from.Sub(start).Minutes()))
	}
}

// What the page says of an outage fits together, also at the edges.
func TestPublicStatusOutageEdges(t *testing.T) {
	c := loggedIn(t)
	id := c.tagged("edgy")
	c.publish(publicEntry(id, "Shop"))
	q := c.store().Queries
	today := time.Now().UTC().Truncate(oneDay)
	c.hourly(id, today.Add(-6*time.Hour), 1, 0, 0)
	// Shorter than a minute: a minute on the list, and in the numbers.
	outage(t, q, id, today.Add(-6*time.Hour+10*time.Second), today.Add(-6*time.Hour+20*time.Second))
	page := c.build(today.Add(time.Hour))
	if in := page.Incidents[0]; in.DurationMinutes != 1 || in.EndedAt == nil || in.EndedAt.Sub(in.StartedAt) != time.Minute {
		t.Errorf("incident = %s, want one minute", toJSON(t, in))
	}
	if d := page.Entries[0].Days[publicDays-2]; d == nil || *d != DayPartial {
		t.Errorf("yesterday = %s, want partial", toJSON(t, d))
	}
	// It goes on over midnight: today is down from its first second.
	if err := q.StartIncident(context.Background(), store.StartIncidentParams{MonitorID: id, StartedAt: today.Add(-time.Hour).UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	for _, after := range []time.Duration{0, time.Second, 5 * time.Second, 59 * time.Second, time.Minute, time.Hour} {
		page := c.build(today.Add(after))
		if d := page.Entries[0].Days[publicDays-1]; d == nil || *d != DayDown {
			t.Errorf("%v after midnight in an outage: today = %s, want down", after, toJSON(t, d))
		}
	}
}

// The work for one answer has a limit, and outages of monitors that are not on the page are not
// read for it.
func TestPublicStatusOutagesAreBounded(t *testing.T) {
	alone(t) // the page has a time limit
	c := loggedIn(t)
	id, other := c.tagged("flapping"), c.tagged("not listed")
	c.publish(publicEntry(id, "Shop"))
	now := time.Now()
	c.hourly(id, now.Add(-10*oneDay), 1, 1, 0)
	if _, err := c.store().W.Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 60000)
		INSERT INTO incidents (monitor_id, started_at, ended_at, alerts_recorded) SELECT ?1, ?2 - i * 120000, ?2 - i * 120000 + 60000, 1 FROM n`, id, now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	rows, err := c.store().StatusPageIncidents(context.Background(), store.StatusPageIncidentsParams{Since: 0, Max: maxPublicOutages})
	if err != nil || len(rows) != maxPublicOutages {
		t.Fatalf("%d outages read, %v, want the limit of %d", len(rows), err, maxPublicOutages)
	}
	with := toJSON(t, c.build(now))
	if _, err := c.store().W.Exec(`INSERT INTO incidents (monitor_id, started_at, ended_at, alerts_recorded) SELECT ?1, started_at, ended_at, 1 FROM incidents`, other); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	if got := toJSON(t, c.build(now)); got != with {
		t.Error("outages of a monitor that is not on the page change it")
	}
	// Under a second without the race detector, about 9 s with it on a slow machine.
	if took := time.Since(began); took > time.Minute {
		t.Errorf("the page took %v", took)
	}
}

// Outages that are a minute on the page each, but fall into the same minute, are one outage
// there: no minute counts twice, and the uptime is never below zero.
func TestPublicStatusJoinsOutagesOfOneMinute(t *testing.T) {
	c := loggedIn(t)
	id := c.tagged("flapping")
	c.publish(publicEntry(id, "Shop"))
	q := c.store().Queries
	today := time.Now().UTC().Truncate(oneDay)
	c.hourly(id, today, 1, 1, 0)
	outage(t, q, id, today.Add(10*time.Second), today.Add(20*time.Second))
	outage(t, q, id, today.Add(50*time.Second), today.Add(80*time.Second))
	page := c.build(today.Add(2*time.Minute - time.Second))
	if len(page.Incidents) != 1 || page.Incidents[0].DurationMinutes != 1 || !page.Incidents[0].EndedAt.Equal(today.Add(time.Minute)) {
		t.Errorf("incidents = %s, want one of a minute", toJSON(t, page.Incidents))
	}
	if got := *page.Entries[0].UptimePercent; got != 50 { // one of the two minutes of today
		t.Errorf("uptime = %v, want 50", got)
	}
	// 20 s down of every 40 s, for six hours: down all that time, as far as the page can say.
	for i := range 539 {
		at := today.Add(time.Hour + time.Duration(i)*40*time.Second)
		outage(t, q, id, at, at.Add(20*time.Second))
	}
	page = c.build(today.Add(8*time.Hour - time.Second))
	if got := *page.Entries[0].UptimePercent; got < 24.5 || got > 25 { // 6 of 8 hours, and a minute
		t.Errorf("uptime = %v, want about 25", got)
	}
	if n := len(page.Incidents); n != 2 {
		t.Errorf("%d incidents, want the first and the six hours as one", n)
	}
}

// With a clock that was set back, outages that lie ahead are not on the page.
func TestPublicStatusClockSetBack(t *testing.T) {
	c := loggedIn(t)
	id := c.tagged("ahead")
	c.publish(publicEntry(id, "Shop"))
	today := time.Now().UTC().Truncate(oneDay)
	c.hourly(id, today, 1, 1, 0)
	outage(t, c.store().Queries, id, today.Add(time.Hour), today.Add(3*time.Hour))
	outage(t, c.store().Queries, id, today.Add(10*time.Minute), today.Add(5*time.Hour))
	page := c.build(today.Add(30*time.Minute - time.Second))
	if got := *page.Entries[0].UptimePercent; got != 33.3 { // 20 of the 30 minutes of today
		t.Errorf("uptime = %v, want 33.3", got)
	}
	if len(page.Incidents) != 1 || page.Incidents[0].DurationMinutes != 20 || !page.Incidents[0].EndedAt.Equal(today.Add(30*time.Minute)) {
		t.Errorf("incidents = %s, want one of 20 minutes that ends with this minute", toJSON(t, page.Incidents))
	}
}

// However many maintenance windows there are, the page lists the next ones only.
func TestPublicStatusMaintenanceIsBounded(t *testing.T) {
	c := loggedIn(t)
	id := c.tagged("worked on")
	c.publish(publicEntry(id, "Shop"))
	now := time.Now()
	for i := range maxPublicMaintenance + 10 {
		from := now.Add(time.Duration(i+1) * time.Hour)
		if res := c.do("POST", "/maintenance", object{"name": "work", "target": object{"type": "monitors", "monitorIds": []int64{id}}, "schedule": onceFrom(from, from.Add(time.Minute))}, nil); res.StatusCode != 201 {
			t.Fatalf("window = %d", res.StatusCode)
		}
	}
	page := c.build(now)
	if n := len(page.Maintenance); n != maxPublicMaintenance {
		t.Fatalf("%d maintenance items, want %d", n, maxPublicMaintenance)
	}
	if first := page.Maintenance[0].StartsAt; first.Sub(now) > time.Hour+time.Second {
		t.Errorf("the first item starts at %v, want the next window", first)
	}
}

// An outage that began before the days of the page is listed with its whole length, so
// maintenance in it counts from its start too.
func TestPublicStatusMaintenanceBeforeTheDays(t *testing.T) {
	c := loggedIn(t)
	id := c.tagged("long down")
	c.publish(publicEntry(id, "Shop"))
	now := time.Now().Add(200 * oneDay).UTC().Truncate(oneDay).Add(12 * time.Hour)
	if err := c.store().StartIncident(context.Background(), store.StartIncidentParams{MonitorID: id, StartedAt: now.Add(-100 * oneDay).UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	c.hourly(id, now, 1, 1, 0)
	plain := c.build(now).Incidents[0].DurationMinutes
	for _, ago := range []time.Duration{95 * oneDay, 80 * oneDay} {
		from := now.Add(-ago)
		if res := c.do("POST", "/maintenance", object{"name": "work", "target": object{"type": "monitors", "monitorIds": []int64{id}}, "schedule": onceFrom(from, from.Add(2*oneDay))}, nil); res.StatusCode != 201 {
			t.Fatalf("window = %d", res.StatusCode)
		}
		plain -= 2 * 24 * 60
		if got := c.build(now).Incidents[0].DurationMinutes; got != plain {
			t.Errorf("with 2 days of maintenance %v ago, the outage has %d minutes, want %d", ago, got, plain)
		}
	}
}

// In an outage that has lasted more than a year, maintenance of the last 366 days is left out.
func TestPublicStatusMaintenanceLongAgo(t *testing.T) {
	c := loggedIn(t)
	id := c.tagged("down for ever")
	c.publish(publicEntry(id, "Shop"))
	now := time.Now().Add(500 * oneDay).UTC().Truncate(oneDay).Add(12 * time.Hour)
	if err := c.store().StartIncident(context.Background(), store.StartIncidentParams{MonitorID: id, StartedAt: now.Add(-400 * oneDay).UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	c.hourly(id, now, 1, 1, 0)
	want := 400*24*60 + 1
	for _, ago := range []time.Duration{380 * oneDay, 300 * oneDay} {
		from := now.Add(-ago)
		if res := c.do("POST", "/maintenance", object{"name": "work", "target": object{"type": "monitors", "monitorIds": []int64{id}}, "schedule": onceFrom(from, from.Add(2*oneDay))}, nil); res.StatusCode != 201 {
			t.Fatalf("window = %d", res.StatusCode)
		}
	}
	if got := c.build(now).Incidents[0].DurationMinutes; got != want-2*24*60 {
		t.Errorf("the outage has %d minutes, want %d: without the window of 300 days ago only", got, want-2*24*60)
	}
}

// Many windows do not push one out that covers an outage. And when an outage has more separate
// times of maintenance than are counted, it is the oldest that are not.
func TestPublicStatusManyWindows(t *testing.T) {
	nightly := func(c *client, n int) {
		t.Helper()
		for i := range n {
			body := object{"name": "nightly", "target": object{"type": "all"}, "schedule": object{"type": "weekly", "days": []string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"},
				"startTime": fmt.Sprintf("%02d:%02d", 20+i/30, i%30*2), "durationMinutes": 1, "timeZone": "UTC"}}
			if res := c.do("POST", "/maintenance", body, nil); res.StatusCode != 201 {
				t.Fatalf("window = %d", res.StatusCode)
			}
		}
	}
	// An outage of 3 hours, 88 days ago, in a window, and 60 windows a night since.
	c := loggedIn(t)
	id := c.tagged("worked on")
	c.publish(publicEntry(id, "Shop"))
	now := time.Now().Add(100 * oneDay).UTC().Truncate(oneDay).Add(12 * time.Hour)
	start := now.Add(-88 * oneDay)
	outage(t, c.store().Queries, id, start, start.Add(3*time.Hour))
	c.hourly(id, start, 1, 1, 0)
	if res := c.do("POST", "/maintenance", object{"name": "work", "target": object{"type": "monitors", "monitorIds": []int64{id}}, "schedule": onceFrom(start.Add(-time.Hour), start.Add(4*time.Hour))}, nil); res.StatusCode != 201 {
		t.Fatalf("window = %d", res.StatusCode)
	}
	nightly(c, 60)
	if page := c.build(now); *page.Entries[0].UptimePercent != 100 {
		t.Errorf("uptime %v: an old outage in a window counts as downtime when many windows came later", *page.Entries[0].UptimePercent)
	}
	for _, long := range []bool{false, true} {
		c := loggedIn(t)
		id := c.tagged("worked on")
		c.publish(publicEntry(id, "Shop"))
		now := time.Now().Add(100 * oneDay).UTC().Truncate(oneDay).Add(12 * time.Hour)
		start := now.Add(-3 * time.Hour)
		if long {
			start = now.Add(-100 * oneDay)
		}
		if err := c.store().StartIncident(context.Background(), store.StartIncidentParams{MonitorID: id, StartedAt: start.UnixMilli()}); err != nil {
			t.Fatal(err)
		}
		c.hourly(id, now, 1, 1, 0)
		// The first window, and the one that is active now.
		if res := c.do("POST", "/maintenance", object{"name": "work", "target": object{"type": "monitors", "monitorIds": []int64{id}}, "schedule": onceFrom(now.Add(-4*time.Hour), now.Add(time.Hour))}, nil); res.StatusCode != 201 {
			t.Fatalf("window = %d", res.StatusCode)
		}
		nightly(c, 60)
		page := c.build(now)
		if !long {
			if page.Incidents[0].DurationMinutes != 0 || *page.Entries[0].UptimePercent != 100 || *page.Entries[0].Days[publicDays-1] != DayOperational {
				t.Errorf("60 other windows: incidents %s, uptime %v: the time in the window counts as downtime", toJSON(t, page.Incidents), *page.Entries[0].UptimePercent)
			}
			continue
		}
		// 100 days and the minute that runs, without the 4 hours and that minute, and without
		// the latest of the 60 minutes a night.
		if got, want := page.Incidents[0].DurationMinutes, 100*24*60+1-(4*60+1)-(maxPublicSpans-1); got != want {
			t.Errorf("an outage with more than %d times of maintenance has %d minutes, want %d", maxPublicSpans, got, want)
		}
	}
}

// Outages are known to the minute, also in the minute that is running and in the first one of
// a day: one that is over ends on a minute, and one that goes on has the minutes that began.
func TestPublicStatusRunningMinute(t *testing.T) {
	c := loggedIn(t)
	id := c.tagged("edgy")
	c.publish(publicEntry(id, "Shop"))
	today := time.Now().UTC().Truncate(oneDay)
	c.hourly(id, today.Add(-time.Hour), 1, 0, 0)
	if err := c.store().StartIncident(context.Background(), store.StartIncidentParams{MonitorID: id, StartedAt: today.Add(-time.Minute).UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	for at, want := range map[time.Duration]int{-time.Second: 1, 0: 2, time.Second: 2, 59 * time.Second: 2, time.Minute: 3, 61 * time.Second: 3} {
		if got := c.build(today.Add(at)).Incidents[0].DurationMinutes; got != want {
			t.Errorf("ongoing since 23:59, %v after midnight: %d minutes, want %d", at, got, want)
		}
	}

	c = loggedIn(t)
	id = c.tagged("blip")
	c.publish(publicEntry(id, "Shop"))
	noon := today.Add(-12 * time.Hour)
	c.hourly(id, noon, 1, 0, 0)
	outage(t, c.store().Queries, id, noon.Add(10*time.Second), noon.Add(20*time.Second))
	for _, at := range []time.Duration{30 * time.Second, 59 * time.Second, time.Minute, time.Hour} {
		page := c.build(noon.Add(at))
		if in := page.Incidents[0]; in.DurationMinutes != 1 || !in.StartedAt.Equal(noon) || in.EndedAt == nil || !in.EndedAt.Equal(noon.Add(time.Minute)) {
			t.Errorf("an outage from 12:00:10 to 12:00:20, %v after 12:00: %s, want 12:00 to 12:01", at, toJSON(t, page.Incidents))
		}
	}
}

// An outage that is joined with one before it keeps its start when the first of the two ends
// before the days of the page.
func TestPublicStatusJoinsAcrossTheFirstDay(t *testing.T) {
	c := loggedIn(t)
	id := c.tagged("flap then down")
	c.publish(publicEntry(id, "Shop"))
	q := c.store().Queries
	today := time.Now().UTC().Truncate(oneDay)
	edge := today.AddDate(0, 0, -89)                                 // the first day of the page of today
	outage(t, q, id, edge.Add(-5*time.Hour), edge.Add(-4*time.Hour)) // not part of it
	// Down for an hour twice with half a minute between, then again half a minute later, until now.
	outage(t, q, id, edge.Add(-3*time.Hour), edge.Add(-2*time.Hour+10*time.Second))
	outage(t, q, id, edge.Add(-2*time.Hour+40*time.Second), edge.Add(-time.Hour+10*time.Second))
	if err := q.StartIncident(context.Background(), store.StartIncidentParams{MonitorID: id, StartedAt: edge.Add(-time.Hour + 40*time.Second).UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	for n := -91; n <= 0; n++ {
		c.hourly(id, today.AddDate(0, 0, n), 0, 1, 0)
	}
	yesterday, now := c.build(today.Add(-12*time.Hour)), c.build(today.Add(12*time.Hour))
	a, b := yesterday.Incidents[0], now.Incidents[0]
	if !a.StartedAt.Equal(edge.Add(-3*time.Hour)) || !b.StartedAt.Equal(a.StartedAt) || b.DurationMinutes != a.DurationMinutes+24*60 {
		t.Errorf("the outage began at %s with %d minutes yesterday, and at %s with %d today, want the same start and a day more",
			a.StartedAt.Format(time.RFC3339), a.DurationMinutes, b.StartedAt.Format(time.RFC3339), b.DurationMinutes)
	}
}

// Many windows for many services in long outages do not make an answer slow.
func TestPublicStatusManyWindowsIsFast(t *testing.T) {
	alone(t) // the page has a time limit
	c := loggedIn(t)
	var entries []object
	now := time.Now().Add(400 * oneDay).UTC().Truncate(oneDay).Add(12 * time.Hour)
	for i := range 100 {
		id := c.tagged(fmt.Sprint("m", i))
		entries = append(entries, publicEntry(id, fmt.Sprint("e", i)))
		if err := c.store().StartIncident(context.Background(), store.StartIncidentParams{MonitorID: id, StartedAt: now.Add(-300 * oneDay).UnixMilli()}); err != nil {
			t.Fatal(err)
		}
	}
	c.publish(entries...)
	for i := range 300 {
		if _, err := c.store().W.Exec(`INSERT INTO maintenance_windows (name, note, target, kind, days, start_time, duration_min, zone, created_at, updated_at)
			VALUES ('w', '', 'all', 'weekly', '["mon","tue","wed","thu","fri","sat","sun"]', ?, 1, 'UTC', 0, 0)`, fmt.Sprintf("%02d:%02d", i/30, i%30*2)); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.server().Runner.ReloadMaintenance(context.Background()); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	page := c.build(now)
	// 300 days and the running minute, without the latest 5000 minutes of maintenance.
	if got, want := page.Incidents[0].DurationMinutes, 300*24*60+1-maxPublicSpans; got != want {
		t.Errorf("the outage has %d minutes, want %d", got, want)
	}
	if took := time.Since(began); took > 3*time.Second {
		t.Errorf("the page took %v", took)
	}
}

// Two outages that touch at midnight stay one on the day on which the page begins with the
// second of them.
func TestPublicStatusJoinsAtTheFirstMinute(t *testing.T) {
	c := loggedIn(t)
	id := c.tagged("m")
	c.publish(publicEntry(id, "Shop"))
	day := time.Now().UTC().Truncate(oneDay).AddDate(0, 0, 200)
	outage(t, c.store().Queries, id, day.Add(-50*time.Second), day.Add(-10*time.Second)) // 23:59:10 to 23:59:50
	if err := c.store().StartIncident(context.Background(), store.StartIncidentParams{MonitorID: id, StartedAt: day.Add(30 * time.Second).UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	for d := -2; d < 100; d++ {
		c.hourly(id, day.AddDate(0, 0, d), 1, 0, 0)
	}
	for _, ahead := range []int{10, 88, 89, 90} {
		now := day.AddDate(0, 0, ahead).Add(12 * time.Hour)
		in := c.build(now).Incidents[0]
		if want := int(now.Add(time.Minute).Sub(day.Add(-time.Minute)).Minutes()); !in.StartedAt.Equal(day.Add(-time.Minute)) || in.DurationMinutes != want {
			t.Errorf("%d days later the outage starts at %s with %d minutes, want 23:59 the day before and %d", ahead, in.StartedAt.Format(time.RFC3339), in.DurationMinutes, want)
		}
	}
}

// A long chain of short outages that touch, before the days of the page, and then one that goes
// on: it keeps its start when the chain leaves the days.
func TestPublicStatusJoinsALongChain(t *testing.T) {
	c := loggedIn(t)
	id := c.tagged("m")
	c.publish(publicEntry(id, "Shop"))
	today := time.Now().UTC().Truncate(oneDay)
	edge := today.AddDate(0, 0, -89)
	const n = 12 * 90 // 12 hours: 20 s down of every 40 s
	for i := 1; i <= n; i++ {
		at := edge.Add(-time.Duration(i) * 40 * time.Second)
		outage(t, c.store().Queries, id, at, at.Add(20*time.Second))
	}
	if err := c.store().StartIncident(context.Background(), store.StartIncidentParams{MonitorID: id, StartedAt: edge.Add(-10 * time.Second).UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	for d := -91; d <= 0; d++ {
		c.hourly(id, today.AddDate(0, 0, d), 0, 1, 0)
	}
	a, b := c.build(today.Add(-12 * time.Hour)).Incidents[0], c.build(today.Add(12 * time.Hour)).Incidents[0]
	want := edge.Add(-n * 40 * time.Second).Truncate(time.Minute)
	if !a.StartedAt.Equal(want) || !b.StartedAt.Equal(want) || b.DurationMinutes != a.DurationMinutes+24*60 {
		t.Errorf("the outage began at %s (%d min) yesterday and at %s (%d min) today, want %s both times and a day more",
			a.StartedAt.Format(time.RFC3339), a.DurationMinutes, b.StartedAt.Format(time.RFC3339), b.DurationMinutes, want.Format(time.RFC3339))
	}
}

// Of a window that begins before the 366 days, only what is in them is left out.
func TestPublicStatusMaintenanceAcrossTheLimit(t *testing.T) {
	c := loggedIn(t)
	id := c.tagged("m")
	c.publish(publicEntry(id, "Shop"))
	now := time.Now().Add(500 * oneDay).UTC().Truncate(oneDay).Add(12 * time.Hour)
	if err := c.store().StartIncident(context.Background(), store.StartIncidentParams{MonitorID: id, StartedAt: now.Add(-400 * oneDay).UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	c.hourly(id, now, 1, 1, 0)
	plain := c.build(now).Incidents[0].DurationMinutes
	from := now.Add(-368 * oneDay)
	if _, err := c.store().W.Exec(`INSERT INTO maintenance_windows (name, note, target, kind, starts_at, ends_at, created_at, updated_at) VALUES ('w','','all','once',?,?,0,0)`,
		from.UnixMilli(), from.Add(4*oneDay).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if err := c.server().Runner.ReloadMaintenance(context.Background()); err != nil {
		t.Fatal(err)
	}
	// The window is from 368 to 364 days ago, and the 366 days begin a minute after now did then.
	if got, want := plain-c.build(now).Incidents[0].DurationMinutes, 2*24*60-1; got != want {
		t.Errorf("%d minutes of maintenance left out, want %d: only what is in the last 366 days", got, want)
	}
}

// After a clock was set back, outages can lie in each other. An old long one that overlaps the
// outage on the page is joined with it, however many short ones lie in it.
func TestPublicStatusJoinsAcrossNestedOutages(t *testing.T) {
	c := loggedIn(t)
	id := c.tagged("m")
	c.publish(publicEntry(id, "Shop"))
	today := time.Now().UTC().Truncate(oneDay)
	edge := today.AddDate(0, 0, -89)
	long := edge.Add(-10 * oneDay)
	outage(t, c.store().Queries, id, long, edge.Add(-30*time.Minute))
	for i := 1; i <= 150; i++ { // in the long one, and they touch nothing
		at := edge.Add(-2*time.Hour - time.Duration(i)*10*time.Minute)
		outage(t, c.store().Queries, id, at, at.Add(time.Minute))
	}
	if err := c.store().StartIncident(context.Background(), store.StartIncidentParams{MonitorID: id, StartedAt: edge.Add(-time.Hour).UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	for d := -101; d <= 0; d++ {
		c.hourly(id, today.AddDate(0, 0, d), 0, 1, 0)
	}
	a, b := c.build(today.Add(-12 * time.Hour)).Incidents[0], c.build(today.Add(12 * time.Hour)).Incidents[0]
	if !a.StartedAt.Equal(long) || !b.StartedAt.Equal(long) || b.DurationMinutes != a.DurationMinutes+24*60 {
		t.Errorf("the outage began at %s (%d min) yesterday and at %s (%d min) today, want %s both times and a day more",
			a.StartedAt.Format(time.RFC3339), a.DurationMinutes, b.StartedAt.Format(time.RFC3339), b.DurationMinutes, long.Format(time.RFC3339))
	}
}

// Ten services that each flapped 10,000 times before the days of the page and are down since:
// the older outages are read through the index, a page at a time, so the answer stays quick.
func TestPublicStatusLongChainsAreFast(t *testing.T) {
	alone(t) // the page has a time limit
	c := loggedIn(t)
	today := time.Now().UTC().Truncate(oneDay)
	edge := today.AddDate(0, 0, -89)
	var entries []object
	for i := range 10 {
		id := c.tagged(fmt.Sprintf("m%d", i))
		entries = append(entries, publicEntry(id, fmt.Sprintf("Shop %d", i)))
		// 20 s down of every 40 s, up to an hour before the first day
		if _, err := c.store().W.Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 10000)
			INSERT INTO incidents (monitor_id, started_at, ended_at, alerts_recorded) SELECT ?1, ?2 - i * 40000, ?2 - i * 40000 + 20000, 1 FROM n`,
			id, edge.Add(-time.Hour).UnixMilli()); err != nil {
			t.Fatal(err)
		}
		if err := c.store().StartIncident(context.Background(), store.StartIncidentParams{MonitorID: id, StartedAt: edge.Add(-time.Hour - 10*time.Second).UnixMilli()}); err != nil {
			t.Fatal(err)
		}
		c.hourly(id, today, 0, 1, 0)
	}
	c.publish(entries...)
	began := time.Now()
	page := c.build(today.Add(12 * time.Hour))
	// Under a second without the race detector, about 9 s with it on a slow machine.
	if took := time.Since(began); took > time.Minute {
		t.Errorf("the answer took %v", took)
	}
	if want := edge.Add(-time.Hour - 10000*40*time.Second).Truncate(time.Minute); len(page.Incidents) != 10 || !page.Incidents[0].StartedAt.Equal(want) {
		t.Errorf("%d incidents, the first from %v, want 10 from %s", len(page.Incidents), page.Incidents, want.Format(time.RFC3339))
	}
}
