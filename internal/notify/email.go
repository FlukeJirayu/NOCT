package notify

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"strconv"
	"strings"
	"time"
)

// EmailConfig is the stored config of an email channel.
type EmailConfig struct {
	SMTPHost string   `json:"smtpHost"`
	SMTPPort int      `json:"smtpPort"`
	Security string   `json:"security"` // none | starttls | tls
	Username string   `json:"username,omitempty"`
	Password string   `json:"password,omitempty"`
	From     string   `json:"from"`
	To       []string `json:"to"`
}

func sendEmail(ctx context.Context, cfg EmailConfig, text string) error {
	if cfg.Username != "" && cfg.Password == "" { // a login needs both; a server without login has no username
		return ErrSecretMissing
	}
	from, err := mail.ParseAddress(cfg.From)
	if err != nil {
		return fmt.Errorf("bad from address: %w", err)
	}
	to := make([]*mail.Address, len(cfg.To))
	for i, s := range cfg.To {
		if to[i], err = mail.ParseAddress(s); err != nil {
			return fmt.Errorf("bad to address %q: %w", s, err)
		}
	}

	addr := net.JoinHostPort(cfg.SMTPHost, strconv.Itoa(cfg.SMTPPort))
	tlsCfg := &tls.Config{ServerName: cfg.SMTPHost}
	var conn net.Conn
	if cfg.Security == "tls" {
		conn, err = (&tls.Dialer{Config: tlsCfg}).DialContext(ctx, "tcp", addr)
	} else {
		conn, err = (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return mailError("the connection", err)
	}
	if d, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(d)
	}
	c, err := smtp.NewClient(conn, cfg.SMTPHost)
	if err != nil {
		_ = conn.Close()
		// Fixed text: the peer's first line could be any internal service's banner.
		return errors.New("no SMTP greeting from server")
	}
	defer func() { _ = c.Close() }()
	if err := c.Hello("localhost"); err != nil { // the default name; said here so that its error has its own stage
		return mailError("EHLO", err)
	}
	if cfg.Security == "starttls" {
		if err := c.StartTLS(tlsCfg); err != nil {
			return mailError("STARTTLS", err)
		}
	}
	if cfg.Username != "" {
		// PlainAuth refuses to send the password over an unencrypted link (except to localhost).
		if err := c.Auth(smtp.PlainAuth("", cfg.Username, cfg.Password, cfg.SMTPHost)); err != nil {
			if err.Error() == "unencrypted connection" { // from PlainAuth, which has no error value for it
				return errors.New("the login needs an encrypted connection")
			}
			return mailError("the login", err)
		}
	}
	if err := c.Mail(from.Address); err != nil {
		return mailError("the sender address", err)
	}
	for i, a := range to {
		if err := c.Rcpt(a.Address); err != nil {
			return mailError(fmt.Sprintf("recipient %d", i+1), err)
		}
	}
	w, err := c.Data()
	if err != nil {
		return mailError("DATA", err)
	}
	if _, err := w.Write(message(from, to, text)); err != nil {
		return mailError("the message", err)
	}
	if err := w.Close(); err != nil {
		return mailError("the message", err)
	}
	// The server has the mail. An error from here on would send it again at the retry.
	_ = c.Quit()
	return nil
}

// mailError says at which stage a mail failed, with the server's code but, for the reason in
// ClientError, never its words: a server can repeat the login it was sent.
func mailError(stage string, err error) error {
	var reply *textproto.Error
	if errors.As(err, &reply) {
		return fmt.Errorf("the mail server refused %s (%d)", stage, reply.Code)
	}
	var record tls.RecordHeaderError
	if errors.As(err, &record) {
		return fmt.Errorf("failed at %s: the server did not answer with TLS", stage)
	}
	return fmt.Errorf("failed at %s: %w", stage, ClientError(err))
}

// message builds a UTF-8 plain-text mail whose subject is the first line of text.
func message(from *mail.Address, to []*mail.Address, text string) []byte {
	subject, _, _ := strings.Cut(text, "\n")
	subject = strings.NewReplacer("\r", "", "\n", "").Replace(subject) // no header injection
	tos := make([]string, len(to))
	for i, a := range to {
		tos[i] = a.String()
	}
	var b bytes.Buffer
	fmt.Fprintf(&b, "From: %s\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\n", from, strings.Join(tos, ", "),
		mime.QEncoding.Encode("utf-8", subject), time.Now().Format(time.RFC1123Z))
	b.WriteString("MIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: base64\r\n\r\n")
	enc := base64.StdEncoding.EncodeToString([]byte(strings.ReplaceAll(text, "\n", "\r\n")))
	for len(enc) > 76 {
		b.WriteString(enc[:76] + "\r\n")
		enc = enc[76:]
	}
	b.WriteString(enc + "\r\n")
	return b.Bytes()
}
