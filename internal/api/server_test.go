package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/auth"
	"github.com/FlukeJirayu/NOCT/internal/check"
	"github.com/FlukeJirayu/NOCT/internal/docker"
	"github.com/FlukeJirayu/NOCT/internal/memory"
	"github.com/FlukeJirayu/NOCT/internal/notify"
	"github.com/FlukeJirayu/NOCT/internal/realtime"
	"github.com/FlukeJirayu/NOCT/internal/runner"
	"github.com/FlukeJirayu/NOCT/internal/stats"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

// newTestServer starts the API on a fresh database. tls picks an HTTPS listener.
func newTestServer(t *testing.T, publicURL string, tls bool) *httptest.Server {
	t.Helper()
	return newTestServerDocker(t, publicURL, tls, nil)
}

// inParallel holds the tests that are parallel already, or must not be: a test may start
// several servers.
var inParallel sync.Map

// alone keeps t out of the parallel tests. It goes before the first server of t.
func alone(t *testing.T) { inParallel.Store(t, true) }

// newTestServerDocker is newTestServer with Docker monitors and container routes on dc. From
// here on t runs beside the other tests, each with its own database, unless alone(t) came first.
func newTestServerDocker(t *testing.T, publicURL string, tls bool, dc *docker.Client) *httptest.Server {
	t.Helper()
	if _, again := inParallel.LoadOrStore(t, true); !again {
		t.Parallel()
	}
	t.Cleanup(func() { inParallel.Delete(t) })
	path := filepath.Join(t.TempDir(), "test.db")
	seedDB(t, path)
	st, err := store.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	cfg, err := auth.ParseConfig(publicURL, "")
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx, cancel := context.WithCancel(context.Background())
	s := &Server{
		Version:    "test",
		Store:      st,
		Sessions:   &auth.Sessions{Store: st, Config: cfg},
		Limiter:    &auth.Limiter{},
		SetupToken: testSetupToken,
		Hub:        realtime.NewHub(),
		Notifier:   notify.New(st, &http.Client{Transport: discordOf(t)}, log),
		Docker:     dc,
		Memory:     memory.NewCollector(st, dc, log),
		Log:        log,
	}
	go s.Notifier.Run(ctx)
	w := stats.NewWriter(st, log, func(b []stats.Beat) { s.PublishBeats(b); s.Notifier.Wake() })
	go w.Run()
	s.Writer = w
	checker := check.NewChecker(dc, s.Memory.Latest)
	s.Runner = runner.New(ctx, st, w, checker.Probe, log)
	if dc != nil {
		s.Runner.Docker = checker.Docker
	}
	s.Runner.OnMaintenance = s.PublishMonitors
	if err := s.Runner.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); s.Hub.Close(); s.Runner.Wait(); w.Close() }) // runs before st.Close
	apiHandler, err := NewHandler(s)
	if err != nil {
		t.Fatal(err)
	}
	h := http.NewServeMux() // as cmd/noct mounts them
	h.Handle("/api/v1/", apiHandler)
	h.Handle("/metrics", s.Metrics())
	var srv *httptest.Server
	if tls {
		srv = httptest.NewTLSServer(h)
	} else {
		srv = httptest.NewServer(h)
	}
	t.Cleanup(srv.Close)
	testStores.Store(srv.URL, st)
	testServers.Store(srv.URL, s)
	return srv
}

// testStores lets a test seed the database behind a test server, keyed by its URL.
var testStores sync.Map

// testServers holds the *Server behind each test server, for tests that call it directly.
var testServers sync.Map

func (c *client) store() *store.Store {
	st, _ := testStores.Load(c.srv.URL)
	return st.(*store.Store)
}

type client struct {
	t   *testing.T
	srv *httptest.Server
	c   *http.Client
}

func newClient(t *testing.T, srv *httptest.Server) *client {
	jar, _ := cookiejar.New(nil)
	c := *srv.Client() // copy: srv.Client() returns one shared client
	c.Jar = jar
	return &client{t, srv, &c}
}

