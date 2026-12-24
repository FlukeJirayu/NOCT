package api

import (
	"net/http"
	"strings"
	"testing"
)

func TestMonitorTypes(t *testing.T) {
	c := loggedIn(t)
	for _, body := range []map[string]any{
		{"name": "db", "type": "tcp", "intervalSeconds": 60, "tcp": map[string]any{"host": "127.0.0.1", "port": 1}},
		{"name": "gw", "type": "ping", "intervalSeconds": 60, "ping": map[string]any{"host": "::1"}},
		{"name": "mx", "type": "dns", "intervalSeconds": 60, "dns": map[string]any{"host": "_dmarc.example.com", "recordType": "TXT", "resolver": "127.0.0.1:1"}},
		{"name": "gpu", "type": "metric", "intervalSeconds": 60, "metric": map[string]any{"url": "http://127.0.0.1:1/metrics", "metric": "gpu_temp", "op": "gt", "threshold": 85}},
		{"name": "root", "type": "disk", "intervalSeconds": 60, "disk": map[string]any{"threshold": 85}},
	} {
		var m Monitor
		if res := c.do("POST", "/monitors", body, &m); res.StatusCode != 201 {
			t.Fatalf("%v = %d", body, res.StatusCode)
		}
		switch m.Type {
		case Ping:
			if m.Ping == nil || m.Ping.Packets == nil || *m.Ping.Packets != 3 {
				t.Errorf("ping config = %+v, want packets default 3", m.Ping)
			}
		case Dns:
			if m.Dns == nil || m.Dns.ExpectedValue != nil || *m.Dns.Resolver != "127.0.0.1:1" {
				t.Errorf("dns config = %+v", m.Dns)
			}
		case Metric:
			if m.Metric == nil || m.Metric.Labels == nil || len(*m.Metric.Labels) != 0 || m.Metric.Aggregate == nil || *m.Metric.Aggregate != Max {
				t.Errorf("metric config = %+v, want labels {} and aggregate max", m.Metric)
			}
		case Disk:
			if m.Disk == nil || m.Disk.Path == nil || *m.Disk.Path != "/" {
				t.Errorf("disk config = %+v, want path default /", m.Disk)
			}
		}
	}
	got := map[string]string{}
	for _, m := range c.list() {
		got[m.Name] = m.Target
	}
	if got["db"] != "127.0.0.1:1" || got["gw"] != "::1" || got["mx"] != "TXT _dmarc.example.com" || got["gpu"] != "gpu_temp <= 85 (127.0.0.1:1)" || got["root"] != "/ <= 85%" {
		t.Errorf("targets = %v", got)
	}
}

func TestPush(t *testing.T) {
	c := loggedIn(t)
	var m Monitor
	if res := c.do("POST", "/monitors", map[string]any{"name": "backup", "type": "push", "intervalSeconds": 3600, "retries": 3, "push": map[string]any{}}, &m); res.StatusCode != 201 {
		t.Fatalf("create = %d", res.StatusCode)
	}
	if m.Push == nil || m.Push.Token == nil || len(*m.Push.Token) != 32 || !strings.HasSuffix(*m.Push.Url, "/api/v1/push/"+*m.Push.Token) || !strings.HasPrefix(*m.Push.Url, c.srv.URL) {
		t.Fatalf("push = %+v", m.Push)
	}
	push := func(method, query, body string) int {
		req, _ := http.NewRequest(method, *m.Push.Url+query, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		res, err := http.DefaultClient.Do(req) // no session, no CSRF header: a cron job
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		return res.StatusCode
	}

	if code := push("GET", "?msg=done&ping=12", ""); code != 200 {
		t.Fatalf("push up = %d", code)
	}
	waitFor(t, "up", func() bool { got, _ := c.monitor(m.Id); return got.Status == Up })

	// down skips the 3 retries.
	if code := push("POST", "?status=down&msg=disk%20full", "x=1"); code != 200 {
		t.Fatalf("push down with a form body = %d", code)
	}
	waitFor(t, "down", func() bool { got, _ := c.monitor(m.Id); return got.Status == Down })

	if code := push("GET", "x", ""); code != 404 { // wrong token
		t.Errorf("wrong token = %d, want 404", code)
	}
	c.do("POST", "/monitors/"+itoa(m.Id)+"/pause", nil, nil)
	if code := push("GET", "", ""); code != 404 {
		t.Errorf("paused = %d, want 404 like a wrong token", code)
	}
	// A PUT must not change the token.
	var after Monitor
	c.do("PUT", "/monitors/"+itoa(m.Id), map[string]any{"name": "backup 2", "type": "push", "intervalSeconds": 3600, "push": map[string]any{}}, &after)
	if after.Push == nil || *after.Push.Token != *m.Push.Token {
		t.Errorf("token after PUT = %+v", after.Push)
	}
}
