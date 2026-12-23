package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"testing/iotest"
)

func TestBodyTooLarge(t *testing.T) {
	c := newClient(t, newTestServer(t, "", false))
	huge := strings.Repeat("a", maxBodyBytes)
	check := func(method, path string, body any) {
		t.Helper()
		var p Problem
		res := c.do(method, path, body, &p)
		if res.StatusCode != 413 || p.Status != 413 || res.Header.Get("Content-Type") != "application/problem+json" {
			t.Errorf("%s %s = %d %+v, want a 413 problem", method, path, res.StatusCode, p)
		}
	}

	check("POST", "/auth/login", map[string]string{"username": "admin", "password": huge})
	check("POST", "/auth/setup", map[string]string{"username": "admin", "password": huge})
	if res := c.do("POST", "/auth/setup", admin, nil); res.StatusCode != 201 {
		t.Fatalf("setup = %d", res.StatusCode)
	}
	monitor := func(body string) map[string]any {
		return map[string]any{"name": "big", "type": "http", "http": map[string]any{"url": "http://127.0.0.1:1", "method": "POST", "body": body}}
	}
	check("POST", "/monitors", monitor(huge))
	if res := c.do("POST", "/monitors", monitor(huge[:maxBodyBytes-1024]), nil); res.StatusCode != 201 {
		t.Errorf("monitor just under the limit = %d, want 201", res.StatusCode)
	}
}

// A body cut off by the server's ReadTimeout is a 408, without the raw network error.
func TestBodyReadTimeout(t *testing.T) {
	v, _ := testServers.Load(newTestServer(t, "", false).URL)
	h, err := NewHandler(v.(*Server))
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/api/v1/auth/login", io.MultiReader(strings.NewReader("{"), iotest.ErrReader(os.ErrDeadlineExceeded)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Requested-With", "fetch")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestTimeout || strings.Contains(rec.Body.String(), "i/o") {
		t.Errorf("stalled body = %d %s, want a 408 problem", rec.Code, rec.Body)
	}
}

// bcrypt refuses passwords over 72 bytes, so a long one answers 500 if setup hashes it
// and 409 only if setup refuses first.
func TestSetupDoneSkipsHash(t *testing.T) {
	c := newClient(t, newTestServer(t, "", false))
	if res := c.do("POST", "/auth/setup", admin, nil); res.StatusCode != 201 {
		t.Fatalf("setup = %d", res.StatusCode)
	}
	long := map[string]string{"username": "other", "password": strings.Repeat("a", 100)}
	if res := c.do("POST", "/auth/setup", long, nil); res.StatusCode != 409 {
		t.Errorf("second setup = %d, want 409", res.StatusCode)
	}
}
