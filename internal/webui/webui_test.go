package webui

import (
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/FlukeJirayu/NOCT/web"
)

func pageOff() (enabled, searchable bool) { return false, false }

func TestHandler(t *testing.T) {
	fsys := fstest.MapFS{
		"index.html":                 {Data: []byte("<html>app</html>")},
		"robots.txt":                 {Data: []byte("User-agent: *")},
		"_app/immutable/entry/a1.js": {Data: []byte("js")},
	}
	h, err := Handler(fsys, "", pageOff)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path, body, cache string
		code              int
	}{
		{"/", "app", "no-cache", 200},
		{"/monitors/3", "app", "no-cache", 200}, // client route
		{"/notifications", "app", "no-cache", 200},
		{"/robots.txt", "User-agent", "no-cache", 200},
		{"/_app/immutable/entry/a1.js", "js", "immutable", 200},
		{"/_app/immutable/entry/gone.js", "", "", 404}, // stale asset after a release
		{"/../../etc/passwd", "invalid", "", 400},      // net/http refuses ".." outright
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", tc.path, nil))
		if rec.Code != tc.code || !strings.Contains(rec.Body.String(), tc.body) || !strings.Contains(rec.Header().Get("Cache-Control"), tc.cache) {
			t.Errorf("%s = %d %q cache %q", tc.path, rec.Code, rec.Body.String(), rec.Header().Get("Cache-Control"))
		}
		if tc.code == 200 && rec.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: missing nosniff", tc.path)
		}
	}
}

// Under a sub-path the page must load its scripts from there and tell the app its base.
func TestHandlerBasePath(t *testing.T) {
	page := `<link href="/_app/immutable/entry/start.js" rel="modulepreload">
<script>__sveltekit_x = { base: "" }; import("/_app/immutable/entry/start.js")</script>`
	fsys := fstest.MapFS{
		"index.html":                    {Data: []byte(page)},
		"_app/immutable/entry/start.js": {Data: []byte("js")},
	}
	h, err := Handler(fsys, "/noct", pageOff)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/", "/monitors/3"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		body := rec.Body.String()
		if strings.Contains(body, `"/_app/`) || strings.Count(body, `"/noct/_app/immutable/entry/start.js"`) != 2 || !strings.Contains(body, `base: "/noct"`) {
			t.Errorf("%s: page not rewritten for the base path:\n%s", path, body)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
			t.Errorf("%s: Content-Type %q", path, ct)
		}
	}
	// The proxy strips the sub-path, so assets are still requested from the root here.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/_app/immutable/entry/start.js", nil))
	if rec.Code != 200 || rec.Body.String() != "js" {
		t.Errorf("asset = %d %q", rec.Code, rec.Body.String())
	}

	// A build without the markers must fail at startup, not serve a page that cannot load.
	if _, err := Handler(fstest.MapFS{"index.html": {Data: []byte("<html>app</html>")}}, "/noct", pageOff); err == nil {
		t.Error("no error for an index.html without base path markers")
	}
}

// Browsers and link previews ask for /favicon.ico whatever the page names. The proxy or main
// strips the sub-path, so the request is the same in both set-ups.
func TestHandlerFavicon(t *testing.T) {
	icon, err := os.ReadFile("../../web/static/favicon.ico")
	if err != nil {
		t.Fatal(err)
	}
	page := `<script src="/_app/start.js"></script><script>x = { base: "" }</script>`
	static := fstest.MapFS{"index.html": {Data: []byte(page)}, "favicon.ico": {Data: icon}}
	for _, base := range []string{"", "/noct"} {
		h, err := Handler(static, base, pageOff)
		if err != nil {
			t.Fatal(err)
		}
		get := func(path string) *httptest.ResponseRecorder {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
			return rec
		}
		rec := get("/favicon.ico")
		if ct := rec.Header().Get("Content-Type"); rec.Code != http.StatusOK || !strings.HasPrefix(ct, "image/") || rec.Body.String() != string(icon) {
			t.Errorf("base %q: /favicon.ico = %d %q, %d bytes", base, rec.Code, ct, rec.Body.Len())
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-cache" {
			t.Errorf("base %q: Cache-Control = %q", base, got)
		}
		if rec := get("/gone.ico"); rec.Code != http.StatusNotFound {
			t.Errorf("base %q: a missing icon = %d, want 404", base, rec.Code)
		}
	}
}

// Off, /status must not differ from a path that nobody has heard of.
func TestHandlerStatusPage(t *testing.T) {
	var enabled, searchable bool
	h, err := Handler(fstest.MapFS{"index.html": {Data: []byte("<html>app</html>")}}, "", func() (bool, bool) { return enabled, searchable })
	if err != nil {
		t.Fatal(err)
	}
	get := func(method, path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
		return rec
	}
	for _, method := range []string{"GET", "HEAD", "POST"} {
		page, unknown := get(method, "/status"), get(method, "/nobody-knows")
		if page.Code != unknown.Code || page.Body.String() != unknown.Body.String() || !reflect.DeepEqual(page.Header(), unknown.Header()) {
			t.Errorf("%s /status while off = %d %v, an unknown path = %d %v", method, page.Code, page.Header(), unknown.Code, unknown.Header())
		}
	}

	enabled = true
	page := get("GET", "/status")
	if page.Code != 200 || page.Body.String() != string(web.StatusPage) || strings.Contains(page.Body.String(), "/_app/") {
		t.Errorf("the page is not the public one: %d %.200s", page.Code, page.Body)
	}
	for name, want := range map[string]string{"X-Robots-Tag": "noindex", "X-Content-Type-Options": "nosniff", "X-Frame-Options": "DENY", "Referrer-Policy": "same-origin", "Set-Cookie": ""} {
		if got := page.Header().Get(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if strings.Contains(get("GET", "/monitors").Header().Get("X-Robots-Tag"), "noindex") {
		t.Error("another page got the header of the status page")
	}
	searchable = true
	if got := get("GET", "/status").Header().Get("X-Robots-Tag"); got != "" {
		t.Errorf("X-Robots-Tag = %q on a page that may be listed", got)
	}
}
