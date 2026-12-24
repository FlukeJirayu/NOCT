package check

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

func ptr[T any](v T) *T { return &v }

func TestHTTP(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/ok", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") != userAgent || r.Header.Get("X-Token") != "abc" {
			w.WriteHeader(http.StatusBadRequest)
		}
		_, _ = w.Write([]byte("status: healthy"))
	})
	mux.HandleFunc("/post", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if r.Method != http.MethodPost || string(b) != "ping" {
			w.WriteHeader(http.StatusBadRequest)
		}
	})
	mux.HandleFunc("/503", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) })
	mux.HandleFunc("/401", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(401) })
	mux.HandleFunc("/hop", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/ok-plain", http.StatusFound) })
	mux.HandleFunc("/ok-plain", func(http.ResponseWriter, *http.Request) {})
	mux.HandleFunc("/vhost", func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "status.example.com" {
			w.WriteHeader(http.StatusMisdirectedRequest)
		}
	})
	mux.HandleFunc("/slow", func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	h := NewHTTP()
	cases := []struct {
		name    string
		cfg     HTTPConfig
		wantOK  bool
		wantMsg string
	}{
		{"2xx with headers", HTTPConfig{URL: "/ok", Headers: map[string]string{"X-Token": "abc"}}, true, ""},
		{"POST body", HTTPConfig{URL: "/post", Method: "POST", Body: ptr("ping")}, true, ""},
		{"5xx", HTTPConfig{URL: "/503"}, false, "HTTP 503 - Service Unavailable"},
		{"accepted single code", HTTPConfig{URL: "/401", AcceptedStatusCodes: []string{"200-299", "401"}}, true, ""},
		{"accepted range miss", HTTPConfig{URL: "/401", AcceptedStatusCodes: []string{"200-399"}}, false, "HTTP 401 - Unauthorized"},
		{"keyword found", HTTPConfig{URL: "/ok", Headers: map[string]string{"X-Token": "abc"}, Keyword: ptr("healthy")}, true, ""},
		{"keyword is case-sensitive", HTTPConfig{URL: "/ok", Headers: map[string]string{"X-Token": "abc"}, Keyword: ptr("Healthy")}, false, `keyword "Healthy" not found`},
		{"inverted keyword present", HTTPConfig{URL: "/ok", Headers: map[string]string{"X-Token": "abc"}, Keyword: ptr("healthy"), InvertKeyword: true}, false, `keyword "healthy" found`},
		{"redirect followed", HTTPConfig{URL: "/hop"}, true, ""},
		{"maxRedirects 0 judges the 3xx", HTTPConfig{URL: "/hop", MaxRedirects: ptr(0)}, false, "HTTP 302 - Found"},
		{"maxRedirects 0 with 3xx accepted", HTTPConfig{URL: "/hop", MaxRedirects: ptr(0), AcceptedStatusCodes: []string{"300-399"}}, true, ""},
		{"Host header", HTTPConfig{URL: "/vhost", Headers: map[string]string{"host": "status.example.com"}}, true, ""},
		{"timeout", HTTPConfig{URL: "/slow"}, false, "timeout after 300ms"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.cfg.URL = srv.URL + tc.cfg.URL
			timeout := 5 * time.Second
			if tc.name == "timeout" {
				timeout = 300 * time.Millisecond
			}
			r := h.Check(context.Background(), tc.cfg, timeout)
			if r.OK != tc.wantOK || r.Message != tc.wantMsg {
				t.Errorf("got ok=%v %q, want ok=%v %q", r.OK, r.Message, tc.wantOK, tc.wantMsg)
			}
			if (r.ResponseMs == nil) != (tc.name == "timeout") {
				t.Errorf("ResponseMs = %v", r.ResponseMs)
			}
			if r.Cert != nil {
				t.Errorf("plain HTTP reported a cert")
			}
		})
	}

	r := h.Check(context.Background(), HTTPConfig{URL: "http://127.0.0.1:1/?token=secret"}, time.Second)
	if r.OK || r.ResponseMs != nil || !strings.Contains(r.Message, "refused") || strings.Contains(r.Message, "secret") {
		t.Errorf("closed port = %+v", r)
	}
}

