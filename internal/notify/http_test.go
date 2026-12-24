package notify

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/store"
)

// rawServer answers every request with reply, in which ECHO becomes the request itself, as
// a server that wants the token to be shown would send it.
func rawServer(t *testing.T, reply string) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = conn.Close() }()
				req, err := http.ReadRequest(bufio.NewReader(conn))
				if err != nil {
					return
				}
				body, _ := io.ReadAll(req.Body)
				echo := req.URL.Path + " " + req.Header.Get("Authorization") + " " + string(body)
				_, _ = io.WriteString(conn, strings.ReplaceAll(reply, "ECHO", strings.ReplaceAll(echo, "\n", " ")))
			}()
		}
	}()
	return ln.Addr().String()
}

// toAddr sends every request to addr over plain HTTP, whatever its URL is.
type toAddr string

func (a toAddr) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.URL.Scheme, r.URL.Host = "http", string(a)
	r.Close = true // rawServer answers one request per connection
	return http.DefaultTransport.RoundTrip(r)
}

// Nothing that a server sends reaches the returned error, lastError or the log.
func TestReplyNotInErrors(t *testing.T) {
	const marker = "canary"
	old := Backoff
	Backoff = nil
	defer func() { Backoff = old }()
	e := testEvent
	e.Message = marker
	payload, _ := json.Marshal(e)
	for name, tc := range map[string]struct{ reply, want string }{
		"bad Location":     {"HTTP/1.1 302 Found\r\nLocation: http://h:bad/canary ECHO\r\nContent-Length: 0\r\n\r\n", "invalid reply from the server"},
		"malformed header": {"HTTP/1.1 200 OK\r\ncanary ECHO\r\n\r\n", "invalid reply from the server"},
		"not HTTP":         {"canary ECHO\r\n\r\n", "invalid reply from the server"},
		"reason phrase":    {"HTTP/1.1 500 canary ECHO\r\nContent-Length: 0\r\n\r\n", "500 Internal Server Error"},
	} {
		for typ, config := range map[string]string{
			"discord":  `{"webhookUrl":"https://discord.com/api/webhooks/1/canary"}`,
			"telegram": `{"botToken":"1:canary","chatId":"1"}`,
			"webhook":  `{"url":"http://hook.test/canary","secret":"canary"}`,
			"ntfy":     `{"serverUrl":"http://ntfy.example.com","topic":"canary","auth":"token","token":"canary","priority":4}`,
		} {
			t.Run(name+"/"+typ, func(t *testing.T) {
				var log bytes.Buffer
				st := openStore(t, filepath.Join(t.TempDir(), "m.db"))
				defer func() { _ = st.Close() }()
				ch, err := st.CreateNotification(context.Background(), store.CreateNotificationParams{Name: "c", Type: typ, Config: config})
				if err != nil {
					t.Fatal(err)
				}
				w := New(st, &http.Client{Transport: toAddr(rawServer(t, tc.reply))}, slog.New(slog.NewTextHandler(&log, nil)))
				if err := w.Send(context.Background(), typ, config, e); err == nil || err.Error() != tc.want {
					t.Errorf("error = %v, want %s", err, tc.want)
				}
				w.deliver(context.Background(), store.DueNotifyJobsRow{ID: 1, NotificationID: ch.ID, Type: typ, Config: config, Payload: string(payload)})
				n, err := store.New(st.R).GetNotification(context.Background(), ch.ID)
				if err != nil || n.LastError == nil {
					t.Fatalf("lastError = %v (%v), want %s", n.LastError, err, tc.want)
				}
				if *n.LastError != tc.want {
					t.Errorf("lastError = %q, want %s", *n.LastError, tc.want)
				}
				if !strings.Contains(log.String(), tc.want) || strings.Contains(log.String(), marker) {
					t.Errorf("log = %s", &log)
				}
			})
		}
	}
}

// Errors from before any reply still say what is wrong.
func TestClientErrorText(t *testing.T) {
	plain := httptest.NewServer(http.NotFoundHandler())
	defer plain.Close()
	secure := httptest.NewUnstartedServer(http.NotFoundHandler())
	secure.Config.ErrorLog = slog.NewLogLogger(slog.DiscardHandler, slog.LevelError)
	secure.StartTLS()
	defer secure.Close()
	for addr, want := range map[string]string{
		"http://127.0.0.1:1/canary":                                "connection refused",
		secure.URL + "/canary":                                     "failed to verify certificate",
		strings.Replace(plain.URL, "http", "https", 1) + "/canary": "server gave HTTP response to HTTPS client",
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		err := sendWebhook(ctx, &http.Client{}, WebhookConfig{URL: addr}, testEvent)
		cancel()
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "canary") {
			t.Errorf("%s: %v, want %s", addr, err, want)
		}
	}
	dns := &url.Error{Op: "Post", URL: "http://h/canary", Err: &net.OpError{Op: "dial", Net: "tcp", Err: &net.DNSError{Err: "no such host", Name: "h", IsNotFound: true}}}
	if got := ClientError(dns).Error(); got != "dial tcp: lookup h: no such host" {
		t.Errorf("unknown host: %s", got)
	}
}
