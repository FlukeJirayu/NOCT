package domain

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

var quiet = log.New(io.Discard, "", 0)

// marker stands for anything a server says. It must never be stored or logged.
const marker = "SERVER-TEXT"

// Written by hand to the shape of RFC 9083, section 5.3.
const fixture = `{
  "rdapConformance": ["rdap_level_0"], "objectClassName": "domain", "handle": "1-EXAMPLE", "ldhName": "EXAMPLE.COM",
  "status": ["active"],
  "entities": [
    {"objectClassName": "entity", "roles": ["abuse"], "vcardArray": ["vcard", [["version", {}, "text", "4.0"], ["fn", {}, "text", "Abuse desk"]]]},
    {"objectClassName": "entity", "handle": "9999", "roles": ["registrar"],
     "vcardArray": ["vcard", [["version", {}, "text", "4.0"], ["fn", {}, "text", "Example Registrar, Inc."], ["adr", {}, "text", ["", "", "1 Road"]]]]}
  ],
  "events": [
    {"eventAction": "registration", "eventDate": "1995-08-14T04:00:00Z"},
    {"eventAction": "expiration", "eventDate": "2027-08-13T04:00:00Z"},
    {"eventAction": "last update of RDAP database", "eventDate": "2026-12-25T00:00:00Z"}
  ]
}`

func withEvents(events string) string {
	return `{"objectClassName": "domain", "ldhName": "example.com", "events": [` + events + `]}`
}

func TestParse(t *testing.T) {
	day := func(s string) time.Time {
		at, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return at
	}
	for name, tc := range map[string]struct {
		body string
		want Result
	}{
		"full":        {fixture, Result{State: OK, ExpiresAt: day("2027-08-13T04:00:00Z"), Registrar: "Example Registrar, Inc."}},
		"with offset": {withEvents(`{"eventAction":"Expiration","eventDate":"2027-08-13T04:00:00.5+07:00"}`), Result{State: OK, ExpiresAt: day("2027-08-13T04:00:00.5+07:00")}},
		"no event":    {withEvents(`{"eventAction":"registration","eventDate":"1995-08-14T04:00:00Z"}`), Result{State: NoRDAP}},
		"no events":   {`{"objectClassName":"domain"}`, Result{State: NoRDAP}},
		"several": {withEvents(`{"eventAction":"expiration","eventDate":"2028-01-01T00:00:00Z"},{"eventAction":"expiration","eventDate":"2027-01-01T00:00:00Z"},{"eventAction":"registrar expiration","eventDate":"2026-01-01T00:00:00Z"}`),
			Result{State: OK, ExpiresAt: day("2027-01-01T00:00:00Z")}},
		"one bad date of two": {withEvents(`{"eventAction":"expiration","eventDate":"` + marker + `"},{"eventAction":"expiration","eventDate":"2027-01-01T00:00:00Z"},{"eventAction":"expiration","eventDate":""}`),
			Result{State: OK, ExpiresAt: day("2027-01-01T00:00:00Z")}},
		"bad date":          {withEvents(`{"eventAction":"expiration","eventDate":"` + marker + `"}`), Result{State: Failed, Error: "invalid expiry date from the server"}},
		"another object":    {`{"objectClassName":"` + marker + `"}`, Result{State: Failed, Error: "invalid reply from the server"}},
		"not JSON":          {`<html>` + marker, Result{State: Failed, Error: "invalid reply from the server"}},
		"wrong types":       {`{"objectClassName":"domain","events":"` + marker + `"}`, Result{State: Failed, Error: "invalid reply from the server"}},
		"empty":             {``, Result{State: Failed, Error: "invalid reply from the server"}},
		"odd entities":      {`{"objectClassName":"domain","entities":{"a":1}}`, Result{State: NoRDAP}},
		"odd vcard":         {`{"objectClassName":"domain","entities":[{"roles":["registrar"],"vcardArray":["vcard",[["fn"],[1,2,3,4],["fn",{},"text",5]]]}]}`, Result{State: NoRDAP}},
		"registrar cleaned": {`{"objectClassName":"domain","entities":[{"roles":["registrar"],"vcardArray":["vcard",[["fn",{},"text"," A\n\u0000\u202eB` + strings.Repeat("x", 300) + `"]]]}]}`, Result{State: NoRDAP, Registrar: "AB" + strings.Repeat("x", 198) + "…"}},
	} {
		if got := parse([]byte(tc.body)); !got.ExpiresAt.Equal(tc.want.ExpiresAt) || got.State != tc.want.State || got.Error != tc.want.Error || got.Registrar != tc.want.Registrar {
			t.Errorf("%s: %+v, want %+v", name, got, tc.want)
		}
	}
}