// do sends body as JSON with the CSRF header and decodes the response into out (if non-nil).
func (c *client) do(method, path string, body any, out any) *http.Response {
	c.t.Helper()
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, c.srv.URL+"/api/v1"+path, r)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("X-Requested-With", "fetch")
	res, err := c.c.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	if out != nil {
		if err := json.NewDecoder(res.Body).Decode(out); err != nil {
			c.t.Fatalf("%s %s: decode: %v", method, path, err)
		}
	}
	return res
}

// admin is the setup body. Login takes it too and ignores the token.
var admin = map[string]string{"username": "admin", "password": "correct horse", "setupToken": testSetupToken}

const testSetupToken = "test-setup-token"

func TestSetupLoginLogout(t *testing.T) {
	c := newClient(t, newTestServer(t, "", false))

	var health GetHealth200JSONResponse
	if res := c.do("GET", "/healthz", nil, &health); res.StatusCode != 200 || !health.SetupRequired || len(res.Header.Get("X-Request-Id")) != 16 {
		t.Fatalf("healthz before setup: %d %+v", res.StatusCode, health)
	}
	if res := c.do("GET", "/auth/me", nil, nil); res.StatusCode != 401 {
		t.Fatalf("me before setup = %d, want 401", res.StatusCode)
	}

	var u User
	res := c.do("POST", "/auth/setup", admin, &u)
	if res.StatusCode != 201 || u.Username != "admin" {
		t.Fatalf("setup = %d %+v", res.StatusCode, u)
	}
	ck := res.Cookies()
	if len(ck) != 1 || !ck[0].HttpOnly || ck[0].Secure || ck[0].SameSite != http.SameSiteLaxMode || ck[0].MaxAge <= 0 {
		t.Errorf("setup cookie = %+v", ck)
	}
	if res := c.do("POST", "/auth/setup", admin, nil); res.StatusCode != 409 {
		t.Errorf("second setup = %d, want 409", res.StatusCode)
	}
	if c.do("GET", "/healthz", nil, &health); health.SetupRequired {
		t.Error("setupRequired still true after setup")
	}
	if res := c.do("GET", "/auth/me", nil, &u); res.StatusCode != 200 || u.Username != "admin" {
		t.Errorf("me after setup = %d %+v", res.StatusCode, u)
	}

	if res := c.do("POST", "/auth/logout", nil, nil); res.StatusCode != 204 {
		t.Fatalf("logout = %d", res.StatusCode)
	}
	if res := c.do("GET", "/auth/me", nil, nil); res.StatusCode != 401 {
		t.Errorf("me after logout = %d, want 401", res.StatusCode)
	}

	if res := c.do("POST", "/auth/login", map[string]string{"username": "admin", "password": "wrong password"}, nil); res.StatusCode != 401 {
		t.Errorf("wrong password = %d, want 401", res.StatusCode)
	}
	if res := c.do("POST", "/auth/login", admin, &u); res.StatusCode != 200 || u.Username != "admin" {
		t.Errorf("login = %d %+v", res.StatusCode, u)
	}
	if res := c.do("GET", "/auth/me", nil, nil); res.StatusCode != 200 {
		t.Errorf("me after login = %d", res.StatusCode)
	}
}

// Login must work over plain HTTP on a LAN and over HTTPS behind PUBLIC_URL.
func TestSessionCookieSecureFlag(t *testing.T) {
	cases := []struct {
		name       string
		publicURL  string
		tls        bool
		wantSecure bool
	}{
		{"plain HTTP, no PUBLIC_URL", "", false, false},
		{"plain HTTP, http PUBLIC_URL", "http://192.168.1.10:8080", false, false},
		{"HTTPS with https PUBLIC_URL", "https://monitor.example.com", true, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newClient(t, newTestServer(t, tc.publicURL, tc.tls))
			res := c.do("POST", "/auth/setup", admin, nil)
			if res.StatusCode != 201 || len(res.Cookies()) != 1 {
				t.Fatalf("setup = %d cookies %v", res.StatusCode, res.Cookies())
			}
			if got := res.Cookies()[0].Secure; got != tc.wantSecure {
				t.Errorf("Secure = %v, want %v", got, tc.wantSecure)
			}
			if res := c.do("GET", "/auth/me", nil, nil); res.StatusCode != 200 {
				t.Errorf("me = %d, want 200", res.StatusCode)
			}
		})
	}
}

