package api

import (
	"net/http"
	"regexp"
	"testing"
	"time"
)

var pathParam = regexp.MustCompile(`\{[^}]+\}`)

// A method the spec does not define for a path must be refused before any handler runs.
// Go's "GET /x" mux patterns also match HEAD, so forwarding such requests skipped
// authentication.
func TestUndefinedMethodsAreRefused(t *testing.T) {
	c := newClient(t, newTestServer(t, "", false))
	c.do("POST", "/auth/setup", admin, nil)
	anon := newClient(t, c.srv)      // no session
	anon.c.Timeout = 5 * time.Second // a request that reaches a streaming handler would hang

	spec, err := GetSwagger()
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for path, item := range spec.Paths.Map() {
		url := pathParam.ReplaceAllString(path, "1")
		defined := item.Operations()
		for _, method := range []string{http.MethodHead, http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
			if defined[method] != nil {
				continue
			}
			checked++
			// 401 is fine too: the router matches "/monitors" to "/monitors/{id}" with an
			// empty id, and authentication runs before validation rejects it.
			switch res := anon.do(method, url, nil, nil); res.StatusCode {
			case 401, 404, 405:
			default:
				t.Errorf("%s %s without login = %d, want 401, 404 or 405", method, path, res.StatusCode)
			}
		}
	}
	if checked == 0 {
		t.Fatal("no undefined methods checked")
	}
	if res := anon.do("HEAD", "/monitors", nil, nil); res.StatusCode != 405 {
		t.Errorf("HEAD on a GET path = %d, want 405", res.StatusCode)
	}
	if res := anon.do("GET", "/nope", nil, nil); res.StatusCode != 404 {
		t.Errorf("unknown path = %d, want 404", res.StatusCode)
	}
}