// fakeRDAP serves /dns.json, where com, th and net are on this server, and h under /rdap/.
type fakeRDAP struct {
	*httptest.Server
	lists, lookups atomic.Int32
	list           atomic.Value // http.HandlerFunc
}

func newFake(t *testing.T, h http.HandlerFunc) *fakeRDAP {
	t.Helper()
	f := &fakeRDAP{}
	f.list.Store(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `{"version":"1.0","services":[[["com","TH"],["ftp://127.0.0.1/","%[1]s/rdap/"]],[["net"],["%[1]s/rdap"]],[["co.th"],["%[1]s/rdap/co.th/"]],[["org"],["http://registry.example/"]],[["broken"]]]}`, f.URL)
	}))
	mux := http.NewServeMux()
	mux.HandleFunc("/dns.json", func(w http.ResponseWriter, r *http.Request) {
		f.lists.Add(1)
		f.list.Load().(http.HandlerFunc)(w, r)
	})
	mux.HandleFunc("/rdap/", func(w http.ResponseWriter, r *http.Request) { f.lookups.Add(1); h(w, r) })
	f.Server = httptest.NewServer(mux)
	t.Cleanup(f.Close)
	return f
}

func newTestClient(t *testing.T, f *fakeRDAP, dir string) *Client {
	t.Helper()
	c, err := NewClient(f.URL+"/dns.json", dir, "v1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestLookup(t *testing.T) {
	var got *http.Request
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		got = r
		_, _ = io.WriteString(w, fixture)
	})
	c := newTestClient(t, f, t.TempDir())
	for name, path := range map[string]string{
		"example.com":       "/rdap/domain/example.com",
		"example.net":       "/rdap/domain/example.net", // a base URL without the slash
		"example.co.th":     "/rdap/co.th/domain/example.co.th",
		"example.in.th":     "/rdap/domain/example.in.th",
		"xn--bcher-kva.com": "/rdap/domain/xn--bcher-kva.com",
	} {
		if r := c.Lookup(t.Context(), name); r.State != OK || got.URL.Path != path {
			t.Errorf("%s: %+v at %s, want ok at %s", name, r, got.URL.Path, path)
		}
	}
	if ua := got.Header.Get("User-Agent"); ua != "noct/v1.2.3" {
		t.Errorf("User-Agent = %q", ua)
	}
	n := f.lookups.Load()
	if r := c.Lookup(t.Context(), "example.zz"); r != (Result{State: NoRDAP}) { // not in the list
		t.Errorf("not in the list: %+v, want no_rdap", r)
	}
	if r := c.Lookup(t.Context(), "example.org"); r != (Result{State: Failed, Error: errRefused.Error(), Refused: "http://registry.example/"}) {
		t.Errorf("only a plain http server: %+v, want an error", r)
	}
	if f.lookups.Load() != n || f.lists.Load() != 1 {
		t.Errorf("%d more lookups and %d lists, want 0 and 1", f.lookups.Load()-n, f.lists.Load())
	}
}

