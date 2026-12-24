package api

import (
	"context"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/store"
)

func (c *client) bulk(action string, ids []int64, notificationIDs ...int64) BulkResult {
	c.t.Helper()
	body := map[string]any{"action": action, "ids": ids}
	if notificationIDs != nil {
		body["notificationIds"] = notificationIDs
	}
	var r BulkResult
	if res := c.do("POST", "/monitors/bulk", body, &r); res.StatusCode != 200 {
		c.t.Fatalf("bulk %s = %d", action, res.StatusCode)
	}
	return r
}

// pushMonitor is a monitor without channels that never checks by itself during a test.
func (c *client) pushMonitor(name string) int64 {
	c.t.Helper()
	var m Monitor
	if res := c.do("POST", "/monitors", map[string]any{"name": name, "type": "push", "notificationIds": []int64{}, "push": map[string]any{}}, &m); res.StatusCode != 201 {
		c.t.Fatalf("create monitor = %d", res.StatusCode)
	}
	return m.Id
}

func (c *client) webhook(name string) int64 {
	c.t.Helper()
	var n Notification
	if res := c.do("POST", "/notifications", map[string]any{"name": name, "type": "webhook", "webhook": map[string]any{"url": "http://127.0.0.1:1"}}, &n); res.StatusCode != 201 {
		c.t.Fatalf("create channel = %d", res.StatusCode)
	}
	return n.Id
}

// Every action does the existing monitors, names the missing one and sends an event for each.
func TestBulk(t *testing.T) {
	c := loggedIn(t)
	a, b := c.pushMonitor("a"), c.pushMonitor("b")
	other := c.pushMonitor("other")
	old, ch1, ch2 := c.webhook("old"), c.webhook("ch1"), c.webhook("ch2")
	c.bulk("attach", []int64{a}, old)
	const missing = 9999
	ids := []int64{a, missing, b}
	events := c.stream(t)

	check := func(action string, r BulkResult) {
		t.Helper()
		if !slices.Equal(r.Done, []int64{a, b}) || !slices.Equal(r.Failed, []BulkFailure{{Id: missing, Reason: BulkFailureReasonNotFound}}) {
			t.Fatalf("%s = %+v", action, r)
		}
	}
	updated := func(ok func(MonitorSummary) bool) {
		t.Helper()
		for _, id := range []int64{a, b} {
			var e MonitorUpdatedEvent
			if next(t, events, "monitor.updated", &e); e.Monitor.Id != id || !ok(e.Monitor) {
				t.Errorf("event = %+v, want monitor %d", e.Monitor, id)
			}
		}
	}

	check("pause", c.bulk("pause", ids))
	updated(func(m MonitorSummary) bool { return m.Status == Paused })
	check("pause again", c.bulk("pause", ids)) // nothing to do is not a failure
	updated(func(m MonitorSummary) bool { return m.Status == Paused })
	check("resume", c.bulk("resume", ids))
	updated(func(m MonitorSummary) bool { return m.Status == Pending })

	for range 2 { // the second time changes nothing, and is not a failure
		check("pin", c.bulk("pin", ids))
		updated(func(m MonitorSummary) bool { return m.Pinned && m.Status == Pending })
	}
	check("unpin", c.bulk("unpin", ids))
	updated(func(m MonitorSummary) bool { return !m.Pinned && m.Status == Pending })

	check("attach", c.bulk("attach", ids, ch1, ch2))
	updated(func(m MonitorSummary) bool { return m.Alerts == AlertDeliveryOk })
	check("attach again", c.bulk("attach", ids, ch2)) // a link that exists is kept
	updated(func(m MonitorSummary) bool { return m.Alerts == AlertDeliveryOk })
	for id, want := range map[int64][]int64{a: {old, ch1, ch2}, b: {ch1, ch2}, other: {}} {
		if m, _ := c.monitor(id); !slices.Equal(m.NotificationIds, want) {
			t.Errorf("monitor %d has channels %v, want %v", id, m.NotificationIds, want)
		}
	}

	check("delete", c.bulk("delete", ids))
	for _, id := range []int64{a, b} {
		var e MonitorDeletedEvent
		if next(t, events, "monitor.deleted", &e); e.MonitorId != id {
			t.Errorf("deleted event = %+v, want %d", e, id)
		}
	}
	if l := c.list(); len(l) != 1 || l[0].Id != other || l[0].Status != Pending {
		t.Errorf("left after delete: %+v", l)
	}
}

