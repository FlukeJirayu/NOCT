package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// Pinning a monitor that is down, with an ongoing incident, and one that is being retried
// changes the flag and nothing else.
func TestPinChangesOnlyTheFlag(t *testing.T) {
	c := loggedIn(t)
	tg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) }))
	t.Cleanup(tg.Close)
	ch := c.webhook("ch")
	create := func(name string, retries int) int64 {
		var m Monitor
		body := map[string]any{"name": name, "type": "http", "intervalSeconds": 3600, "retries": retries, "notificationIds": []int64{ch}, "http": map[string]any{"url": tg.URL}}
		if res := c.do("POST", "/monitors", body, &m); res.StatusCode != 201 || m.Pinned {
			t.Fatalf("create = %d, pinned %v", res.StatusCode, m.Pinned)
		}
		return m.Id
	}
	down, retrying := create("down", 0), create("retrying", 5)
	waitFor(t, "both checked", func() bool {
		a, _ := c.monitor(down)
		var beats int
		_ = c.store().R.QueryRowContext(t.Context(), "SELECT count(*) FROM heartbeats_raw").Scan(&beats)
		return a.Status == Down && beats == 2
	})

	const query = `SELECT (SELECT json_group_array(json_array(id, name, type, interval_s, retry_interval_s, timeout_s, retries, resend_every, upside_down, status, tags, config, push_token, cert_expires_at, cert_issuer, created_at, updated_at, auto_containers)) FROM monitors)
		|| (SELECT json_group_array(json_array(id, monitor_id, started_at, ended_at, end_reason)) FROM incidents)
		|| ' changes ' || (SELECT count(*) FROM status_changes) || ' beats ' || (SELECT count(*) FROM heartbeats_raw)
		|| ' alerts ' || (SELECT count(*) FROM incident_notifications) || ' ' || (SELECT coalesce(max(id), 0) FROM notify_jobs)`
	state := func() (s string) {
		t.Helper()
		if err := c.store().R.QueryRowContext(t.Context(), query).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	before := state()
	events := c.stream(t)
	for _, step := range []struct {
		method string
		want   bool
	}{{"PUT", true}, {"PUT", true}, {"DELETE", false}, {"DELETE", false}, {"PUT", true}} {
		for id, status := range map[int64]MonitorStatus{down: Down, retrying: Pending} {
			if res := c.do(step.method, fmt.Sprintf("/monitors/%d/pin", id), nil, nil); res.StatusCode != 204 {
				t.Fatalf("%s = %d, want 204", step.method, res.StatusCode)
			}
			// The first check's own event can still be on its way, so read up to the pin's.
			var e MonitorUpdatedEvent
			for next(t, events, "monitor.updated", &e); e.Monitor.Id != id || e.Monitor.Pinned != step.want; {
				e = MonitorUpdatedEvent{}
				next(t, events, "monitor.updated", &e)
			}
			if e.Monitor.Status != status {
				t.Errorf("event after %s = %+v", step.method, e.Monitor)
			}
			if m, _ := c.monitor(id); m.Pinned != step.want {
				t.Errorf("pinned after %s = %v", step.method, m.Pinned)
			}
		}
	}
	time.Sleep(200 * time.Millisecond) // a check that the pin started would be stored by now
	if after := state(); after != before {
		t.Errorf("after pinning:\n%s\nbefore:\n%s", after, before)
	}

	// An edit is not about the pin, so it keeps it.
	if res := c.do("PUT", fmt.Sprintf("/monitors/%d", down), map[string]any{"name": "new", "type": "http", "http": map[string]any{"url": tg.URL}}, nil); res.StatusCode != 200 {
		t.Fatalf("edit = %d", res.StatusCode)
	}
	if m, _ := c.monitor(down); m.Name != "new" || !m.Pinned {
		t.Errorf("after an edit = %+v, want it pinned", m)
	}

	for _, method := range []string{"PUT", "DELETE"} {
		if res := c.do(method, "/monitors/9999/pin", nil, nil); res.StatusCode != 404 {
			t.Errorf("%s of an unknown monitor = %d, want 404", method, res.StatusCode)
		}
	}
}
