package api

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/FlukeJirayu/NOCT/internal/auth"
	"github.com/FlukeJirayu/NOCT/internal/store"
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
	long := map[string]string{"username": "other", "password": strings.Repeat("a", 100), "setupToken": testSetupToken}
	if res := c.do("POST", "/auth/setup", long, nil); res.StatusCode != 409 {
		t.Errorf("second setup = %d, want 409", res.StatusCode)
	}
}

// Until setup is done, anyone who can reach the server could become its admin. Setup
// therefore needs the token from the server log, and guesses are rate limited.
func TestSetupNeedsToken(t *testing.T) {
	c := newClient(t, newTestServer(t, "", false))
	body := func(token string) map[string]string {
		return map[string]string{"username": "admin", "password": "correct horse", "setupToken": token}
	}
	if res := c.do("POST", "/auth/setup", map[string]string{"username": "admin", "password": "correct horse"}, nil); res.StatusCode != 422 {
		t.Errorf("setup without a token = %d, want 422", res.StatusCode)
	}
	if res := c.do("POST", "/auth/setup", body("wrong"), nil); res.StatusCode != 403 {
		t.Errorf("setup with a wrong token = %d, want 403", res.StatusCode)
	}
	var st struct{ SetupRequired bool }
	if c.do("GET", "/healthz", nil, &st); !st.SetupRequired {
		t.Error("a wrong token created a user")
	}
	// Four more wrong guesses use up the burst of five; then even the right token waits.
	for range 4 {
		c.do("POST", "/auth/setup", body("wrong"), nil)
	}
	res := c.do("POST", "/auth/setup", body(testSetupToken), nil)
	if res.StatusCode != 429 || res.Header.Get("Retry-After") == "" {
		t.Errorf("setup after five wrong tokens = %d (Retry-After %q), want 429", res.StatusCode, res.Header.Get("Retry-After"))
	}
}

// A server that has no token (it had a user at startup) refuses setup even when the
// request sends an empty token too.
func TestSetupWithoutServerTokenIsRefused(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	s := &Server{Store: st, Limiter: &auth.Limiter{}}
	res, err := s.Setup(ctx, SetupRequestObject{Body: &SetupJSONRequestBody{Username: "admin", Password: "correct horse"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := res.(Setup403ApplicationProblemPlusJSONResponse); !ok {
		t.Errorf("setup = %T, want 403", res)
	}
}
