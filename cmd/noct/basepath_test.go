package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// A proxy may strip the sub-path or pass it through; both must reach the same handler path.
func TestUnderBasePath(t *testing.T) {
	seen := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(r.URL.Path)) })
	h := underBasePath("/noct", seen)
	for in, want := range map[string]string{
		"/noct/api/v1/healthz": "/api/v1/healthz",
		"/api/v1/healthz":      "/api/v1/healthz",
		"/noct/":               "/",
		"/noctx/a":             "/noctx/a", // only a whole segment is the prefix
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", in, nil))
		if rec.Body.String() != want {
			t.Errorf("%s reached the handler as %q, want %q", in, rec.Body.String(), want)
		}
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/noct", nil))
	if rec.Code != http.StatusPermanentRedirect || rec.Header().Get("Location") != "/noct/" {
		t.Errorf("/noct = %d to %q, want a redirect to /noct/", rec.Code, rec.Header().Get("Location"))
	}
	if underBasePath("", seen) == nil {
		t.Error("no handler without a base path")
	}
}
