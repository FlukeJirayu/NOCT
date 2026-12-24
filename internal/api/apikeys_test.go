package api

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// bearer sends a request with only an API key: no cookie jar and no CSRF header.
func bearer(t *testing.T, c *client, method, path, key string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(method, c.srv.URL+path, nil)
	req.Header.Set("Authorization", "Bearer "+key)
	res, err := c.srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	return res
}

type createdKey struct {
	ID     int64  `json:"id"`
	Prefix string `json:"prefix"`
	Token  string `json:"token"`
}

func newKey(t *testing.T, c *client, body map[string]any) createdKey {
	t.Helper()
	var k createdKey
	if res := c.do("POST", "/api-keys", body, &k); res.StatusCode != 201 {
		t.Fatalf("create key = %d", res.StatusCode)
	}
	return k
}

// A script calls the API with a key, and revoking it works immediately.
func TestAPIKeyLifecycle(t *testing.T) {
	c := newClient(t, newTestServer(t, "", false))
	c.do("POST", "/auth/setup", admin, nil)
	k := newKey(t, c, map[string]any{"name": "ci"})
	if !strings.HasPrefix(k.Token, "noct_") || k.Prefix != k.Token[:12] {
		t.Fatalf("token %q prefix %q", k.Token, k.Prefix)
	}

	if res := bearer(t, c, "GET", "/api/v1/monitors", k.Token); res.StatusCode != 200 {
		t.Fatalf("GET /monitors with key = %d", res.StatusCode)
	}
	if res := bearer(t, c, "GET", "/api/v1/auth/me", k.Token); res.StatusCode != 200 {
		t.Errorf("GET /auth/me with key = %d", res.StatusCode)
	}
	// Writes with a key need no CSRF header.
	req, _ := http.NewRequest("POST", c.srv.URL+"/api/v1/monitors", strings.NewReader(`{"name":"from ci","type":"push","intervalSeconds":60,"push":{}}`))
	req.Header.Set("Authorization", "Bearer "+k.Token)
	req.Header.Set("Content-Type", "application/json")
	if res, err := c.srv.Client().Do(req); err != nil || res.StatusCode != 201 {
		t.Fatalf("POST /monitors with key = %v %v", res.StatusCode, err)
	}

	var list struct {
		Items []struct {
			Prefix     string     `json:"prefix"`
			LastUsedAt *time.Time `json:"lastUsedAt"`
			Token      *string    `json:"token"`
		} `json:"items"`
	}
	c.do("GET", "/api-keys", nil, &list)
	if len(list.Items) != 1 || list.Items[0].LastUsedAt == nil || list.Items[0].Token != nil {
		t.Fatalf("list = %+v; want one key, used, without its token", list.Items)
	}

	if res := c.do("DELETE", "/api-keys/"+itoa(k.ID), nil, nil); res.StatusCode != 204 {
		t.Fatalf("delete = %d", res.StatusCode)
	}
	if res := bearer(t, c, "GET", "/api/v1/monitors", k.Token); res.StatusCode != 401 {
		t.Errorf("GET /monitors with revoked key = %d, want 401", res.StatusCode)
	}
	if res := c.do("DELETE", "/api-keys/"+itoa(k.ID), nil, nil); res.StatusCode != 404 {
		t.Errorf("delete again = %d, want 404", res.StatusCode)
	}
}

func TestAPIKeyRules(t *testing.T) {
	c := newClient(t, newTestServer(t, "", false))
	c.do("POST", "/auth/setup", admin, nil)
	k := newKey(t, c, map[string]any{"name": "ci"})

	// Expired key.
	exp := newKey(t, c, map[string]any{"name": "short", "expiresAt": time.Now().Add(time.Hour).Format(time.RFC3339)})
	if _, err := c.store().W.Exec("UPDATE api_keys SET expires_at = ? WHERE id = ?", time.Now().Add(-time.Second).UnixMilli(), exp.ID); err != nil {
		t.Fatal(err)
	}
	if res := bearer(t, c, "GET", "/api/v1/monitors", exp.Token); res.StatusCode != 401 {
		t.Errorf("expired key = %d, want 401", res.StatusCode)
	}
	if res := c.do("POST", "/api-keys", map[string]any{"name": "past", "expiresAt": time.Now().Add(-time.Hour).Format(time.RFC3339)}, nil); res.StatusCode != 422 {
		t.Errorf("key expiring in the past = %d, want 422", res.StatusCode)
	}
	if res := c.do("POST", "/api-keys", map[string]any{"name": "   "}, nil); res.StatusCode != 422 {
		t.Errorf("blank name = %d, want 422", res.StatusCode)
	}

	for _, tc := range []struct{ method, path string }{
		{"PUT", "/api/v1/auth/password"}, // cookie only
		{"GET", "/api/v1/api-keys"},      // a key cannot list or mint keys
		{"POST", "/api/v1/api-keys"},
		{"DELETE", "/api/v1/api-keys/" + itoa(k.ID)},
	} {
		if res := bearer(t, c, tc.method, tc.path, k.Token); res.StatusCode != 401 {
			t.Errorf("%s %s with key = %d, want 401", tc.method, tc.path, res.StatusCode)
		}
	}

	// A bad bearer header is refused even beside a valid cookie.
	req, _ := http.NewRequest("GET", c.srv.URL+"/api/v1/monitors", nil)
	req.Header.Set("Authorization", "Bearer noct_wrong")
	if res, _ := c.c.Do(req); res.StatusCode != 401 {
		t.Errorf("bad key with valid cookie = %d, want 401", res.StatusCode)
	}
	// Cookie writes still need the CSRF header.
	req, _ = http.NewRequest("POST", c.srv.URL+"/api/v1/api-keys", strings.NewReader(`{"name":"x"}`))
	req.Header.Set("Content-Type", "application/json")
	if res, _ := c.c.Do(req); res.StatusCode != 403 {
		t.Errorf("cookie POST without X-Requested-With = %d, want 403", res.StatusCode)
	}
}

