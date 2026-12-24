package domain

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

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
	for _, name := range []string{"example.zz", "example.org"} { // not in the list; only a plain http server
		if r := c.Lookup(t.Context(), name); r.State != NoRDAP || r.Error != "" {
			t.Errorf("%s: %+v, want no_rdap", name, r)
		}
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
		"503": {func(w http.ResponseWriter, _ *http.Request) { http.Error(w, marker, http.StatusServiceUnavailable) }, Result{State: Failed, Error: "503 Service Unavailable"}},
		"429": {func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Retry-After", "7200")
			http.Error(w, marker, http.StatusTooManyRequests)
		}, Result{State: Failed, Error: "429 Too Many Requests", RetryAfter: 2 * time.Hour}},
		"huge": {func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(make([]byte, maxReply+1)) }, Result{State: Failed, Error: "the server's reply is too large"}},
		"cut": {func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "99")
			_, _ = io.WriteString(w, marker)
		}, Result{State: Failed, Error: "invalid reply from the server"}},
		"timeout":        {func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }, Result{State: Failed, Error: "timeout after 200ms"}},
		"redirect http":  {location("http://" + marker + ".example/"), Result{State: Failed, Error: "could not follow the server's redirect"}},
		"redirect ftp":   {location("ftp://127.0.0.1/" + marker), Result{State: Failed, Error: "could not follow the server's redirect"}},
		"redirect https": {location("https://127.0.0.1:1/" + marker), Result{State: Failed, Error: "could not follow the server's redirect"}},
		"redirect loop":  {location("/rdap/" + marker), Result{State: Failed, Error: "could not follow the server's redirect"}},
		"bad redirect":   {location("http://[" + marker), Result{State: Failed, Error: "invalid reply from the server"}},
	} {
		f := newFake(t, tc.h)
		c := newTestClient(t, f, t.TempDir())
		c.timeout = 200 * time.Millisecond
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
	if r := c.Lookup(t.Context(), "example.in.th"); f.lookups.Load() != 1 || r.RetryAfter != 59*time.Minute || r.State != Failed {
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
		if r.State != Failed || r.Error != "list of registries: 502 Bad Gateway" || r.RetryAfter <= 0 || f.lists.Load() != 1 {
			t.Errorf("%+v after %d fetches", r, f.lists.Load())
		}
	}
}

func TestBootstrapURL(t *testing.T) {
	for u, ok := range map[string]bool{
		DefaultBootstrapURL: true, "http://127.0.0.1:1/dns.json": true, "http://[::1]:1/": true,
		"http://data.example/dns.json": false, "http://localhost/": false, "https://": false, "https://a:b@data.example/": false, "file:///etc/passwd": false, "": false,
	} {
		if _, err := NewClient(u, t.TempDir(), ""); (err == nil) != ok {
			t.Errorf("NewClient(%q) = %v", u, err)
		}
	}
	// With the real list, plain http is refused even to this machine.
	c, _ := NewClient(DefaultBootstrapURL, t.TempDir(), "")
	if list := c.parseList([]byte(`{"services":[[["com"],["http://127.0.0.1/"]],[["net"],["https://rdap.example/"]]]}`)); len(list) != 1 || list["net"] == "" {
		t.Errorf("list = %v", list)
	}
}