func TestLoginRateLimit(t *testing.T) {
	alone(t) // a slow run earns a sixth guess: one comes back every 12 s
	c := newClient(t, newTestServer(t, "", false))
	c.do("POST", "/auth/setup", admin, nil)
	wrong := map[string]string{"username": "admin", "password": "wrong password"}
	for i := range 5 {
		if res := c.do("POST", "/auth/login", wrong, nil); res.StatusCode != 401 {
			t.Fatalf("failure %d = %d, want 401", i+1, res.StatusCode)
		}
	}
	for _, body := range []map[string]string{wrong, admin} {
		res := c.do("POST", "/auth/login", body, nil)
		if res.StatusCode != 429 || res.Header.Get("Retry-After") == "" {
			t.Errorf("after 5 failures = %d Retry-After=%q, want 429", res.StatusCode, res.Header.Get("Retry-After"))
		}
	}
}

// Guesses sent together must not all pass the limit while the first ones are still hashing.
func TestParallelGuessesAreLimited(t *testing.T) {
	const wrong = "wrong password"
	for name, guess := range map[string]func(context.Context, *Server) (any, error){
		"login": func(ctx context.Context, s *Server) (any, error) {
			return s.Login(ctx, LoginRequestObject{Body: &LoginJSONRequestBody{Username: "admin", Password: wrong}})
		},
		"change password": func(ctx context.Context, s *Server) (any, error) {
			return s.ChangePassword(ctx, ChangePasswordRequestObject{Body: &ChangePasswordJSONRequestBody{CurrentPassword: wrong, NewPassword: "new password 1"}})
		},
	} {
		t.Run(name, func(t *testing.T) {
			alone(t) // the number of guesses let through depends on the time taken
			c := newClient(t, newTestServer(t, "", false))
			var u User
			c.do("POST", "/auth/setup", admin, &u)
			v, _ := testServers.Load(c.srv.URL)
			ctx := context.WithValue(context.Background(), keyUserID, u.Id)

			const n = 20
			var wg sync.WaitGroup
			var checked, limited atomic.Int32
			start, began := make(chan struct{}), time.Now()
			for range n {
				wg.Go(func() {
					<-start
					res, err := guess(ctx, v.(*Server))
					switch res.(type) {
					case Login401ApplicationProblemPlusJSONResponse, ChangePassword422ApplicationProblemPlusJSONResponse:
						checked.Add(1)
					case Login429ApplicationProblemPlusJSONResponse, ChangePassword429ApplicationProblemPlusJSONResponse:
						limited.Add(1)
					default:
						t.Errorf("guess = %T, %v", res, err)
					}
				})
			}
			close(start)
			wg.Wait()
			// 5 at once, plus one per 12s in case the machine is very slow.
			if limit := 5 + int32(time.Since(began)/(12*time.Second)); checked.Load() > limit || checked.Load()+limited.Load() != n {
				t.Errorf("%d guesses checked and %d refused of %d, want at most %d checked", checked.Load(), limited.Load(), n, limit)
			}
		})
	}
}

