package notify

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/FlukeJirayu/NOCT/internal/store"
)

// smtpServer accepts any number of plain sessions and answers normally, except to the commands
// that start with stage ("" is the greeting, "." the end of the data). They get reply, in which
// ECHO becomes all that the client sent, with the login decoded, as a server that wants the
// password to be shown would send it.
func smtpServer(t *testing.T, stage, reply string) (port int) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	session := func(conn net.Conn) {
		defer func() { _ = conn.Close() }()
		rd := bufio.NewReader(conn)
		seen := ""
		say := func(cmd, normal string) {
			if cmd == stage || stage != "" && strings.HasPrefix(cmd, stage) {
				normal = strings.ReplaceAll(reply, "ECHO", seen)
			}
			_, _ = io.WriteString(conn, normal+"\r\n")
		}
		say("", "220 fake ESMTP")
		inData := false
		for {
			line, err := rd.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimSpace(line)
			seen += line + " "
			if blob, ok := strings.CutPrefix(line, "AUTH PLAIN "); ok {
				login, _ := base64.StdEncoding.DecodeString(blob)
				seen += strings.ReplaceAll(string(login), "\x00", " ") + " "
			}
			switch {
			case inData:
				if line == "." {
					inData = false
					say(".", "250 queued")
				}
			case line == "DATA":
				inData = stage != "DATA"
				say(line, "354 go")
			case line == "STARTTLS":
				say(line, "220 go")
				if stage == "TLS" { // answers the handshake with text
					_, _ = rd.Peek(1)
					_, _ = rd.Discard(rd.Buffered())
					_, _ = io.WriteString(conn, reply+"\r\n")
				}
			case strings.HasPrefix(line, "AUTH"):
				say(line, "235 ok")
			case line == "QUIT":
				say(line, "221 bye")
				return
			default:
				say(strings.Replace(line, "HELO", "EHLO", 1), "250 fake")
			}
		}
	}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go session(conn)
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