// No failure says anything that came from the server.
func TestLookupFailures(t *testing.T) {
	location := func(to string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", to)
			w.WriteHeader(http.StatusFound)
		}
	}
	for name, tc := range map[string]struct {
		h    http.HandlerFunc
		want Result
	}{
		"404": {func(w http.ResponseWriter, _ *http.Request) { http.Error(w, marker, 404) }, Result{State: NotFound}},
		"503": {func(w http.ResponseWriter, _ *http.Request) { http.Error(w, marker, http.StatusServiceUnavailable) }, Result{State: Failed, Error: "server error 503"}},
		"429": {func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Retry-After", "7200")
			http.Error(w, marker, http.StatusTooManyRequests)
		}, Result{State: Failed, Error: "rate limited by the server", RetryAfter: 2 * time.Hour}},
		"huge": {func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(make([]byte, maxReply+1)) }, Result{State: Failed, Error: "the server's reply is too large"}},
		"cut": {func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "99")
			_, _ = io.WriteString(w, marker)
		}, Result{State: Failed, Error: "invalid reply from the server"}},
		"timeout":       {func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }, Result{State: Failed, Error: "timeout after 200ms"}},
		"redirect http": {location("http://" + marker + ".example/"), Result{State: Failed, Error: errRefused.Error()}},
		"redirect ftp":  {location("ftp://127.0.0.1/" + marker), Result{State: Failed, Error: errRefused.Error()}},
		"redirect loop": {location("/rdap/" + marker), Result{State: Failed, Error: errRedirects.Error()}},
		"bad redirect":  {location("http://[" + marker), Result{State: Failed, Error: "invalid reply from the server"}},
	} {
		f := newFake(t, tc.h)
		c := newTestClient(t, f, t.TempDir())
		c.timeout = 200 * time.Millisecond
		if tc.want.Error == errRefused.Error() {
			tc.want.Refused = f.URL + "/rdap/"
		}
		if got := c.Lookup(t.Context(), "example.com"); got != tc.want {
			t.Errorf("%s: %+v, want %+v", name, got, tc.want)
		}
		if n := f.lookups.Load(); n > maxRedirects+1 {
			t.Errorf("%s: %d requests", name, n)
		}
	}
}

func TestRedirectFollowed(t *testing.T) {
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/rdap/v2" {
			http.Redirect(w, r, "/rdap/v2", http.StatusMovedPermanently)
			return
		}
		_, _ = io.WriteString(w, fixture)
	})
	if r := newTestClient(t, f, t.TempDir()).Lookup(t.Context(), "example.com"); r.State != OK {
		t.Errorf("%+v", r)
	}
}

// Retry-After covers every domain on that server, and no longer than it says.
func TestRetryAfterHoldsServer(t *testing.T) {
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	header := "3600"
	f := newFake(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", header)
		w.WriteHeader(429)
	})
	c := newTestClient(t, f, t.TempDir())
	c.now = func() time.Time { return now }
	c.Lookup(t.Context(), "example.com")
	now = now.Add(time.Minute)
	if r := c.Lookup(t.Context(), "example.in.th"); f.lookups.Load() != 1 || r.RetryAfter != 59*time.Minute || !r.Held {
		t.Errorf("second domain: %+v after %d requests, want none sent", r, f.lookups.Load())
	}
	now = now.Add(time.Hour)
	c.Lookup(t.Context(), "example.in.th")
	if f.lookups.Load() != 2 {
		t.Errorf("%d requests after the pause, want 2", f.lookups.Load())
	}
	header = "" // a 429 that names no time
	now = now.Add(2 * time.Hour)
	c.Lookup(t.Context(), "example.com")
	if r := c.Lookup(t.Context(), "example.in.th"); f.lookups.Load() != 3 || r.RetryAfter != time.Hour {
		t.Errorf("429 without Retry-After: %+v after %d requests, want an hour", r, f.lookups.Load())
	}
	for v, want := range map[string]time.Duration{
		"": 0, "-5": 0, "soon": 0, "60": time.Minute, "99999999999999": maxRetryAfter, "99999999999999999999": 0,
		now.Add(time.Hour).Format(http.TimeFormat): time.Hour, now.Add(-time.Hour).Format(http.TimeFormat): 0,
	} {
		if got := c.retryAfter(v); got != want {
			t.Errorf("Retry-After %q = %s, want %s", v, got, want)
		}
	}
}