// bcrypt reads at most 72 bytes, which the 128 characters allowed by the spec can exceed.
func TestPasswordOver72Bytes(t *testing.T) {
	c := newClient(t, newTestServer(t, "", false))
	login := func(pw string) int {
		return c.do("POST", "/auth/login", map[string]string{"username": "admin", "password": pw}, nil).StatusCode
	}
	thai := strings.Repeat("ก", 25) // 75 bytes
	longest := strings.Repeat("a", 72)

	var p Problem
	res := c.do("POST", "/auth/setup", map[string]string{"username": "admin", "password": thai, "setupToken": testSetupToken}, &p)
	if res.StatusCode != 422 || p.Errors == nil || len(*p.Errors) != 1 || (*p.Errors)[0].Field != "password" {
		t.Errorf("setup = %d %+v, want 422 on password", res.StatusCode, p)
	}
	if res := c.do("POST", "/auth/setup", map[string]string{"username": "admin", "password": longest, "setupToken": testSetupToken}, nil); res.StatusCode != 201 {
		t.Fatalf("setup with 72 bytes = %d, want 201", res.StatusCode)
	}

	p = Problem{}
	res = c.do("PUT", "/auth/password", map[string]string{"currentPassword": longest, "newPassword": thai}, &p)
	if res.StatusCode != 422 || p.Errors == nil || len(*p.Errors) != 1 || (*p.Errors)[0].Field != "newPassword" {
		t.Errorf("change = %d %+v, want 422 on newPassword", res.StatusCode, p)
	}

	if got := login(longest + "b"); got != 401 {
		t.Errorf("login with the password plus one more byte = %d, want 401", got)
	}
	if got := login(thai); got != 401 {
		t.Errorf("login with an over-long password = %d, want 401", got)
	}
	if got := login(longest); got != 200 {
		t.Errorf("login with the 72-byte password = %d, want 200", got)
	}
}

func TestRequestGuards(t *testing.T) {
	srv := newTestServer(t, "", false)
	c := newClient(t, srv)

	post := func(path, contentType, body string, csrf bool) int {
		req, _ := http.NewRequest("POST", srv.URL+"/api/v1"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", contentType)
		if csrf {
			req.Header.Set("X-Requested-With", "fetch")
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		return res.StatusCode
	}
	if got := post("/auth/login", "text/plain", `{"username":"admin","password":"x"}`, true); got != 415 {
		t.Errorf("text/plain body = %d, want 415", got)
	}
	if got := post("/auth/login", "application/json", `{"username":"admin","password":"correct horse"}`, false); got != 403 {
		t.Errorf("missing CSRF header = %d, want 403", got)
	}
	if got := post("/auth/login", "application/json", `{"username":`, true); got != 400 {
		t.Errorf("broken JSON = %d, want 400", got)
	}

	var p Problem
	if res := c.do("POST", "/auth/setup", map[string]string{"username": "ab", "password": "short", "setupToken": testSetupToken}, &p); res.StatusCode != 422 {
		t.Fatalf("invalid setup = %d, want 422", res.StatusCode)
	}
	got := map[string]bool{}
	for _, e := range *p.Errors {
		got[e.Field] = true
	}
	if !got["username"] || !got["password"] {
		t.Errorf("422 fields = %+v, want username and password", *p.Errors)
	}

	c.do("POST", "/auth/setup", admin, nil)
	if res := c.do("GET", "/incidents?limit=1&limit=2", nil, nil); res.StatusCode != 422 {
		t.Errorf("repeated query param = %d, want 422", res.StatusCode)
	}
	if res := c.do("GET", "/monitors/abc", nil, nil); res.StatusCode != 400 {
		t.Errorf("bad path param = %d, want 400", res.StatusCode)
	}
	if res := c.do("GET", "/nope", nil, nil); res.StatusCode != 404 {
		t.Errorf("unknown path = %d, want 404", res.StatusCode)
	}
}

func TestRecovererAnswersProblem(t *testing.T) {
	h := recoverer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("boom") }), slog.New(slog.NewTextHandler(io.Discard, nil)))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/x", nil))
	if rec.Code != 500 || rec.Header().Get("Content-Type") != "application/problem+json" {
		t.Errorf("panic = %d %q, want 500 problem+json", rec.Code, rec.Header().Get("Content-Type"))
	}
}
