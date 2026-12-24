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

	// Off has no key, exactly as in a monitor from before the option existed.
	old := config(m.Id)
	if strings.Contains(old, "domainExpiryAlert") {
		t.Fatalf("stored config = %s, want no key", old)
	}
	m, _ = c.monitor(m.Id)
	if m.Http.DomainExpiryAlert == nil || *m.Http.DomainExpiryAlert || m.Domain != nil {
		t.Errorf("old monitor = %v %v, want off and no domain", m.Http.DomainExpiryAlert, m.Domain)
	}
	put(body(false), false) // what the form sends when it is saved unchanged
	if got := config(m.Id); got != old {
		t.Errorf("config after saving = %s, want %s: a change resets the monitor", got, old)
	}
	put(body(true), true)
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
	}
	expires := time.Now().Add(10*24*time.Hour + time.Hour).UTC().Truncate(time.Millisecond)
	at, why, registrar := expires.UnixMilli(), "timeout after 10s", "Example Registrar"
	for _, d := range []store.SaveDomainParams{
		{Name: "example.com", State: "error", Error: &why, ExpiresAt: &at, Registrar: &registrar, CheckedAt: 1000},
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
