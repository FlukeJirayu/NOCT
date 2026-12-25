package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

// secret is in every value that a read-only key must not see, except the push token.
const secret = "canary"

// withKey sends a request with key and returns the status and body.
func withKey(t *testing.T, c *client, method, path, key string) (int, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, method, c.srv.URL+path, nil)
	req.Header.Set("Authorization", "Bearer "+key)
	res, err := c.srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.Header.Get("Content-Type") == "text/event-stream" {
		return res.StatusCode, "" // endless; TestReadOnlyKeyEvents reads it
	}
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, string(b)
}

// seedSecrets creates monitors and channels that hold secrets. It returns the push token.
func seedSecrets(t *testing.T, c *client) string {
	t.Helper()
	const url = "http://" + secret + ":" + secret + "@127.0.0.1:1/" + secret + "?key=" + secret + "#" + secret
	push := ""
	for _, body := range []map[string]any{
		{"name": "web", "type": "http", "http": map[string]any{"url": url, "method": "POST", "body": secret, "headers": map[string]string{"X-Key": secret}}},
		{"name": "gpu", "type": "metric", "metric": map[string]any{"url": url, "metric": "temp", "op": "gt", "threshold": 1}},
		{"name": "cron", "type": "push", "push": map[string]any{}},
	} {
		var m Monitor
		if res := c.do("POST", "/monitors", body, &m); res.StatusCode != 201 {
			t.Fatalf("create %s = %d", body["name"], res.StatusCode)
		}
		if m.Push != nil {
			push = *m.Push.Token
		}
	}
	// The path is a secret too: here it lets the reader report for the push monitor.
	pushURL := map[string]any{"name": "ping", "type": "http", "http": map[string]any{"url": "http://127.0.0.1:1/api/v1/push/" + push}}
	if res := c.do("POST", "/monitors", pushURL, nil); res.StatusCode != 201 {
		t.Fatalf("create monitor of a push URL = %d", res.StatusCode)
	}
	for _, body := range []map[string]any{
		{"name": "a", "type": "webhook", "webhook": map[string]any{"url": "http://127.0.0.1:1/" + secret + "?k=" + secret, "secret": secret}},
		{"name": "b", "type": "telegram", "telegram": map[string]any{"botToken": "1:" + secret, "chatId": "1"}},
		{"name": "c", "type": "discord", "discord": map[string]any{"webhookUrl": "https://discord.com/api/webhooks/1/" + secret}},
		{"name": "d", "type": "email", "email": map[string]any{"smtpHost": "127.0.0.1", "smtpPort": 1, "security": "none", "username": "u", "password": secret, "from": "a@example.com", "to": []string{"b@example.com"}}},
		{"name": "e", "type": "ntfy", "ntfy": map[string]any{"serverUrl": "http://127.0.0.1:1", "topic": secret, "auth": "token", "token": secret}},
		{"name": "f", "type": "ntfy", "ntfy": map[string]any{"serverUrl": "http://127.0.0.1:1", "topic": secret, "auth": "basic", "username": "u", "password": secret}},
	} {
		if res := c.do("POST", "/notifications", body, nil); res.StatusCode != 201 {
			t.Fatalf("create channel %s = %d", body["type"], res.StatusCode)
		}
	}
	for range 4 { // TestReadOnlyKeyOperations asks for the ids 1 to 4 of everything
		if res := c.do("POST", "/maintenance", json.RawMessage(maintenanceBodies[0]), nil); res.StatusCode != 201 {
			t.Fatalf("create maintenance window = %d", res.StatusCode)
		}
	}
	return push
}

