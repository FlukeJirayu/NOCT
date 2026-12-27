package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/store"
)

func TestClientIP(t *testing.T) {
	cfg, err := ParseConfig("", "10.0.0.0/8, 127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, remote, xff, want string
	}{
		{"direct client ignores XFF", "203.0.113.9:5000", "1.2.3.4", "203.0.113.9"},
		{"trusted proxy uses XFF", "127.0.0.1:5000", "198.51.100.7", "198.51.100.7"},
		{"right-most untrusted hop wins", "10.0.0.2:5000", "6.6.6.6, 198.51.100.7, 10.0.0.1", "198.51.100.7"},
		{"trusted proxy without XFF", "10.0.0.2:5000", "", "10.0.0.2"},
		{"garbage XFF stops the walk", "10.0.0.2:5000", "nonsense", "10.0.0.2"},
		{"ipv4-mapped ipv6", "[::ffff:127.0.0.1]:5000", "198.51.100.7", "198.51.100.7"},
	}
	// A CDN in front of the proxy: the proxy adds the CDN's address after the client's.
	const fromCDN = "198.51.100.7, 192.0.2.44"
	cdn, err := ParseConfig("", "10.0.0.0/8, 192.0.2.0/24")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, xff, want string
		cfg             Config
	}{
		{"CDN not trusted: all its users share its address", fromCDN, "192.0.2.44", cfg},
		{"CDN trusted: the client it reports", fromCDN, "198.51.100.7", cdn},
		{"CDN trusted, request around it: the real sender", "192.0.2.44, 203.0.113.9", "203.0.113.9", cdn},
	} {
		r := httptest.NewRequest("POST", "/", nil)
		r.RemoteAddr = "10.0.0.2:5000"
		r.Header.Set("X-Forwarded-For", c.xff)
		if got := c.cfg.ClientIP(r); got != netip.MustParseAddr(c.want) {
			t.Errorf("%s: got %v, want %s", c.name, got, c.want)
		}
	}
	for _, c := range cases {
		r := httptest.NewRequest("POST", "/", nil)
		r.RemoteAddr = c.remote
		if c.xff != "" {
			r.Header.Set("X-Forwarded-For", c.xff)
		}
		if got := cfg.ClientIP(r); got != netip.MustParseAddr(c.want) {
			t.Errorf("%s: got %v, want %s", c.name, got, c.want)
		}
	}
}

func TestParseConfig(t *testing.T) {
	for _, bad := range [][2]string{{"ftp://x", ""}, {"monitor.example.com", ""}, {"", "not-an-ip"}} {
		if _, err := ParseConfig(bad[0], bad[1]); err == nil {
			t.Errorf("ParseConfig(%q, %q) accepted", bad[0], bad[1])
		}
	}
	for url, secure := range map[string]bool{"": false, "http://lan:8080": false, "https://monitor.example.com": true} {
		c, err := ParseConfig(url, "")
		if err != nil || c.Secure() != secure {
			t.Errorf("ParseConfig(%q).Secure() = %v (err %v), want %v", url, c.Secure(), err, secure)
		}
	}
}

func TestLimiter(t *testing.T) {
	var l Limiter
	ip := netip.MustParseAddr("192.0.2.1")
	for range failBurst + 1 { // a correct password must not use up an attempt
		if _, ok := l.Reserve(ip); !ok {
			t.Fatal("blocked after only successful attempts")
		}
		l.Release(ip, false)
	}
	for i := range failBurst {
		if _, ok := l.Reserve(ip); !ok {
			t.Fatalf("blocked after %d failures", i)
		}
		l.Release(ip, true)
	}
	d, ok := l.Reserve(ip)
	if ok || d <= 0 || d > failEvery {
		t.Errorf("after %d failures: ok=%v retryAfter=%v", failBurst, ok, d)
	}
	if _, ok := l.Reserve(netip.MustParseAddr("192.0.2.2")); !ok {
		t.Error("another IP is blocked")
	}
}

func TestLimiterParallel(t *testing.T) {
	var l Limiter
	var wg sync.WaitGroup
	var allowed atomic.Int32
	ip := netip.MustParseAddr("192.0.2.1")
	for range 50 {
		wg.Go(func() {
			if _, ok := l.Reserve(ip); ok {
				allowed.Add(1)
			}
		})
	}
	wg.Wait()
	if n := allowed.Load(); n != failBurst {
		t.Errorf("%d attempts in progress together, want %d", n, failBurst)
	}
	l.Release(ip, false)
	if _, ok := l.Reserve(ip); !ok {
		t.Error("blocked after a pending attempt succeeded")
	}
}

func TestLimiterClientKey(t *testing.T) {
	for _, tc := range []struct {
		a, b   string
		shared bool
	}{
		{"2001:db8:0:1::1", "2001:db8:0:1:ffff::2", true},
		{"2001:db8:0:1::1", "2001:db8:0:2::1", false},
		{"192.0.2.1", "::ffff:192.0.2.1", true},
		{"::ffff:192.0.2.1", "::ffff:192.0.2.2", false},
	} {
		var l Limiter
		for range failBurst {
			l.Reserve(netip.MustParseAddr(tc.a))
			l.Release(netip.MustParseAddr(tc.a), true)
		}
		if _, ok := l.Reserve(netip.MustParseAddr(tc.b)); ok == tc.shared {
			t.Errorf("%s after failures from %s: allowed=%v, want shared bucket=%v", tc.b, tc.a, ok, tc.shared)
		}
	}
}