func TestBootstrapCache(t *testing.T) {
	f := newFake(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, fixture) })
	dir := t.TempDir()
	now := time.Now()
	client := func() *Client {
		c := newTestClient(t, f, dir)
		c.now = func() time.Time { return now }
		return c
	}
	want := func(c *Client, lists int32, state string) {
		t.Helper()
		if r := c.Lookup(t.Context(), "example.com"); r.State != state || f.lists.Load() != lists {
			t.Errorf("%+v after %d fetches of the list, want %s after %d", r, f.lists.Load(), state, lists)
		}
	}
	c := client()
	want(c, 1, OK)
	want(client(), 1, OK) // a restart reads the file
	now = now.Add(6 * 24 * time.Hour)
	want(c, 1, OK)
	want(client(), 1, OK)

	// A week later it is fetched again. While that fails, the old list still works, and the
	// next try waits.
	good := f.list.Load()
	f.list.Store(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { http.Error(w, marker, 500) }))
	now = now.Add(2 * 24 * time.Hour)
	want(c, 2, OK)
	want(c, 2, OK)
	f.list.Store(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"services":[]}`) }))
	now = now.Add(bootstrapRetry)
	want(c, 3, OK)
	f.list.Store(good)
	now = now.Add(bootstrapRetry)
	want(c, 4, OK)
	want(c, 4, OK)

	// A damaged file is ignored.
	if err := os.WriteFile(filepath.Join(dir, "rdap-dns.json"), []byte(marker), 0o600); err != nil {
		t.Fatal(err)
	}
	want(client(), 5, OK)
}

func TestBootstrapUnavailable(t *testing.T) {
	f := newFake(t, func(http.ResponseWriter, *http.Request) { t.Error("lookup without a list") })
	f.list.Store(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { http.Error(w, marker, http.StatusBadGateway) }))
	c := newTestClient(t, f, t.TempDir())
	for range 3 { // one fetch for all domains
		r := c.Lookup(context.Background(), "example.com")
		if r.State != Failed || r.Error != "list of registries: server error 502" || r.RetryAfter <= 0 || f.lists.Load() != 1 {
			t.Errorf("%+v after %d fetches", r, f.lists.Load())
		}
	}
}

func TestBootstrapURL(t *testing.T) {
	for u, ok := range map[string]bool{
		DefaultBootstrapURL: true, "https://93.184.215.14/": true, "https://127.0.0.1/": false, "https://10.0.0.1/": false, "https://localhost/": false, "https://127.1/": false,
		"http://127.0.0.1:1/dns.json": true, "http://[::1]:1/": true,
		"http://data.example/dns.json": false, "http://localhost/": false, "https://": false, "https://a:b@data.example/": false, "file:///etc/passwd": false, "": false,
	} {
		if _, err := NewClient(u, t.TempDir(), ""); (err == nil) != ok {
			t.Errorf("NewClient(%q) = %v", u, err)
		}
	}
	// With the real list, plain http is refused even to this machine.
	c, _ := NewClient(DefaultBootstrapURL, t.TempDir(), "")
	if list := c.parseList([]byte(`{"services":[[["com"],["http://127.0.0.1/"]],[["net"],["https://127.0.0.1/","https://[::ffff:10.0.0.1]/","https://169.254.169.254/","https://rdap.example.com/"]],[["org"],["https://192.168.1.1/"]]]}`)); len(list) != 3 || list["net"] != "https://rdap.example.com/" {
		t.Errorf("list = %v", list)
	}
}

// Which hosts may be asked at all. What a name points to is checked when dialing.
func TestAllowedHosts(t *testing.T) {
	for host, want := range map[string]bool{
		"rdap.example.com": true, "RDAP.Example.COM": true, "rdap.example.com.": true, "my_rdap.example.com": true,
		"rdap.nic.newtld": true, "nic.newbrand": true, "RDAP.NIC.NEWTLD.": true, // not in the public suffix list
		"rdap.nic.ไทย": true, "rdap.nic.xn--o3cw4h": true, "rdap.nic.XN--O3CW4H.": true, "rdap。nic。ไทย": true, "rdap.nic.xn--newtld": true,
		"localhost": false, "localhost.": false, "LOCALHOST": false, "ไทย": false, ".": false, ".com": false, "a..": false, "": false,
		"nas.local": false, "registry.lan": false, "Registry.LAN.": false, "metadata.google.internal": false, "rdap.corp": false,
		"home.arpa": false, "home.arpa.": false, "nas.home.arpa": false, "a.localhost": false, "a.test": false, "a.invalid": false,
		"registry.example": false, "a.onion": false, "registry。lan": false,
		"rdap.mylan": true, "lan.newtld": true, "myhome.arpa": true, "rdap.example.net": true, // only whole labels count
		"127.1": false, "2130706433": false, "0x7f.1": false, "1.0x7f": false, "0177.0.0.1": false, "127.0.0.1.": false, "127。0。0。1": false, "１２７.0.0.1": false,
		"127.0.0.1": false, "10.0.0.1": false, "169.254.169.254": false, "100.64.0.1": false, "93.184.215.14": true,
		"[::1]": false, "[::ffff:127.0.0.1]": false, "[fd12::1]": false, "[fe80::1%25en0]": false, "[2606:2800:21f::1]": true,
	} {
		u, err := url.Parse("https://" + host + "/")
		if err != nil {
			t.Errorf("%q: %v", host, err)
			continue
		}
		if got := allowed(u, false); got != want {
			t.Errorf("allowed(%q) = %v", host, got)
		}
		u.Scheme = "http"
		if allowed(u, false) {
			t.Errorf("http to %q is allowed", host)
		}
	}
}

func TestPublic(t *testing.T) {
	for ip, want := range map[string]bool{
		"93.184.215.14": true, "2606:2800:21f::1": true, "2001:500:88::1": true, "::ffff:93.184.215.14": true, "64:ff9b::5db8:d70e": true,
		"127.0.0.1": false, "::1": false, "::ffff:127.0.0.1": false, "::127.0.0.1": false, "10.1.2.3": false, "::ffff:10.1.2.3": false, "172.16.0.1": false,
		"192.168.0.1": false, "169.254.169.254": false, "fe80::1": false, "fe80::1%en0": false, "100.64.0.1": false, "100.127.255.255": false,
		"100.128.0.1": true, "fc00::1": false, "fd12::1": false, "224.0.0.1": false, "ff02::1": false, "0.0.0.0": false, "0.1.2.3": false, "::": false,
		"255.255.255.255": false, "192.0.2.1": false, "2001:db8::1": false, "2002:7f00:1::1": false, "64:ff9b::7f00:1": false, "64:ff9b::a00:1": false, "64:ff9b:1::a00:1": false,
	} {
		if got := public(netip.MustParseAddr(ip)); got != want {
			t.Errorf("public(%s) = %v", ip, got)
		}
	}
}

// production makes a client as it runs for users, except that it trusts the certificate of a TLS
// server on this machine, which stands for a service in the local network, and that every name
// resolves to that server.
func production(t *testing.T, proxy func(*http.Request) (*url.URL, error)) (c *Client, tr *transport, local *httptest.Server, hits *atomic.Int32) {
	t.Helper()
	hits = &atomic.Int32{}
	local = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = io.WriteString(w, fixture)
	}))
	local.Config.ErrorLog = quiet
	local.StartTLS()
	t.Cleanup(local.Close)
	c, err := NewClient(DefaultBootstrapURL, t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	c.loadedAt = c.now()
	tr = newTransport(proxy)
	roots := x509.NewCertPool()
	roots.AddCert(local.Certificate())
	for _, h := range []*http.Transport{tr.direct, tr.proxied} {
		h.TLSClientConfig = &tls.Config{RootCAs: roots}
	}
	resolve(tr.direct, local)
	c.transport = tr
	return c, tr, local, hits
}

func resolve(h *http.Transport, to *httptest.Server) {
	dial := h.DialContext
	h.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if host, _, _ := net.SplitHostPort(addr); net.ParseIP(host) == nil {
			addr = to.Listener.Addr().String()
		}
		return dial(ctx, network, addr)
	}
}

// redirecting answers for rdap.example.net and passes every other request on.
type redirecting struct {
	http.RoundTripper
	to string
}

func (r redirecting) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Host != "rdap.example.net" {
		return r.RoundTripper.RoundTrip(req)
	}
	return &http.Response{StatusCode: 302, Header: http.Header{"Location": {r.to}}, Body: http.NoBody, Request: req}, nil
}

func noProxy(*http.Request) (*url.URL, error) { return nil, nil }

// Neither the list nor a redirect can reach a server in the local network, by address or by name.
func TestLocalNetworkUnreachable(t *testing.T) {
	c, tr, local, hits := production(t, noProxy)
	refused := func(what string) {
		t.Helper()
		if r := c.Lookup(t.Context(), "example.com"); r != (Result{State: Failed, Error: errRefused.Error(), Refused: c.servers["com"]}) || hits.Load() != 0 {
			t.Errorf("%s: %+v, %d requests arrived", what, r, hits.Load())
		}
	}
	// The certificate counts for every name, so that only the address can stop a request.
	tr.direct.TLSClientConfig.ServerName = "example.com"
	names := []string{"https://example.com", "https://rdap.nic.newtld/", "https://nic.newbrand", "https://RDAP.nic.ไทย/", "https://rdap.nic.xn--o3cw4h./", "https://registry.newtld"}
	for _, target := range append([]string{local.URL}, names...) {
		c.servers = map[string]string{"com": target}
		refused("direct to " + target)
		c.servers = map[string]string{"com": "https://rdap.example.net/"}
		c.transport = redirecting{tr, target}
		refused("redirect to " + target)
		c.transport = tr
	}

	// Without the check at dialing, the same request arrives: the test is not refused by accident.
	tr.direct.DialContext = (&net.Dialer{}).DialContext
	resolve(tr.direct, local)
	for i, name := range names {
		c.servers = map[string]string{"com": name}
		if r := c.Lookup(t.Context(), "example.com"); r.State != OK || hits.Load() != int32(i+1) {
			t.Errorf("without the check, %s: %+v, %d requests", name, r, hits.Load())
		}
	}
}

// The same with a name that the system's own resolver turns into 127.0.0.1.
func TestResolvedToLoopback(t *testing.T) {
	_, _, local, hits := production(t, noProxy)
	tr := newTransport(noProxy)
	tr.direct.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	_, port, _ := net.SplitHostPort(local.Listener.Addr().String())
	get := func() error {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://localhost:"+port, nil)
		resp, err := tr.RoundTrip(req)
		if err == nil {
			_ = resp.Body.Close()
		}
		return err
	}
	if err := get(); !errors.Is(err, errRefused) || hits.Load() != 0 {
		t.Errorf("err = %v, %d requests arrived", err, hits.Load())
	}
	tr.direct.DialContext = (&net.Dialer{}).DialContext
	if err := get(); err != nil || hits.Load() != 1 {
		t.Errorf("without the check: %v, %d requests", err, hits.Load())
	}
}

// A proxy may be local. It gets public names only, never a local address.
func TestProxy(t *testing.T) {
	var asked []string
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.Method+" "+r.Host)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer proxy.Close()
	u, _ := url.Parse(proxy.URL)
	c, tr, local, _ := production(t, http.ProxyURL(u))
	c.servers = map[string]string{"com": "https://example.com"}
	if r := c.Lookup(t.Context(), "example.com"); r.State != Failed || len(asked) != 1 || asked[0] != "CONNECT example.com:443" {
		t.Errorf("%+v, proxy got %v", r, asked)
	}
	c.servers = map[string]string{"com": "https://rdap.example.net/"}
	for _, to := range []string{local.URL, "https://localhost/", "https://10.0.0.1/", "https://registry.lan/"} {
		c.transport = redirecting{tr, to}
		if r := c.Lookup(t.Context(), "example.com"); r.Error != errRefused.Error() || len(asked) != 1 {
			t.Errorf("redirect to %s: %+v, proxy got %v", to, r, asked)
		}
	}
}

// Go's text for these errors quotes names that a server chose.
func TestCleanErrors(t *testing.T) {
	c, tr, local, _ := production(t, noProxy)
	host := strings.ToLower(marker)
	wrap := func(err error) error { return &url.Error{Op: "Get", URL: "https://" + marker, Err: err} }
	for want, err := range map[error]error{
		errNameNotFound: wrap(&net.OpError{Op: "dial", Err: &net.DNSError{Err: "no such host", Name: marker, IsNotFound: true}}),
		errConnection:   wrap(&net.OpError{Op: "dial", Err: errors.New(marker)}),
		errInvalidReply: wrap(errors.New("malformed HTTP response " + marker)),
	} {
		if got := c.clean(t.Context(), err); !errors.Is(got, want) {
			t.Errorf("clean(%v) = %v, want %v", err, got, want)
		}
	}
	if got := c.clean(t.Context(), wrap(&net.DNSError{Name: marker, IsTimeout: true})).Error(); got != "timeout after 10s" {
		t.Errorf("DNS timeout = %q", got)
	}
	// A real certificate for other names than the one asked for.
	tr.direct.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, local.Listener.Addr().String())
	}
	c.servers = map[string]string{"com": "https://" + host + ".example.org"}
	if r := c.Lookup(t.Context(), "example.com"); r != (Result{State: Failed, Error: "certificate not trusted"}) {
		t.Errorf("wrong certificate: %+v", r)
	}
}