// What a hostile or broken server sends must not reach the message.
func TestResponseErrorMessages(t *testing.T) {
	const broken = "net/http: HTTP/1.x transport connection broken: "
	h := NewHTTP()
	for _, tc := range []struct {
		name, response, want string // a want ending in … is only the start
	}{
		{"huge Location", "HTTP/1.1 302 Found\r\nLocation: http://[bad" + strings.Repeat("A", 500_000) + "\r\n\r\n", "invalid redirect"},
		{"credentials in Location", "HTTP/1.1 302 Found\r\nLocation: http://u:sekret@x:zz/<script>\r\n\r\n", "invalid redirect"},
		{"redirect to another scheme", "HTTP/1.1 302 Found\r\nLocation: " + strings.Repeat("a", 300_000) + "://x\r\n\r\n", "invalid redirect"},
		{"redirect to a huge host", "HTTP/1.1 302 Found\r\nLocation: http://u:sekret@" + strings.Repeat("a", 300_000) + "/\r\n\r\n", "dial tcp: lookup aaa…"},
		{"huge status line", strings.Repeat("Z", 300_000) + "\r\n\r\n", broken + "malformed HTTP response"},
		{"huge Content-Length", "HTTP/1.1 200 OK\r\nContent-Length: " + strings.Repeat("Z", 180_000) + "\r\n\r\n", broken + "bad Content-Length"},
		{"bad header", "HTTP/1.1 200 OK\r\nsekret\"<script>\r\n\r\n", broken + "malformed MIME header: missing colon"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			url := rawServer(t, tc.response)
			for kind, got := range map[string]Result{
				"http":   h.Check(context.Background(), HTTPConfig{URL: url}, 5*time.Second),
				"metric": h.Metric(context.Background(), MetricConfig{URL: url, Metric: "m", Aggregate: Max, Op: GT}, 5*time.Second),
			} {
				msg := got.Message
				start, cut := strings.CutSuffix(tc.want, "…")
				if cut && (!strings.HasPrefix(msg, start) || !strings.HasSuffix(msg, "…") || utf8.RuneCountInString(msg) != maxMessage+1) || !cut && msg != tc.want || got.OK {
					t.Errorf("%s = %v, %d bytes, %.300q, want %q", kind, got.OK, len(msg), msg, tc.want)
				}
			}
		})
	}
}

// rawServer answers every connection with response, which need not be valid HTTP.
func rawServer(t *testing.T, response string) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = conn.Close() }()
				if _, err := http.ReadRequest(bufio.NewReader(conn)); err == nil {
					_, _ = io.WriteString(conn, response)
				}
			}()
		}
	}()
	return "http://" + l.Addr().String()
}

func TestClip(t *testing.T) {
	fits := strings.Repeat("é", maxMessage)
	for in, want := range map[string]string{"": "", fits: fits, fits + "x": fits + "…"} {
		if got := clip(in); got != want {
			t.Errorf("clip(%d bytes) = %q", len(in), got)
		}
	}
}

func TestHTTPS(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	h := NewHTTP()

	// httptest's cert is self-signed, so verification fails unless ignoreTls is set.
	if r := h.Check(context.Background(), HTTPConfig{URL: srv.URL}, time.Second); r.OK || !strings.Contains(r.Message, "certificate") {
		t.Errorf("self-signed without ignoreTls = %+v", r)
	}
	r := h.Check(context.Background(), HTTPConfig{URL: srv.URL, IgnoreTLS: true}, time.Second)
	want := srv.Certificate()
	if !r.OK || r.Cert == nil || !r.Cert.ExpiresAt.Equal(want.NotAfter) || len(r.Cert.Fingerprint) != 64 {
		t.Fatalf("ignoreTls = %+v cert %+v", r, r.Cert)
	}

	// Keep-alive is off: every check opens a new connection, so a renewed cert is seen at once.
	var conns atomic.Int32
	srv2 := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	srv2.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			conns.Add(1)
		}
	}
	srv2.Start()
	defer srv2.Close()
	for range 3 {
		h.Check(context.Background(), HTTPConfig{URL: srv2.URL}, time.Second)
	}
	if conns.Load() != 3 {
		t.Errorf("3 checks used %d connections, want 3", conns.Load())
	}
}

func TestStatusAccepted(t *testing.T) {
	for _, c := range []struct {
		code int
		list []string
		want bool
	}{
		{200, []string{"200-299"}, true},
		{299, []string{"200-299"}, true},
		{300, []string{"200-299"}, false},
		{401, []string{"200-299", "401"}, true},
		{404, []string{"bogus"}, false},
	} {
		if got := statusAccepted(c.code, c.list); got != c.want {
			t.Errorf("statusAccepted(%d, %v) = %v", c.code, c.list, got)
		}
	}
}