func TestSessionRenewal(t *testing.T) {
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	ctx := context.Background()
	u, err := st.CreateUser(ctx, store.CreateUserParams{Username: "a", PasswordHash: "x"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	s := &Sessions{Store: st, Now: func() time.Time { return now }}
	c, err := s.Create(ctx, st.Queries, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	req := func() *http.Request {
		r := httptest.NewRequest("GET", "/", nil)
		r.AddCookie(c)
		return r
	}

	if _, _, renew, err := s.Authenticate(req()); err != nil || renew != nil {
		t.Fatalf("fresh session: renew=%v err=%v, want no renewal", renew, err)
	}
	now = now.Add(2 * time.Hour)
	if _, _, renew, err := s.Authenticate(req()); err != nil || renew == nil {
		t.Fatalf("after 2h: renew=%v err=%v, want renewal", renew, err)
	}
	now = now.Add(SessionTTL + time.Minute)
	if _, _, _, err := s.Authenticate(req()); err != ErrNoSession {
		t.Errorf("expired session: err=%v, want ErrNoSession", err)
	}
}

// PUBLIC_URL's path is the sub-path Noct is served under: it scopes the cookie, and odd
// paths are refused because the path is written into the page.
func TestBasePath(t *testing.T) {
	for in, want := range map[string]string{
		"":                           "",
		"https://x.example":          "",
		"https://x.example/":         "",
		"https://x.example/noct":     "/noct",
		"https://x.example/noct/":    "/noct",
		"https://x.example/a/b-c_1/": "/a/b-c_1",
	} {
		cfg, err := ParseConfig(in, "")
		if err != nil || cfg.BasePath() != want {
			t.Errorf("%q: base path %q err %v, want %q", in, cfg.BasePath(), err, want)
		}
	}
	for _, bad := range []string{`https://x.example/a"b`, "https://x.example/a//b", "https://x.example/a?x=1", "https://x.example/a#f", "https://x.example/<s>"} {
		if _, err := ParseConfig(bad, ""); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}

	cfg, _ := ParseConfig("https://x.example/noct", "")
	if c := (&Sessions{Config: cfg}).cookie("v", time.Time{}); c.Path != "/noct/" {
		t.Errorf("cookie path %q, want /noct/", c.Path)
	}
	if c := (&Sessions{}).cookie("v", time.Time{}); c.Path != "/" {
		t.Errorf("cookie path %q, want /", c.Path)
	}
}

// BaseURL goes into alerts, so it must join with a path and must not carry a password.
func TestBaseURL(t *testing.T) {
	for in, want := range map[string]string{
		"":                                 "",
		"https://example.com":              "https://example.com",
		"http://example.com:8080/":         "http://example.com:8080",
		"https://example.com/noct/":        "https://example.com/noct",
		"https://user:pw@example.com/noct": "https://example.com/noct",
	} {
		cfg, err := ParseConfig(in, "")
		if err != nil || cfg.BaseURL() != want {
			t.Errorf("%q: %q err %v, want %q", in, cfg.BaseURL(), err, want)
		}
	}
}

// An IPv4-mapped entry means the IPv4 address, which is how peers are compared.
func TestTrustedProxiesIPv4Mapped(t *testing.T) {
	for _, entry := range []string{"::ffff:127.0.0.1", "::ffff:127.0.0.0/104", "127.0.0.1"} {
		cfg, err := ParseConfig("", entry)
		if err != nil {
			t.Fatal(err)
		}
		for _, remote := range []string{"127.0.0.1:1", "[::ffff:127.0.0.1]:1"} {
			if r := (&http.Request{RemoteAddr: remote}); !cfg.Trusted(Peer(r)) {
				t.Errorf("%s does not match %s", entry, remote)
			}
		}
		if cfg.Trusted(netip.MustParseAddr("128.0.0.1")) {
			t.Errorf("%s matches 128.0.0.1", entry)
		}
	}
}

func TestOverHTTPS(t *testing.T) {
	cfg, err := ParseConfig("https://status.example.com", "10.0.0.0/8")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, remote string
		proto        []string
		want         bool
	}{
		{"no header", "10.0.0.1:1", nil, false},
		{"trusted peer", "10.0.0.1:1", []string{"https"}, true},
		{"trusted peer, IPv4-mapped", "[::ffff:10.0.0.1]:1", []string{"https"}, true},
		{"untrusted peer", "203.0.113.5:1", []string{"https"}, false},
		{"plain http", "10.0.0.1:1", []string{"http"}, false},
		{"mixed case", "10.0.0.1:1", []string{" HttpS "}, true},
		{"empty", "10.0.0.1:1", []string{""}, false},
		{"client's value kept by an appending proxy", "10.0.0.1:1", []string{"https, http"}, false},
		{"the same as two headers", "10.0.0.1:1", []string{"https", "http"}, false},
		{"plain http to the outer proxy", "10.0.0.1:1", []string{"http, https"}, false},
		{"https on every hop", "10.0.0.1:1", []string{"https, https"}, true},
	} {
		r := httptest.NewRequest("POST", "/", nil)
		r.RemoteAddr = c.remote
		r.Header["X-Forwarded-Proto"] = c.proto
		if got := cfg.OverHTTPS(r); got != c.want {
			t.Errorf("%s: OverHTTPS = %v, want %v", c.name, got, c.want)
		}
	}
}
