package webui

import (
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestHandler(t *testing.T) {
	fsys := fstest.MapFS{
		"index.html":                 {Data: []byte("<html>app</html>")},
		"robots.txt":                 {Data: []byte("User-agent: *")},
		"_app/immutable/entry/a1.js": {Data: []byte("js")},
	}
	h, err := Handler(fsys, "")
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
	h, err := Handler(fsys, "/noct")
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
	if _, err := Handler(fstest.MapFS{"index.html": {Data: []byte("<html>app</html>")}}, "/noct"); err == nil {
		t.Error("no error for an index.html without base path markers")
	}
}