func TestBulkInvalid(t *testing.T) {
	c := loggedIn(t)
	id, ch := c.pushMonitor("a"), c.webhook("ch")
	tooMany := make([]int64, 501)
	for i := range tooMany {
		tooMany[i] = int64(i + 1)
	}
	if r := c.bulk("pause", tooMany[1:]); len(r.Failed) != 500 {
		t.Errorf("500 ids: %d failed", len(r.Failed))
	}
	for name, tc := range map[string]struct {
		body  map[string]any
		field string
	}{
		"over the max":           {map[string]any{"action": "delete", "ids": tooMany}, "ids"},
		"no ids":                 {map[string]any{"action": "delete", "ids": []int64{}}, "ids"},
		"duplicate ids":          {map[string]any{"action": "delete", "ids": []int64{id, id}}, "ids"},
		"unknown action":         {map[string]any{"action": "explode", "ids": []int64{id}}, "action"},
		"attach nothing":         {map[string]any{"action": "attach", "ids": []int64{id}}, "notificationIds"},
		"attach empty":           {map[string]any{"action": "attach", "ids": []int64{id}, "notificationIds": []int64{}}, "notificationIds"},
		"attach unknown channel": {map[string]any{"action": "attach", "ids": []int64{id}, "notificationIds": []int64{ch, 9999}}, "notificationIds.1"},
		"delete with channels":   {map[string]any{"action": "delete", "ids": []int64{id}, "notificationIds": []int64{ch}}, "notificationIds"},
	} {
		var p Problem
		if res := c.do("POST", "/monitors/bulk", tc.body, &p); res.StatusCode != 422 || p.Errors == nil || (*p.Errors)[0].Field != tc.field {
			t.Errorf("%s = %d %+v, want 422 on %s", name, res.StatusCode, p.Errors, tc.field)
		}
	}
	if m, code := c.monitor(id); code != 200 || m.Status != Pending || len(m.NotificationIds) != 0 {
		t.Errorf("a refused request changed the monitor: %d %+v", code, m)
	}
	if res := newClient(t, c.srv).do("POST", "/monitors/bulk", map[string]any{"action": "delete", "ids": []int64{id}}, nil); res.StatusCode != 401 {
		t.Errorf("without a session = %d, want 401", res.StatusCode)
	}
}

// A database error on one monitor: attach changes nothing, delete does the others and says which.
func TestBulkDatabaseError(t *testing.T) {
	c := loggedIn(t)
	a, bad, b, ch := c.pushMonitor("a"), c.pushMonitor("bad"), c.pushMonitor("b"), c.webhook("ch")
	ids := []int64{a, bad, b}
	for _, on := range []string{"INSERT ON monitor_notifications WHEN new.monitor_id", "DELETE ON monitors WHEN old.id"} {
		if _, err := c.store().W.ExecContext(t.Context(), "CREATE TRIGGER fail_"+on[:6]+" BEFORE "+on+" = "+itoa(bad)+" BEGIN SELECT RAISE(ABORT, 'test'); END"); err != nil {
			t.Fatal(err)
		}
	}
	if res := c.do("POST", "/monitors/bulk", map[string]any{"action": "attach", "ids": ids, "notificationIds": []int64{ch}}, nil); res.StatusCode != 500 {
		t.Errorf("attach = %d, want 500", res.StatusCode)
	}
	for _, id := range ids {
		if m, _ := c.monitor(id); len(m.NotificationIds) != 0 {
			t.Errorf("monitor %d was attached although the action failed", id)
		}
	}
	r := c.bulk("delete", ids)
	if !slices.Equal(r.Done, []int64{a, b}) || !slices.Equal(r.Failed, []BulkFailure{{Id: bad, Reason: BulkFailureReasonError}}) {
		t.Errorf("delete = %+v", r)
	}
}

// Two deletes of one monitor at the same time: only the one that removed it says done.
func TestBulkDeleteOverlap(t *testing.T) {
	c := loggedIn(t)
	id := c.pushMonitor("a")
	tx, err := c.store().W.BeginTx(t.Context(), nil) // holds both deletes at the same point
	if err != nil {
		t.Fatal(err)
	}
	results := make(chan BulkResult, 2)
	for range 2 {
		go func() { results <- c.bulk("delete", []int64{id}) }()
	}
	time.Sleep(200 * time.Millisecond)
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	a, b := <-results, <-results
	if len(a.Done)+len(b.Done) != 1 || len(a.Failed)+len(b.Failed) != 1 {
		t.Errorf("results %+v and %+v, want one done and one not_found", a, b)
	}
}

// Pause, resume and attach leave an auto-created monitor to the watcher. Deleting it is final:
// the watcher does not create it again.
func TestBulkAutoMonitor(t *testing.T) {
	f := &fakeList{}
	c, w := newWatch(t, f, false)
	now := start
	poll := func(after time.Duration) {
		t.Helper()
		now = now.Add(after)
		if err := w.poll(context.Background(), now); err != nil {
			t.Fatal(err)
		}
	}
	poll(0)
	f.set(ctr("job", "running", nil), ctr("web", "running", nil))
	poll(minUptime)
	ids := map[string]int64{}
	for _, m := range c.list() {
		ids[m.Name] = m.Id
	}
	row := func() store.Monitor {
		t.Helper()
		m, err := c.store().GetMonitor(t.Context(), ids["job"])
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	before := row()
	time.Sleep(2 * time.Millisecond) // so that a new updated_at would differ
	job := []int64{ids["job"]}
	c.bulk("pause", job)
	c.bulk("resume", job)
	c.bulk("attach", job, c.webhook("ch"))
	if after := row(); after.UpdatedAt != before.UpdatedAt || !slices.Equal(autoContainers(after), []string{"job"}) {
		t.Errorf("after: updated_at %d, auto %v; before: %d", after.UpdatedAt, autoContainers(after), before.UpdatedAt)
	}

	c.bulk("delete", []int64{ids["web"]})
	poll(time.Minute)
	if got := groups(t, c); !maps.Equal(got, map[string]string{"job": "container job"}) {
		t.Errorf("after deleting web: %v", got)
	}
	f.set(ctr("web", "running", nil))
	poll(0)
	poll(goneAfter)
	if got := groups(t, c); len(got) != 0 {
		t.Errorf("container job is gone, but the monitors are %v", got)
	}
}
