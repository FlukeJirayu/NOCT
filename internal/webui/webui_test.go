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
	h := Handler(fsys)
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