// Walks every operation of openapi.yaml. A new write is refused without any change here; a
// new GET fails this test until someone decides whether a read-only key may have its answer.
func TestReadOnlyKeyOperations(t *testing.T) {
	c := loggedIn(t)
	push := seedSecrets(t, c)
	key := newKey(t, c, map[string]any{"name": "ro", "scope": "read"}).Token

	// Writes that need no login. They ignore the key, so refusing it would protect nothing.
	public := map[string]string{
		"Setup":             "needs the setup token",
		"Login":             "needs the password",
		"PushHeartbeatPost": "needs the push token",
	}
	// Every GET and its status. None is refused: secrets are masked instead.
	reads := map[string]int{
		"GetHealth": 200, "GetMe": 200, "ListMonitors": 200, "GetMonitor": 200, "GetMonitorStats": 200,
		"ListStatusChanges": 200, "ListRecentChanges": 200, "GetOverview": 200, "ListHeartbeats": 200,
		"ListMaintenance": 200, "GetMaintenance": 200, // names, notes, tags and monitor ids: no secrets
		"ListIncidents":     200, // names and check messages, which other reads show too
		"ListNotifications": 200, "StreamEvents": 200, "GetMemory": 200, "GetMemoryHistory": 200,
		"GetSettings":         200,
		"GetStatusPage":       200, // public names, and which monitors have one
		"GetPublicStatus":     404, // off; needs no login when on
		"ExportConfiguration": 200, // TestExportHidesSecrets: 403 with secrets=true
		"PushHeartbeat":       200, // has a side effect, but takes the push token and ignores the key
		"ListApiKeys":         401, // browser session only, for every key
		"ListContainers":      401, // the same
		"StreamContainerLogs": 401, // the same: logs often hold secrets
	}

	spec, err := GetSwagger()
	if err != nil {
		t.Fatal(err)
	}
	refused := 0
	for path, item := range spec.Paths.Map() {
		for method, op := range item.Operations() {
			name := method + " " + path
			url := basePath + strings.ReplaceAll(path, "{token}", push)
			if method == http.MethodGet || method == http.MethodHead {
				want, known := reads[op.OperationID]
				if !known {
					t.Errorf("%s (%s) is new: decide what a read-only key may see, then add it here", name, op.OperationID)
					continue
				}
				url += "?from=" + time.Now().Add(-time.Hour).UTC().Format(time.RFC3339) // some require it; others ignore it
				for id := 1; id <= 4; id++ {                                            // the monitors of seedSecrets
					got, body := withKey(t, c, method, pathParam.ReplaceAllString(url, strconv.Itoa(id)), key)
					if got != want {
						t.Errorf("%s = %d, want %d: %s", name, got, want, body)
					}
					if strings.Contains(body, secret) || strings.Contains(body, push) {
						t.Errorf("%s shows a secret to a read-only key: %s", name, body)
					}
				}
				continue
			}
			if why, ok := public[op.OperationID]; ok {
				if op.Security == nil || len(*op.Security) != 0 {
					t.Errorf("%s (%s) now takes an API key: remove the exception", name, why)
				}
				continue
			}
			refused++
			// The same answer for a target that exists and one that does not.
			for _, id := range []string{"1", "999"} {
				got, body := withKey(t, c, method, pathParam.ReplaceAllString(url, id), key)
				var p Problem
				_ = json.Unmarshal([]byte(body), &p)
				if got != http.StatusForbidden || p.Type == nil || *p.Type != readOnlyKey {
					t.Errorf("%s = %d %s, want 403 %s", name, got, body, readOnlyKey)
				}
			}
		}
	}
	if refused == 0 {
		t.Fatal("no write operations checked")
	}
	if got := len(c.list()); got != 4 {
		t.Errorf("%d monitors left, want 4", got)
	}
	if got, body := withKey(t, c, "GET", "/metrics", key); got != 200 || strings.Contains(body, secret) {
		t.Errorf("GET /metrics = %d %s", got, body)
	}
}