// Nothing that a mail server sends, nor the login, reaches the returned error (which is also
// what the test endpoint replies), lastError or the log. Every secret and reply has "canary".
func TestMailReplyNotInErrors(t *testing.T) {
	old := Backoff
	Backoff = nil
	defer func() { Backoff = old }()
	payload, _ := json.Marshal(testEvent)
	const refused, invalid = "the mail server refused ", ": invalid reply from the server"
	for name, tc := range map[string]struct{ security, stage, reply, want string }{
		"greeting":     {"none", "", "554 canary", "no SMTP greeting from server"},
		"EHLO":         {"none", "EHLO", "501 canary ECHO", refused + "EHLO (501)"},
		"STARTTLS":     {"starttls", "STARTTLS", "454 canary ECHO", refused + "STARTTLS (454)"},
		"login":        {"none", "AUTH", "535 canary ECHO", refused + "the login (535)"},
		"login, lines": {"none", "AUTH", "535-canary\r\n535 ECHO", refused + "the login (535)"},
		"sender":       {"none", "MAIL", "553 canary ECHO", refused + "the sender address (553)"},
		"recipient":    {"none", "RCPT TO:<two@", "550 canary ECHO", refused + "recipient 2 (550)"},
		"DATA":         {"none", "DATA", "451 canary ECHO", refused + "DATA (451)"},
		"message":      {"none", ".", "552 canary ECHO", refused + "the message (552)"},

		"EHLO, no code":       {"none", "EHLO", "canary ECHO", "failed at EHLO" + invalid},
		"STARTTLS, no code":   {"starttls", "STARTTLS", "canary ECHO", "failed at STARTTLS" + invalid},
		"login, no code":      {"none", "AUTH", "canary ECHO", "failed at the login" + invalid},
		"login, bad base64":   {"none", "AUTH", "334 canary ECHO", "failed at the login" + invalid},
		"login, challenge":    {"none", "AUTH", "334 Y2FuYXJ5", "failed at the login" + invalid},
		"sender, no code":     {"none", "MAIL", "canary ECHO", "failed at the sender address" + invalid},
		"recipient, no code":  {"none", "RCPT", "canary ECHO", "failed at recipient 1" + invalid},
		"DATA, no code":       {"none", "DATA", "canary ECHO", "failed at DATA" + invalid},
		"message, no code":    {"none", ".", "canary ECHO", "failed at the message" + invalid},
		"no TLS":              {"tls", "", "220 canary", "failed at the connection: the server did not answer with TLS"},
		"no TLS, after start": {"starttls", "TLS", "canary", "failed at STARTTLS: the server did not answer with TLS"},
	} {
		t.Run(name, func(t *testing.T) {
			b, _ := json.Marshal(EmailConfig{SMTPHost: "127.0.0.1", SMTPPort: smtpServer(t, tc.stage, tc.reply), Security: tc.security,
				Username: "canary-user", Password: "canary-pass", From: "mon@example.test", To: []string{"one@example.test", "two@example.test"}})
			config := string(b)
			var log bytes.Buffer
			st := openStore(t, filepath.Join(t.TempDir(), "m.db"))
			defer func() { _ = st.Close() }()
			ch, err := st.CreateNotification(context.Background(), store.CreateNotificationParams{Name: "c", Type: "email", Config: config})
			if err != nil {
				t.Fatal(err)
			}
			w := New(st, &http.Client{}, slog.New(slog.NewTextHandler(&log, nil)))
			if err := w.Send(context.Background(), "email", config, testEvent); err == nil || err.Error() != tc.want {
				t.Errorf("error = %v, want %s", err, tc.want)
			}
			w.deliver(context.Background(), store.DueNotifyJobsRow{ID: 1, NotificationID: ch.ID, Type: "email", Config: config, Payload: string(payload)})
			n, err := store.New(st.R).GetNotification(context.Background(), ch.ID)
			if err != nil || n.LastError == nil {
				t.Fatalf("lastError = %v (%v), want %s", n.LastError, err, tc.want)
			}
			if *n.LastError != tc.want {
				t.Errorf("lastError = %q, want %s", *n.LastError, tc.want)
			}
			if !strings.Contains(log.String(), tc.want) || strings.Contains(log.String(), "canary") {
				t.Errorf("log = %s", &log)
			}
		})
	}
}

// Errors that do not come from the server still say what is wrong.
// A mail that the server took counts as sent, whatever it answers to QUIT: an error would
// send the same mail again.
func TestMailSentWhenQuitFails(t *testing.T) {
	for _, reply := range []string{"421 going down", "nonsense"} {
		cfg := EmailConfig{SMTPHost: "127.0.0.1", SMTPPort: smtpServer(t, "QUIT", reply), Security: "none",
			From: "mon@example.test", To: []string{"one@example.test"}}
		if err := sendEmail(context.Background(), cfg, "text"); err != nil {
			t.Errorf("QUIT answered %q: error = %v, want none", reply, err)
		}
	}
}

func TestMailErrorText(t *testing.T) {
	cfg := EmailConfig{SMTPHost: "127.0.0.1", SMTPPort: 1, Security: "none", Username: "canary", Password: "canary", From: "a@example.test", To: []string{"b@example.test"}}
	if err := sendEmail(t.Context(), cfg, "x"); err == nil || !strings.HasSuffix(err.Error(), "connection refused") || strings.Contains(err.Error(), "canary") {
		t.Errorf("closed port = %v", err)
	}
	// The same address in a form that net/smtp does not take for localhost.
	cfg.SMTPHost, cfg.SMTPPort = "::ffff:127.0.0.1", smtpServer(t, "none", "")
	if err := sendEmail(t.Context(), cfg, "x"); err == nil || err.Error() != "the login needs an encrypted connection" {
		t.Errorf("login without encryption = %v", err)
	}
	expired, cancel := context.WithTimeout(t.Context(), 0)
	defer cancel()
	for _, cfg.Security = range []string{"none", "tls"} {
		if err := sendEmail(expired, cfg, "x"); err == nil || err.Error() != "failed at the connection: timeout" {
			t.Errorf("timeout, %s = %v", cfg.Security, err)
		}
	}
}
