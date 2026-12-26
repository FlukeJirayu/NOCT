package notify

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

var testEvent = Event{Event: "monitor.down", Monitor: Monitor{ID: 1, Name: "เว็บหลัก", Type: "http", Target: "https://example.com"}, Status: "down", Message: "HTTP 503", Time: time.Unix(0, 0).UTC()}

func TestTelegram(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/bot123:abc/sendMessage" {
			w.WriteHeader(404)
			_, _ = io.WriteString(w, `{"ok":false,"description":"Not Found"}`)
			return
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer srv.Close()
	old := TelegramAPI
	TelegramAPI = srv.URL
	defer func() { TelegramAPI = old }()

	if err := sendTelegram(context.Background(), srv.Client(), TelegramConfig{BotToken: "123:abc", ChatID: "-100"}, Text(testEvent), ""); err != nil {
		t.Fatal(err)
	}
	if got["chat_id"] != "-100" || !strings.HasPrefix(got["text"].(string), "[🔴 Down] เว็บหลัก") {
		t.Errorf("sent %v", got)
	}
	err := sendTelegram(context.Background(), srv.Client(), TelegramConfig{BotToken: "999:zzz", ChatID: "1"}, "x", "")
	if err == nil || !strings.Contains(err.Error(), "Not Found") || strings.Contains(err.Error(), "999:zzz") {
		t.Errorf("bad token err = %v; want provider detail without the token", err)
	}
}

func TestWebhook(t *testing.T) {
	type req struct {
		sig  string
		body []byte
	}
	got := make(chan req, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			b, _ := io.ReadAll(r.Body)
			got <- req{r.Header.Get("X-Signature"), b}
		case "/redirect":
			http.Redirect(w, r, "/internal", http.StatusFound)
		default:
			w.WriteHeader(500)
			_, _ = io.WriteString(w, "internal secret page")
		}
	}))
	defer srv.Close()

	if err := sendWebhook(context.Background(), srv.Client(), WebhookConfig{URL: srv.URL + "/ok", Secret: "s3"}, testEvent); err != nil {
		t.Fatal(err)
	}
	r := <-got
	if r.sig != Sign("s3", r.body) {
		t.Errorf("signature %q does not match body", r.sig)
	}
	var e Event
	if err := json.Unmarshal(r.body, &e); err != nil || e.Event != "monitor.down" || e.Monitor.Target != "https://example.com" {
		t.Errorf("payload %s", r.body)
	}
	if err := sendWebhook(context.Background(), srv.Client(), WebhookConfig{URL: srv.URL + "/fail"}, testEvent); err == nil || strings.Contains(err.Error(), "secret page") {
		t.Errorf("error = %v; want status only, never the reply body", err)
	}
	if err := sendWebhook(context.Background(), srv.Client(), WebhookConfig{URL: srv.URL + "/redirect"}, testEvent); err == nil || !strings.Contains(err.Error(), "302") {
		t.Errorf("redirect = %v; want 302 failure, not followed", err)
	}
}