// A full-access key and a session still see everything; the events stream masks per client.
func TestReadOnlyKeyEvents(t *testing.T) {
	c := loggedIn(t)
	push := seedSecrets(t, c)
	full, read := newKey(t, c, map[string]any{"name": "old script"}).Token, newKey(t, c, map[string]any{"name": "ro", "scope": "read"}).Token

	if _, body := withKey(t, c, "GET", "/api/v1/monitors/1", full); strings.Count(body, secret) != 7 {
		t.Errorf("monitor for a full-access key is masked: %s", body)
	}
	if _, body := withKey(t, c, "GET", "/api/v1/monitors/3", full); !strings.Contains(body, push) {
		t.Errorf("push token hidden from a full-access key: %s", body)
	}
	if _, body := withKey(t, c, "GET", "/api/v1/monitors/1", read); !strings.Contains(body, `"url":"http://127.0.0.1:1"`) || !strings.Contains(body, `"X-Key":"***"`) {
		t.Errorf("monitor for a read-only key: %s", body)
	}
	if u := c.list()[0].Target; !strings.Contains(u, secret) {
		t.Errorf("target for a session = %s, want it unchanged", u)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	open := func(key string) *bufio.Reader {
		req, _ := http.NewRequestWithContext(ctx, "GET", c.srv.URL+"/api/v1/events", nil)
		req.Header.Set("Authorization", "Bearer "+key)
		res, err := c.srv.Client().Do(req)
		if err != nil || res.StatusCode != 200 {
			t.Fatalf("open stream: %v %v", res, err)
		}
		t.Cleanup(func() { _ = res.Body.Close() })
		r := bufio.NewReader(res.Body)
		_, _ = r.ReadString('\n') // ": connected": subscribed
		return r
	}
	fullStream, readStream, pushStream := open(full), open(read), open(read)
	c.do("POST", "/monitors/1/pause", nil, nil)
	c.do("POST", "/monitors/4/pause", nil, nil)
	c.do("PUT", "/monitors/1/pin", nil, nil)
	c.do("DELETE", "/monitors/1/pin", nil, nil)
	c.bulk("pin", []int64{1})
	for _, tc := range []struct {
		r        *bufio.Reader
		id, want string
	}{
		{fullStream, "1", `"target":"http://` + secret},
		{readStream, "1", `"target":"http://127.0.0.1:1"`},
		{pushStream, "4", `"target":"http://127.0.0.1:1"`},
		{readStream, "1", `"pinned":true`},
		{readStream, "1", `"pinned":false`},
		{readStream, "1", `"pinned":true`},
	} {
		for {
			line, err := tc.r.ReadString('\n')
			if err != nil {
				t.Fatal(err)
			}
			if tc.r != fullStream && strings.Contains(line, secret) {
				t.Errorf("a read-only key got %s", line)
			}
			if !strings.HasPrefix(line, `data: {"monitor":`) || !strings.Contains(line, `"id":`+tc.id+",") {
				continue
			}
			if !strings.Contains(line, tc.want) {
				t.Errorf("event = %s, want %s", line, tc.want)
			}
			break
		}
	}
}

// A scope this version does not know must not mean full access.
func TestUnknownScopeIsReadOnly(t *testing.T) {
	c := loggedIn(t)
	k := newKey(t, c, map[string]any{"name": "odd"})
	ctx := context.Background()
	conn, err := c.store().W.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"PRAGMA ignore_check_constraints = ON", "UPDATE api_keys SET scope = 'admin'", "PRAGMA ignore_check_constraints = OFF"} {
		if _, err := conn.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	_ = conn.Close()
	if got, _ := withKey(t, c, "GET", "/api/v1/monitors", k.Token); got != 200 {
		t.Errorf("read with an unknown scope = %d, want 200", got)
	}
	if got, body := withKey(t, c, "DELETE", "/api/v1/monitors/1", k.Token); got != 403 {
		t.Errorf("write with an unknown scope = %d %s, want 403", got, body)
	}
}

func TestReadOnlyKeyRefusalLog(t *testing.T) {
	c := loggedIn(t)
	a, b := newKey(t, c, map[string]any{"name": "a", "scope": "read"}), newKey(t, c, map[string]any{"name": "b", "scope": "read"})
	v, _ := testServers.Load(c.srv.URL)
	s := v.(*Server)
	var buf bytes.Buffer
	s.Log = slog.New(slog.NewJSONHandler(&buf, nil))
	h, err := NewHandler(s)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{a.Token, a.Token, b.Token} {
		r := httptest.NewRequest("DELETE", "/api/v1/monitors/1", nil)
		r.Header.Set("Authorization", "Bearer "+key)
		h.ServeHTTP(httptest.NewRecorder(), r)
	}
	log := buf.String()
	if strings.Count(log, "\n") != 2 { // one a minute for each key
		t.Errorf("log = %s, want one line for each key", log)
	}
	for _, want := range []string{`"level":"WARN"`, `"key_id":"` + itoa(a.ID) + `"`, `"key_id":"` + itoa(b.ID) + `"`, `"method":"DELETE"`, `"operation":"DeleteMonitor"`} {
		if !strings.Contains(log, want) {
			t.Errorf("log %s has no %s", log, want)
		}
	}
	if strings.Contains(log, a.Token) || strings.Contains(log, b.Token) {
		t.Error("the key is in the log")
	}
}

func TestAPIKeyScope(t *testing.T) {
	c := loggedIn(t)
	for _, tc := range []struct {
		body map[string]any
		want ApiKeyScope
	}{
		{map[string]any{"name": "no scope"}, Write}, // scripts from before scopes existed
		{map[string]any{"name": "write", "scope": "write"}, Write},
		{map[string]any{"name": "read", "scope": "read"}, Read},
	} {
		var k CreateApiKey201JSONResponse
		if res := c.do("POST", "/api-keys", tc.body, &k); res.StatusCode != 201 || k.Scope != tc.want {
			t.Errorf("%v = %d %q, want 201 %q", tc.body, res.StatusCode, k.Scope, tc.want)
		}
	}
	for _, scope := range []any{"admin", "", nil} { // null must not quietly mean full access
		if res := c.do("POST", "/api-keys", map[string]any{"name": "x", "scope": scope}, nil); res.StatusCode != 422 {
			t.Errorf("scope %v = %d, want 422", scope, res.StatusCode)
		}
	}
	var l ListApiKeys200JSONResponse
	c.do("GET", "/api-keys", nil, &l)
	if len(l.Items) != 3 || l.Items[0].Scope != Write || l.Items[2].Scope != Read {
		t.Errorf("list = %+v", l.Items)
	}
}
