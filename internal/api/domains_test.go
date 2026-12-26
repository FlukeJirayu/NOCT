package api

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/store"
)

// An existing monitor stays off until somebody turns the option on; a new one starts with it on.
func TestDomainOptionDefault(t *testing.T) {
	c := loggedIn(t)
	// Refused at once: no check leaves this machine.
	const url = "http://127.0.0.1:1/"
	config := func(id int64) string {
		row, err := c.store().GetMonitor(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		return row.Config
	}
	body := func(extra ...any) map[string]any {
		h := map[string]any{"url": url}
		if len(extra) == 1 {
			h["domainExpiryAlert"] = extra[0]
		}
		return map[string]any{"name": "site", "type": "http", "http": h}
	}
	var m Monitor
	put := func(b map[string]any, want bool) {
		t.Helper()
		if res := c.do("PUT", "/monitors/"+itoa(m.Id), b, &m); res.StatusCode != 200 || m.Http.DomainExpiryAlert == nil || *m.Http.DomainExpiryAlert != want {
			t.Errorf("PUT %v = %d %v, want %v", b["http"], res.StatusCode, m.Http.DomainExpiryAlert, want)
		}
	}

	c.do("POST", "/monitors", body(), &m)
	if !val(m.Http.DomainExpiryAlert) || !strings.Contains(config(m.Id), `"domainExpiryAlert":true`) {
		t.Errorf("new monitor: %v %s, want on", m.Http.DomainExpiryAlert, config(m.Id))
	}
	put(body(), true) // omitted: as it was
	put(body(false), false)
	put(body(), false)

	// A monitor from before the option existed has no key.
	if _, err := c.store().W.ExecContext(t.Context(), "UPDATE monitors SET config = json_remove(config, '$.domainExpiryAlert')"); err != nil {
		t.Fatal(err)
	}
	m, _ = c.monitor(m.Id)
	if m.Http.DomainExpiryAlert == nil || *m.Http.DomainExpiryAlert || m.Domain != nil {
		t.Errorf("old monitor = %v %v, want off and no domain", m.Http.DomainExpiryAlert, m.Domain)
	}
	put(body(), false)
	put(body(true), true)
}

// A file from before the option existed must not make Noct contact a registry.
func TestImportWithoutDomainOption(t *testing.T) {
	c := loggedIn(t)
	c.importFile("", json.RawMessage(`{"noct":{"format":1},"notifications":[],"monitors":[{"name":"a","type":"http","http":{"url":"http://127.0.0.1:1/"}}]}`))
	if m, _ := c.monitor(1); m.Http == nil || *m.Http.DomainExpiryAlert {
		t.Errorf("imported = %+v, want the option off", m.Http)
	}
}

// The check reads neither expiry option, so changing one is no reason to start over.
func TestDomainOptionKeepsOutage(t *testing.T) {
	c := loggedIn(t)
	tg := newTarget(t)
	tg.code.Store(503)
	var n Notification
	if res := c.do("POST", "/notifications", map[string]any{"name": "n", "type": "webhook", "webhook": map[string]any{"url": tg.URL}}, &n); res.StatusCode != 201 {
		t.Fatalf("create channel = %d", res.StatusCode)
	}
	body := func(domain, cert bool, url string) map[string]any {
		return map[string]any{"name": "site", "type": "http", "retries": 0, "notificationIds": []int64{n.Id},
			"http": map[string]any{"url": url, "domainExpiryAlert": domain, "certExpiryAlert": cert}}
	}
	var m Monitor
	c.do("POST", "/monitors", body(false, false, tg.URL), &m)
	waitFor(t, "down", func() bool { m, _ = c.monitor(m.Id); return m.Status == Down })
	if _, err := c.store().W.ExecContext(t.Context(), "UPDATE monitors SET cert_expires_at = 5"); err != nil {
		t.Fatal(err)
	}
	state := func() string {
		t.Helper()
		var s string
		if err := c.store().W.QueryRowContext(t.Context(), `SELECT (SELECT json_array(status, cert_expires_at) FROM monitors) ||
			(SELECT json_group_array(json_array(id, ended_at, end_reason)) FROM incidents) || (SELECT count(*) FROM status_changes) || ' ' ||
			(SELECT count(*) FROM incident_notifications)`).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	before, hits := state(), tg.hits.Load()
	for _, on := range [][2]bool{{true, false}, {false, false}, {false, true}, {true, true}} {
		if res := c.do("PUT", "/monitors/"+itoa(m.Id), body(on[0], on[1], tg.URL), &m); res.StatusCode != 200 ||
			*m.Http.DomainExpiryAlert != on[0] || val(m.Http.CertExpiryAlert) != on[1] {
			t.Fatalf("PUT = %d %v %v, want %v", res.StatusCode, m.Http.DomainExpiryAlert, m.Http.CertExpiryAlert, on)
		}
	}
	time.Sleep(1500 * time.Millisecond) // a reset checks at once, and the writer commits each second
	if got := state(); got != before {
		t.Errorf("after changing the option = %s, want %s", got, before)
	}
	if got := tg.hits.Load(); got > hits+1 { // the alert itself may still have been on its way
		t.Errorf("%d more requests to the target and the channel, want no new check or alert", got-hits)
	}
	c.do("PUT", "/monitors/"+itoa(m.Id), body(true, true, tg.URL+"/other"), &m)
	if got := state(); got == before {
		t.Error("a new URL no longer starts over")
	}
}

func TestDomainStatus(t *testing.T) {
	c := loggedIn(t)
	ctx := t.Context()
	add := func(config string) int64 { // straight to the database: nothing checks it
		m, err := c.store().CreateMonitor(ctx, store.CreateMonitorParams{Name: "m", Type: "http", IntervalS: 60, TimeoutS: 10, Status: "paused", Tags: "[]", Config: config})
		if err != nil {
			t.Fatal(err)
		}
		return m.ID
	}
	const on = `,"domainExpiryAlert":true}`
	ids := []int64{
		add(`{"url":"https://www.example.com/secret"` + on), add(`{"url":"https://example.co.th/"` + on), add(`{"url":"https://bücher.com/"` + on),
		add(`{"url":"http://192.0.2.1/"` + on), add(`{"url":"https://www.example.com/"}`), add(`{"url":"https://example.com.au"` + on),
		add(`{"url":"https://example.net"` + on), add(`{"url":"https://example.org"` + on),
	}
	expires := time.Now().Add(10*24*time.Hour + time.Hour).UTC().Truncate(time.Millisecond)
	gone := time.Now().Add(-49 * time.Hour).UTC().Truncate(time.Millisecond)
	past := gone.UnixMilli()
	at, why, registrar := expires.UnixMilli(), "timeout after 10s", "Example Registrar"
	for _, d := range []store.SaveDomainParams{
		{Name: "example.com", State: "error", Error: &why, ExpiresAt: &at, Registrar: &registrar, FoundAt: new(int64(900)), CheckedAt: 1000},
		{Name: "example.net", State: "not_found", ExpiresAt: &past, FoundAt: &past, CheckedAt: past},
		{Name: "example.org", State: "error", Error: &why, ExpiresAt: &past, FoundAt: new(past - 1), CheckedAt: past},
		{Name: "example.co.th", State: "no_rdap", ExpiresAt: &at, CheckedAt: 1000},
	} {
		if err := c.store().SaveDomain(ctx, d); err != nil {
			t.Fatal(err)
		}
	}
	key := newKey(t, c, map[string]any{"name": "ro", "scope": "read"}).Token
	list := c.list()
	for i, want := range []*DomainStatus{
		{Name: "example.com", State: DomainStatusStateError, ExpiresAt: &expires, DaysLeft: new(10), Registrar: &registrar, Error: &why, CheckedAt: new(time.UnixMilli(1000).UTC())},
		{Name: "example.co.th", State: DomainStatusStateNoRdap, CheckedAt: new(time.UnixMilli(1000).UTC())}, // no stale date
		{Name: "bücher.com", State: DomainStatusStateUnchecked},
		nil, nil,
		{Name: "example.com.au", State: DomainStatusStateUnchecked},
		{Name: "example.net", State: DomainStatusStateNotFound, ExpiresAt: &gone, DaysLeft: new(-3), Expired: true, CheckedAt: &gone}, // the last known date
		{Name: "example.org", State: DomainStatusStateError, ExpiresAt: &gone, DaysLeft: new(-3), Error: &why, CheckedAt: &gone},      // not asked since
	} {
		m, _ := c.monitor(ids[i])
		for _, got := range []*DomainStatus{m.Domain, list[i].Domain} {
			if toJSON(t, got) != toJSON(t, want) {
				t.Errorf("monitor %d: domain = %s, want %s", i, toJSON(t, got), toJSON(t, want))
			}
		}
		if _, body := withKey(t, c, "GET", "/api/v1/monitors/"+itoa(ids[i]), key); !strings.Contains(body, `"domain":`+toJSON(t, want)) {
			t.Errorf("read-only key sees %s", body)
		}
	}
}

func toJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
