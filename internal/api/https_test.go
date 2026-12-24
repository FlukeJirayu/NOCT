package api

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"
)

// proxied is a client as seen from behind a reverse proxy: the server trusts its address, and
// it returns the Secure session cookie although the connection itself is plain http.
type proxied struct {
	*client
	cookie string
}

func newProxied(t *testing.T, publicURL string, trusted bool) *proxied {
	c := newClient(t, newTestServer(t, publicURL, false))
	c.c.Jar = nil
	if trusted {
		v, _ := testServers.Load(c.srv.URL)
		v.(*Server).Sessions.Config.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}
	}
	return &proxied{client: c}
}

// send is do with X-Forwarded-Proto set to proto, unless that is empty.
func (c *proxied) send(method, path, proto string, body any) (int, string) {
	c.t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(method, c.srv.URL+"/api/v1"+path, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Requested-With", "fetch")
	req.Header.Set("Cookie", c.cookie)
	if proto != "" {
		req.Header.Set("X-Forwarded-Proto", proto)
	}
	res, err := c.c.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	if ck := res.Cookies(); len(ck) == 1 {
		c.cookie = ck[0].Name + "=" + ck[0].Value
	}
	out, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(out)
}

// With an https PUBLIC_URL, a password or key must not be accepted over plain http.
func TestSecretsNeedHTTPS(t *testing.T) {
	const root, sub = "https://status.example.com", "https://example.com/noct"
	for _, tc := range []struct {
		name, publicURL string
		trusted         bool
		proto           string
		ok              bool
	}{
		{"no header", root, true, "", false},
		{"trusted proxy", root, true, "https", true},
		{"untrusted peer", root, false, "https", false},
		{"header http", root, true, "http", false},
		{"mixed case", root, true, "HTTPS", true},
		{"https, http", root, true, "https, http", false},
		{"sub-path, no header", sub, true, "", false},
		{"sub-path, trusted proxy", sub, true, "https", true},
		{"http PUBLIC_URL", "http://status.example.com", false, "", true},
		{"http PUBLIC_URL, header http", "http://status.example.com", true, "http", true},
		{"no PUBLIC_URL", "", false, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newProxied(t, tc.publicURL, tc.trusted)
			for _, op := range []struct {
				method, path string
				body         any
				want         int
			}{
				{"POST", "/auth/setup", admin, 201},
				{"POST", "/auth/login", admin, 200},
				{"POST", "/api-keys", map[string]string{"name": "ci"}, 201},
				{"GET", "/export?secrets=true", nil, 200},
				{"POST", "/import", map[string]any{"noct": map[string]int{"format": 1}, "monitors": []any{}, "notifications": []any{}}, 200},
				{"PUT", "/auth/password", map[string]string{"currentPassword": admin["password"], "newPassword": "new password 1"}, 204},
			} {
				got, body := c.send(op.method, op.path, tc.proto, op.body)
				if tc.ok {
					if got != op.want {
						t.Errorf("%s = %d %s, want %d", op.path, got, body, op.want)
					}
					continue
				}
				var p Problem
				if err := json.Unmarshal([]byte(body), &p); err != nil || got != 403 || p.Type == nil || *p.Type != httpsRequired || p.Detail == nil || !strings.Contains(*p.Detail, "TRUSTED_PROXIES") {
					t.Errorf("%s = %d %s, want the https-required problem", op.path, got, body)
				}
			}
			if got, body := c.send("GET", "/healthz", tc.proto, nil); got != 200 || strings.Contains(body, `"setupRequired":true`) == tc.ok {
				t.Errorf("healthz = %d %s", got, body)
			}
		})
	}
}

