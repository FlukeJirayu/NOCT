package notify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

type ntfyRequest struct {
	uri    string
	header http.Header
	body   []byte
}

// fakeNtfy accepts everything and keeps the last request.
func fakeNtfy(t *testing.T) (*httptest.Server, *ntfyRequest) {
	got := &ntfyRequest{}
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		*got = ntfyRequest{r.Method + " " + r.RequestURI, r.Header, b}
	}))
	t.Cleanup(srv.Close)
	return srv, got
}

func TestNtfyPayload(t *testing.T) {
	srv, got := fakeNtfy(t)
	w := New(nil, srv.Client(), quiet)
	w.BaseURL = "https://noct.example.com"
	config, _ := json.Marshal(NtfyConfig{ServerURL: srv.URL, Topic: "alerts", Auth: "none", Priority: 5})
	for _, tc := range []struct {
		event    string
		priority float64
		tag      string
		click    string
	}{
		{"monitor.down", 5, "rotating_light", "/monitors/1"},
		{"monitor.still_down", 5, "rotating_light", "/monitors/1"},
		{"monitor.up", 3, "white_check_mark", "/monitors/1"},
		{"cert.expiring", 3, "warning", "/monitors/1"},
		{"domain.expiring", 3, "warning", "/monitors/1"},
		{"docker.unreachable", 5, "rotating_light", "/containers"},
		{"docker.reachable", 3, "white_check_mark", "/containers"},
		{"test", 3, "bell", "/notifications"},
		{"some.new_event", 3, "bell", "/monitors/1"},
	} {
		e := testEvent
		e.Event = tc.event
		title := e.Monitor.Name
		if tc.event == "domain.expiring" { // about the domain, which can have several monitors
			e.Domain, title = "example.com", "example.com"
		}
		if err := w.Send(context.Background(), "ntfy", string(config), e); err != nil {
			t.Fatal(err)
		}
		var body map[string]any
		if err := json.Unmarshal(got.body, &body); err != nil {
			t.Fatal(err)
		}
		want := map[string]any{"topic": "alerts", "title": title, "message": Text(e), "priority": tc.priority, "tags": []any{tc.tag}, "click": w.BaseURL + tc.click}
		if got.uri != "POST /" || !reflect.DeepEqual(body, want) {
			t.Errorf("%s: %s %v\nwant POST / %v", tc.event, got.uri, body, want)
		}
	}

	w.BaseURL = ""
	if err := w.Send(context.Background(), "ntfy", string(config), testEvent); err != nil || strings.Contains(string(got.body), "click") {
		t.Errorf("without PUBLIC_URL: %s %v, want no click", got.body, err)
	}
}

func TestNtfyAuth(t *testing.T) {
	srv, got := fakeNtfy(t)
	for _, tc := range []struct {
		cfg  NtfyConfig
		want string
	}{
		{NtfyConfig{Auth: "none"}, ""},
		{NtfyConfig{Auth: "token", Token: "tk_test"}, "Bearer tk_test"},
		{NtfyConfig{Auth: "basic", Username: "u", Password: "รหัส\r\nX: y"}, "Basic dTrguKPguKvguLHguKoNClg6IHk="},
	} {
		tc.cfg.ServerURL, tc.cfg.Topic = srv.URL, "t"
		if err := sendNtfy(context.Background(), srv.Client(), tc.cfg, testEvent); err != nil || got.header.Get("Authorization") != tc.want {
			t.Errorf("%s: Authorization %q (%v), want %q", tc.cfg.Auth, got.header.Get("Authorization"), err, tc.want)
		}
	}
}