func TestRevokeEndsStream(t *testing.T) {
	c := newClient(t, newTestServer(t, "", false))
	c.do("POST", "/auth/setup", admin, nil)
	k := newKey(t, c, map[string]any{"name": "stream"})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", c.srv.URL+"/api/v1/events", nil)
	req.Header.Set("Authorization", "Bearer "+k.Token)
	res, err := c.srv.Client().Do(req)
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("open stream: %v %v", res, err)
	}
	defer func() { _ = res.Body.Close() }()
	if line, _ := bufio.NewReader(res.Body).ReadString('\n'); !strings.HasPrefix(line, ": connected") {
		t.Fatalf("first line %q", line)
	}
	c.do("DELETE", "/api-keys/"+itoa(k.ID), nil, nil)
	if _, err := io.Copy(io.Discard, res.Body); err != nil || ctx.Err() != nil {
		t.Fatalf("stream did not end after revoke: %v %v", err, ctx.Err())
	}
}

func TestChangePassword(t *testing.T) {
	srv := newTestServer(t, "", false)
	a, b := newClient(t, srv), newClient(t, srv)
	a.do("POST", "/auth/setup", admin, nil)
	b.do("POST", "/auth/login", admin, nil)

	if res := a.do("PUT", "/auth/password", map[string]string{"currentPassword": "nope", "newPassword": "new password 1"}, nil); res.StatusCode != 422 {
		t.Fatalf("wrong current password = %d, want 422", res.StatusCode)
	}
	if res := a.do("PUT", "/auth/password", map[string]string{"currentPassword": admin["password"], "newPassword": "new password 1"}, nil); res.StatusCode != 204 {
		t.Fatalf("change = %d", res.StatusCode)
	}
	if res := a.do("GET", "/auth/me", nil, nil); res.StatusCode != 200 {
		t.Errorf("own session after change = %d, want 200", res.StatusCode)
	}
	if res := b.do("GET", "/auth/me", nil, nil); res.StatusCode != 401 {
		t.Errorf("other session after change = %d, want 401", res.StatusCode)
	}
	c := newClient(t, srv)
	if res := c.do("POST", "/auth/login", admin, nil); res.StatusCode != 401 {
		t.Errorf("login with old password = %d, want 401", res.StatusCode)
	}
	if res := c.do("POST", "/auth/login", map[string]string{"username": "admin", "password": "new password 1"}, nil); res.StatusCode != 200 {
		t.Errorf("login with new password = %d, want 200", res.StatusCode)
	}
}

func TestMetrics(t *testing.T) {
	c := newClient(t, newTestServer(t, "", false))
	c.do("POST", "/auth/setup", admin, nil)
	k := newKey(t, c, map[string]any{"name": "prometheus"})
	if res := c.do("POST", "/monitors", map[string]any{"name": `Shop "main" \ site`, "type": "push", "intervalSeconds": 60, "push": map[string]any{}}, nil); res.StatusCode != 201 {
		t.Fatalf("create monitor = %d", res.StatusCode)
	}
	if got := quote("a\nb"); got != `"a\nb"` {
		t.Errorf("quote newline = %s", got)
	}

	// Cookie alone is not enough.
	res, err := c.c.Get(c.srv.URL + "/metrics")
	if err != nil || res.StatusCode != 401 {
		t.Fatalf("metrics with cookie = %v %v, want 401", res.StatusCode, err)
	}
	_ = res.Body.Close()

	req, _ := http.NewRequest("GET", c.srv.URL+"/metrics", nil)
	req.Header.Set("Authorization", "Bearer "+k.Token)
	res, err = c.srv.Client().Do(req)
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("metrics with key = %v %v", res.StatusCode, err)
	}
	b, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	body := string(b)
	parseMetrics(t, body)
	for _, want := range []string{
		`noct_build_info{version="test"} 1`,
		`noct_monitor_up{id="1",name="Shop \"main\" \\ site",type="push"} 0`,
		`noct_monitor_status{id="1",name="Shop \"main\" \\ site",type="push",status="pending"} 1`,
		"# TYPE noct_monitor_up gauge",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("metrics missing %q in:\n%s", want, body)
		}
	}
}