// A refusal must not lock the admin out of the https address or tell a right password from
// a wrong one, and scraping with an API key goes on over plain http.
func TestPlainHTTPRefusalSideEffects(t *testing.T) {
	c := newProxied(t, "https://status.example.com", true)
	if got, body := c.send("POST", "/auth/setup", "https", admin); got != 201 {
		t.Fatalf("setup = %d %s", got, body)
	}
	wrong := map[string]string{"username": "admin", "password": "wrong password"}
	_, want := c.send("POST", "/auth/login", "", admin)
	for range 10 {
		if got, body := c.send("POST", "/auth/login", "", wrong); got != 403 || body != want {
			t.Fatalf("wrong password = %d %s, want the answer for the right one: %s", got, body, want)
		}
	}
	if got, body := c.send("POST", "/auth/login", "https", admin); got != 200 {
		t.Errorf("login over https after refusals = %d %s, want 200", got, body)
	}

	_, body := c.send("POST", "/api-keys", "https", map[string]string{"name": "scraper"})
	var k createdKey
	if err := json.Unmarshal([]byte(body), &k); err != nil || k.Token == "" {
		t.Fatalf("create key: %s", body)
	}
	for _, path := range []string{"/metrics", "/api/v1/monitors"} {
		if res := bearer(t, c.client, "GET", path, k.Token); res.StatusCode != 200 {
			t.Errorf("%s over http = %d, want 200", path, res.StatusCode)
		}
	}
}

// The line must hold what a locked-out operator needs: the address to put in TRUSTED_PROXIES
// (without a port, which that setting refuses) or the header that the proxy sent.
func TestRefusalLog(t *testing.T) {
	c := newProxied(t, "https://status.example.com", true)
	v, _ := testServers.Load(c.srv.URL)
	s := v.(*Server)
	var buf bytes.Buffer
	s.Log = slog.New(slog.NewJSONHandler(&buf, nil))
	h, err := NewHandler(s)
	if err != nil {
		t.Fatal(err)
	}
	login := func(remote, proto string) string {
		buf.Reset()
		r := httptest.NewRequest("POST", "/api/v1/auth/login", strings.NewReader(`{"username":"admin","password":"correct horse"}`))
		r.RemoteAddr = remote
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Requested-With", "fetch")
		r.Header.Set("X-Forwarded-Proto", proto)
		h.ServeHTTP(httptest.NewRecorder(), r)
		if strings.Contains(buf.String(), "correct horse") {
			t.Errorf("the password is in the log: %s", &buf)
		}
		return buf.String()
	}
	for _, tc := range []struct {
		remote, proto string
		want          []string
	}{
		{"203.0.113.5:53412", "https", []string{`"peer":"203.0.113.5"`, `"trusted":false`, "add its address", `"x_forwarded_proto":"https"`}},
		{"127.0.0.1:53412", "http", []string{`"peer":"127.0.0.1"`, `"trusted":true`, "did not send", `"x_forwarded_proto":"http"`}},
		{"127.0.0.2:1", strings.Repeat("x", 100), []string{`"x_forwarded_proto":"` + strings.Repeat("x", 32) + `"`}},
	} {
		line := login(tc.remote, tc.proto)
		for _, want := range tc.want {
			if !strings.Contains(line, want) {
				t.Errorf("%s: log %q has no %s", tc.remote, line, want)
			}
		}
	}
	if line := login("203.0.113.5:9", "https"); line != "" {
		t.Errorf("second line within a minute for the same peer: %s", line)
	}
}

func TestRefusalLogLimit(t *testing.T) {
	l := refusalLog[netip.Addr]{last: map[netip.Addr]time.Time{}}
	now := time.Now()
	proxy, scanner := netip.MustParseAddr("10.0.0.1"), netip.MustParseAddr("203.0.113.5")
	if !l.allow(scanner, now) || l.allow(scanner, now.Add(59*time.Second)) {
		t.Error("want one line a minute for a peer")
	}
	if !l.allow(proxy, now) {
		t.Error("another peer's line hides the proxy")
	}
	if !l.allow(scanner, now.Add(time.Minute)) {
		t.Error("no line after a minute")
	}
	lines := 0
	for ip := netip.MustParseAddr("2001:db8::1"); ip != netip.MustParseAddr("2001:db8::3e8"); ip = ip.Next() {
		if l.allow(ip, now.Add(time.Hour)) {
			lines++
		}
	}
	if lines != maxRefusalSources || len(l.last) != maxRefusalSources {
		t.Errorf("%d lines and %d peers kept, want %d", lines, len(l.last), maxRefusalSources)
	}
}