// Whatever a monitor is called, the request has the same headers and the name arrives intact.
func TestNtfyInjection(t *testing.T) {
	srv, got := fakeNtfy(t)
	cfg := NtfyConfig{ServerURL: srv.URL, Topic: "alerts", Auth: "none", Priority: 4}
	send := func(name string) (http.Header, map[string]any) {
		t.Helper()
		e := testEvent
		e.Monitor.Name = name
		if err := sendNtfy(context.Background(), srv.Client(), cfg, e); err != nil {
			t.Fatal(err)
		}
		var body map[string]any
		if err := json.Unmarshal(got.body, &body); err != nil {
			t.Fatalf("%q breaks the body: %v", name, err)
		}
		got.header.Del("Content-Length")
		return got.header, body
	}
	plain, _ := send("web")
	for _, name := range []string{
		"web\r\nX-Injected: 1\r\n\r\nPOST /other HTTP/1.1",
		`web","topic":"other","priority":1,"x":"\`,
		"เว็บ \"หลัก\" 🔥",
	} {
		h, body := send(name)
		if !reflect.DeepEqual(h, plain) {
			t.Errorf("%q changes the headers: %v", name, h)
		}
		if body["title"] != name || body["topic"] != "alerts" || body["priority"] != 4.0 || len(body) != 5 {
			t.Errorf("%q: body %v", name, body)
		}
	}
}

func TestNtfyLongMessage(t *testing.T) {
	srv, got := fakeNtfy(t)
	for pad := range 3 { // the cut falls on every byte of a Thai character
		e := testEvent
		e.Message = strings.Repeat("x", pad) + strings.Repeat("ก", 3000)
		if err := sendNtfy(context.Background(), srv.Client(), NtfyConfig{ServerURL: srv.URL, Topic: "t", Priority: 4}, e); err != nil {
			t.Fatal(err)
		}
		var body struct{ Message string }
		_ = json.Unmarshal(got.body, &body)
		if n := len(body.Message); n > 4096 || n < 4090 || !strings.HasSuffix(body.Message, "ก…") || strings.ContainsRune(body.Message, utf8.RuneError) {
			t.Errorf("pad %d: %d bytes, ends %q", pad, n, body.Message[n-9:])
		}
	}
}

// The default server refuses JSON over 8192 bytes, so a long URL must not grow when encoded.
func TestNtfyBodySize(t *testing.T) {
	srv, got := fakeNtfy(t)
	e := testEvent
	e.Monitor.Name = strings.Repeat("ก", 100)
	e.Monitor.Target = "https://example.com/?" + strings.Repeat("&a=<b>", 600)
	if err := sendNtfy(context.Background(), srv.Client(), NtfyConfig{ServerURL: srv.URL, Topic: "t", Priority: 4}, e); err != nil {
		t.Fatal(err)
	}
	var body struct{ Message string }
	if err := json.Unmarshal(got.body, &body); err != nil || body.Message != Text(e) || len(got.body) > 4800 {
		t.Errorf("%d bytes (%v), message %d bytes of %d", len(got.body), err, len(body.Message), len(Text(e)))
	}
}

// Every failure is one short line that has neither the server's reply nor a secret.
func TestNtfyErrors(t *testing.T) {
	const secret = "canary"
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		reply := string(b) + r.Header.Get("Authorization")
		switch name := r.Header.Get("X-Case"); name {
		case "302":
			http.Redirect(w, r, "/"+secret, http.StatusFound)
		case "hang":
			<-release
		case "huge":
			w.WriteHeader(500)
			for range 1 << 10 { // 64 MiB unless the client hangs up
				if _, err := io.WriteString(w, strings.Repeat(secret, 1<<16/len(secret))); err != nil {
					return
				}
			}
		default:
			var code int
			_ = json.Unmarshal([]byte(name), &code)
			w.WriteHeader(code)
			_, _ = io.WriteString(w, `{"code":1,"error":"internal page `+reply+`"}`)
		}
	}))
	defer srv.Close()
	defer close(release)

	for name, want := range map[string]string{
		"302":  "302 Found",
		"400":  "400 Bad Request",
		"401":  "authentication failed (401 Unauthorized)",
		"403":  "authentication failed (403 Forbidden)",
		"404":  "404 Not Found",
		"429":  "429 Too Many Requests",
		"500":  "500 Internal Server Error",
		"599":  "599",
		"huge": "500 Internal Server Error",
		"hang": "timeout",
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if name == "hang" {
			ctx, cancel = context.WithTimeout(context.Background(), 50*time.Millisecond)
		}
		client := &http.Client{Transport: caseHeader(name)}
		for _, cfg := range []NtfyConfig{{Auth: "token", Token: secret}, {Auth: "basic", Username: "u", Password: secret}} {
			cfg.ServerURL, cfg.Topic = srv.URL, secret
			if err := sendNtfy(ctx, client, cfg, testEvent); err == nil || err.Error() != want {
				t.Errorf("%s, auth %s: %v, want %s", name, cfg.Auth, err, want)
			}
		}
		cancel()
	}

	bad := NtfyConfig{ServerURL: "http://127.0.0.1:1", Topic: secret, Auth: "token", Token: secret + "\r\nX: y"}
	if err := sendNtfy(context.Background(), srv.Client(), bad, testEvent); err == nil || strings.Contains(err.Error(), secret) {
		t.Errorf("token that is no header value: %v", err)
	}
	bad.Token = secret
	if err := sendNtfy(context.Background(), srv.Client(), bad, testEvent); err == nil || strings.Contains(err.Error(), secret) {
		t.Errorf("no server: %v", err)
	}
}

// caseHeader tells the fake server which failure to play.
type caseHeader string

func (c caseHeader) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("X-Case", string(c))
	return http.DefaultTransport.RoundTrip(r)
}