// fakeSMTP accepts one plain (no TLS, no auth) session and returns the DATA it received.
func fakeSMTP(t *testing.T) (port int, data chan string) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	data = make(chan string, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		rd := bufio.NewReader(conn)
		say := func(s string) { _, _ = io.WriteString(conn, s+"\r\n") }
		say("220 fake ESMTP")
		var body strings.Builder
		inData := false
		for {
			line, err := rd.ReadString('\n')
			if err != nil {
				return
			}
			if inData {
				if line == ".\r\n" {
					inData = false
					data <- body.String()
					say("250 queued")
					continue
				}
				body.WriteString(line)
				continue
			}
			switch cmd := strings.ToUpper(strings.TrimSpace(line)); {
			case strings.HasPrefix(cmd, "EHLO"), strings.HasPrefix(cmd, "HELO"):
				say("250 fake")
			case strings.HasPrefix(cmd, "DATA"):
				inData = true
				say("354 go")
			case strings.HasPrefix(cmd, "QUIT"):
				say("221 bye")
				return
			case strings.HasPrefix(cmd, "RCPT") && strings.Contains(cmd, "BAD@"):
				say("550 no such user")
			default:
				say("250 ok")
			}
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port, data
}

func TestEmail(t *testing.T) {
	port, data := fakeSMTP(t)
	cfg := EmailConfig{SMTPHost: "127.0.0.1", SMTPPort: port, Security: "none", From: "Monitor <mon@example.test>", To: []string{"ops@example.test"}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := sendEmail(ctx, cfg, Text(testEvent)); err != nil {
		t.Fatal(err)
	}
	msg := <-data
	for _, want := range []string{"From: \"Monitor\" <mon@example.test>", "To: <ops@example.test>", "Subject: =?utf-8?q?", "charset=utf-8"} {
		if !strings.Contains(msg, want) {
			t.Errorf("message lacks %q:\n%s", want, msg)
		}
	}

	port, _ = fakeSMTP(t)
	cfg.SMTPPort, cfg.To = port, []string{"bad@example.test"}
	if err := sendEmail(ctx, cfg, "x"); err == nil || !strings.Contains(err.Error(), "550") {
		t.Errorf("rejected rcpt = %v, want the 550", err)
	}

	// Without the password of its user it does not even connect.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	cfg.SMTPPort, cfg.Username = ln.Addr().(*net.TCPAddr).Port, "u"
	if err := sendEmail(ctx, cfg, "x"); !errors.Is(err, ErrSecretMissing) {
		t.Errorf("without a password = %v, want ErrSecretMissing", err)
	}
	_ = ln.(*net.TCPListener).SetDeadline(time.Now().Add(100 * time.Millisecond))
	if conn, err := ln.Accept(); err == nil {
		_ = conn.Close()
		t.Error("connected without a password")
	}
}

// roundTrip answers every request with 200 and keeps the last body.
type roundTrip struct{ body []byte }

func (rt *roundTrip) RoundTrip(r *http.Request) (*http.Response, error) {
	rt.body, _ = io.ReadAll(r.Body)
	return &http.Response{StatusCode: 200, Status: "200 OK", Body: http.NoBody, Request: r}, nil
}

// Every channel links to the monitor's page, or has no link when PUBLIC_URL is unset.
func TestSendLink(t *testing.T) {
	test := Event{Event: "test", Monitor: Monitor{Name: "channel"}}
	down := testEvent
	down.Monitor.ID = 42
	domain := Event{Event: "domain.expiring", Monitor: Monitor{ID: 42, Name: "site"}, Domain: "example.com", Message: "โดเมน example.com จะหมดอายุในอีก 14 วัน (2027-01-04)\nmonitor ที่ใช้: site"}
	for _, tc := range []struct {
		base string
		e    Event
		want string
	}{
		{"https://example.com", down, "https://example.com/monitors/42"},
		{"https://example.com/noct", down, "https://example.com/noct/monitors/42"},
		{"https://example.com/noct", domain, "https://example.com/noct/monitors/42"},
		{"https://example.com/noct", test, "https://example.com/noct/notifications"},
		{"https://example.com/noct", Event{Event: "docker.unreachable"}, "https://example.com/noct/containers"},
		{"https://example.com/noct", Event{Event: "docker.reachable"}, "https://example.com/noct/containers"},
		{"", down, ""},
		{"", test, ""},
	} {
		wantText := Text(tc.e)
		if tc.want != "" {
			wantText += "\n" + tc.want
		}
		rt := &roundTrip{}
		w := New(nil, &http.Client{Transport: rt}, quiet)
		w.BaseURL = tc.base
		send := func(typ, config string) {
			t.Helper()
			if err := w.Send(context.Background(), typ, config, tc.e); err != nil {
				t.Fatalf("%s: %v", typ, err)
			}
		}
		field := func(name string) any {
			t.Helper()
			var got map[string]any
			if err := json.Unmarshal(rt.body, &got); err != nil {
				t.Fatal(err)
			}
			return got[name]
		}

		send("discord", `{"webhookUrl":"https://discord.com/api/webhooks/1/tok"}`)
		if got := field("content"); got != wantText {
			t.Errorf("discord, base %q: %q, want %q", tc.base, got, wantText)
		}
		send("telegram", `{"botToken":"1:a","chatId":"1"}`)
		if got := field("text"); got != wantText {
			t.Errorf("telegram, base %q: %q, want %q", tc.base, got, wantText)
		}
		send("webhook", `{"url":"http://hook.test"}`)
		if got, _ := field("url").(string); got != tc.want || strings.Contains(string(rt.body), `"url"`) != (tc.want != "") {
			t.Errorf("webhook, base %q: %s, want url %q", tc.base, rt.body, tc.want)
		}
		if got, _ := field("domain").(string); got != tc.e.Domain || strings.Contains(string(rt.body), `"domain":`) != (tc.e.Domain != "") {
			t.Errorf("webhook: %s, want domain %q", rt.body, tc.e.Domain)
		}
		port, data := fakeSMTP(t)
		cfg, _ := json.Marshal(EmailConfig{SMTPHost: "127.0.0.1", SMTPPort: port, Security: "none", From: "mon@example.test", To: []string{"ops@example.test"}})
		send("email", string(cfg))
		_, body, _ := strings.Cut(<-data, "\r\n\r\n")
		got, err := base64.StdEncoding.DecodeString(body)
		if err != nil || strings.ReplaceAll(string(got), "\r\n", "\n") != wantText {
			t.Errorf("email, base %q: %q %v, want %q", tc.base, got, err, wantText)
		}
	}
}

// A long message is cut before the link, never through it.
func TestWithLinkLimit(t *testing.T) {
	got := withLink(strings.Repeat("ก", 50), "https://example.com/monitors/1", 40)
	if utf8.RuneCountInString(got) != 40 || !strings.HasSuffix(got, "ก…\nhttps://example.com/monitors/1") {
		t.Errorf("got %q", got)
	}
	// A link longer than the limit must not panic: the link still goes out whole.
	long := "https://example.com/" + strings.Repeat("a", 60)
	if got := withLink("down", long, 40); !strings.HasSuffix(got, "\n"+long) {
		t.Errorf("got %q", got)
	}
}
