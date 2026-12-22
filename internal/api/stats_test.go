package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

func TestStatsAndHistory(t *testing.T) {
	c := loggedIn(t)
	var m Monitor
	// push with a long window: the runner records nothing during the test.
	if res := c.do("POST", "/monitors", map[string]any{"name": "p", "type": "push", "intervalSeconds": 86400, "push": map[string]any{}}, &m); res.StatusCode != 201 {
		t.Fatalf("create = %d", res.StatusCode)
	}
	now := time.Now()
	at := func(d time.Duration) int64 { return now.Add(-d).UnixMilli() }
	b10 := func(d time.Duration) int64 { return floorMs(now.Add(-d), 10*time.Minute) }
	b1h := func(d time.Duration) int64 { return floorMs(now.Add(-d), time.Hour) }
	day := 24 * time.Hour
	db := c.store().W
	exec := func(q string, args ...any) {
		if _, err := db.ExecContext(context.Background(), q, args...); err != nil {
			t.Fatal(err)
		}
	}
	for _, r := range []struct {
		d      time.Duration
		status string
		ms     any
	}{{70 * time.Minute, "up", 100}, {60 * time.Minute, "down", nil}, {50 * time.Minute, "up", 200}} {
		exec("INSERT INTO heartbeats_raw VALUES (?, ?, ?, ?, 'm', 0, 0)", m.Id, at(r.d), r.status, r.ms)
	}
	for _, tbl := range []string{"heartbeats_10m", "heartbeats_1h"} {
		b := b10
		if tbl == "heartbeats_1h" {
			b = b1h
		}
		exec("INSERT INTO "+tbl+" VALUES (?, ?, 5, 0, 0, 100, 90, 110)", m.Id, b(2*time.Hour))
		exec("INSERT INTO "+tbl+" VALUES (?, ?, 3, 1, 0, 200, 150, 250)", m.Id, b(5*day))
		exec("INSERT INTO "+tbl+" VALUES (?, ?, 1, 0, 0, NULL, NULL, NULL)", m.Id, b(20*day))
	}
	exec("INSERT INTO heartbeats_1h VALUES (?, ?, 10, 0, 0, 120, 100, 140)", m.Id, b1h(200*day))
	for i, st := range []string{"up", "down", "up"} {
		exec("INSERT INTO status_changes VALUES (?, ?, ?, NULL, 'x')", m.Id, at(time.Duration(3-i)*time.Hour), st)
	}

	var s MonitorStats
	if res := c.do("GET", "/monitors/"+itoa(m.Id)+"/stats", nil, &s); res.StatusCode != 200 {
		t.Fatalf("stats = %d", res.StatusCode)
	}
	f := func(p *float32) float32 {
		if p == nil {
			return -1
		}
		return *p
	}
	if f(s.Uptime24h) != 100 || f(s.Uptime7d) != 88.89 || f(s.Uptime30d) != 90 || f(s.Uptime1y) != 95 || s.AvgResponseMs24h == nil || *s.AvgResponseMs24h != 100 {
		t.Errorf("stats = 24h %v 7d %v 30d %v 1y %v avg %v", f(s.Uptime24h), f(s.Uptime7d), f(s.Uptime30d), f(s.Uptime1y), s.AvgResponseMs24h)
	}

	type page struct {
		Resolution string           `json:"resolution"`
		Items      []HeartbeatPoint `json:"items"`
	}
	hb := func(from time.Duration, res string, limit int) (int, page) {
		q := url.Values{"from": {now.Add(-from).UTC().Format(time.RFC3339)}, "resolution": {res}}
		if limit > 0 {
			q.Set("limit", itoa(int64(limit)))
		}
		var p page
		return c.do("GET", "/monitors/"+itoa(m.Id)+"/heartbeats?"+q.Encode(), nil, &p).StatusCode, p
	}
	if code, p := hb(6*time.Hour, "raw", 0); code != 200 || len(p.Items) != 3 || p.Items[1].Status != Down || p.Items[0].Message == nil {
		t.Errorf("raw 6h = %d %+v", code, p)
	}
	if code, p := hb(7*day, "10m", 0); code != 200 || len(p.Items) != 2 || p.Items[0].Status != Down || *p.Items[0].DownCount != 1 || *p.Items[0].MaxResponseMs != 250 {
		t.Errorf("10m 7d = %d %+v", code, p)
	}
	if code, p := hb(365*day, "1h", 10000); code != 200 || len(p.Items) != 4 {
		t.Errorf("1h 1y = %d, %d points", code, len(p.Items))
	}
	if code, _ := hb(8*day, "raw", 0); code != 422 {
		t.Errorf("raw beyond retention = %d, want 422", code)
	}
	if code, _ := hb(30*day, "10m", 1); code != 422 {
		t.Errorf("over limit = %d, want 422", code)
	}

	type changes struct {
		Items      []StatusChange `json:"items"`
		NextBefore *time.Time     `json:"nextBefore"`
	}
	var p1, p2 changes
	c.do("GET", "/monitors/"+itoa(m.Id)+"/changes?limit=2", nil, &p1)
	if len(p1.Items) != 2 || p1.Items[0].Status != Up || p1.NextBefore == nil {
		t.Fatalf("changes page 1 = %+v", p1)
	}
	c.do("GET", "/monitors/"+itoa(m.Id)+"/changes?limit=2&before="+url.QueryEscape(p1.NextBefore.Format(time.RFC3339Nano)), nil, &p2)
	if len(p2.Items) != 1 || p2.NextBefore != nil {
		t.Errorf("changes page 2 = %+v", p2)
	}
	if res := c.do("GET", "/monitors/999/stats", nil, nil); res.StatusCode != 404 {
		t.Errorf("missing monitor = %d", res.StatusCode)
	}
}

// A real https check fills the cert fields shown on the detail page.
func TestCertFromCheck(t *testing.T) {
	c := loggedIn(t)
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	defer target.Close()
	var m Monitor
	c.do("POST", "/monitors", map[string]any{"name": "tls", "type": "http", "intervalSeconds": 60, "http": map[string]any{"url": target.URL, "ignoreTls": true, "certExpiryAlert": true}}, &m)
	want := target.Certificate().NotAfter
	waitFor(t, "cert recorded", func() bool {
		var s MonitorStats
		c.do("GET", "/monitors/"+itoa(m.Id)+"/stats", nil, &s)
		return s.CertExpiresAt != nil && s.CertExpiresAt.Equal(want.Truncate(time.Millisecond))
	})
}
