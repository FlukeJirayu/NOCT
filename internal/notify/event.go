// Package notify delivers alerts through notification channels.
package notify

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// ErrSecretMissing is why a channel cannot send: an import creates it without the secret when
// the file does not have it.
var ErrSecretMissing = errors.New("a secret is missing: edit this channel, enter it and send a test message")

// Event is what a job carries: a snapshot taken when the alert fired, so later edits or
// deletes of the monitor do not change the message. It is also the webhook payload.
type Event struct {
	Event           string    `json:"event"`   // monitor.down | monitor.up | monitor.still_down | cert.expiring | domain.expiring | test
	Monitor         Monitor   `json:"monitor"` // of domain.expiring: the first one that uses the domain
	Status          string    `json:"status"`
	PreviousStatus  *string   `json:"previousStatus"`
	Message         string    `json:"message"`
	Time            time.Time `json:"time"`
	DowntimeSeconds *int64    `json:"downtimeSeconds"`
	Domain          string    `json:"domain,omitempty"`      // domain.expiring only
	DomainState     string    `json:"domainState,omitempty"` // with Domain: expiring | expired | not_found
	URL             string    `json:"url,omitempty"`         // page to open; set by Worker.Send
}

type Monitor struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Type   string `json:"type"`
	Target string `json:"target"`
}

// pageURL is the page an alert is about, or "" when Noct does not know its own address.
// A test is about no monitor, so it opens the page it was sent from.
func pageURL(base string, e Event) string {
	switch {
	case base == "":
		return ""
	case e.Event == "test":
		return base + "/notifications"
	default:
		return fmt.Sprintf("%s/monitors/%d", base, e.Monitor.ID)
	}
}

// withLink puts link on its own line after text. Only text is cut to fit limit characters:
// a cut link would open the wrong page.
func withLink(text, link string, limit int) string {
	if link != "" {
		link = "\n" + link
	}
	limit -= utf8.RuneCountInString(link)
	if utf8.RuneCountInString(text) > limit {
		text = string([]rune(text)[:max(limit-1, 0)]) + "…"
	}
	return text + link
}

// Text renders the chat message in the server's time zone.
func Text(e Event) string {
	head := map[string]string{
		"monitor.down":       "[🔴 Down]",
		"monitor.up":         "[✅ Up]",
		"monitor.still_down": "[🔴 ยังล่มอยู่]",
		"test":               "[🔔 ทดสอบ]",
	}[e.Event]
	if e.Event == "cert.expiring" { // one line
		return "[⚠️ Cert] " + e.Monitor.Name + ": " + e.Message
	}
	if e.Event == "domain.expiring" { // the message names the monitors: there can be several
		return "[⚠️ Domain] " + e.Message
	}
	lines := []string{head + " " + e.Monitor.Name}
	if e.Event == "test" {
		lines = append(lines, "ช่องทางนี้รับข้อความแจ้งเตือนได้แล้ว")
	}
	if e.Message != "" {
		lines = append(lines, e.Message)
	}
	if e.DowntimeSeconds != nil {
		lines = append(lines, "ล่มไป "+duration(*e.DowntimeSeconds))
	}
	if e.Monitor.Target != "" {
		lines = append(lines, e.Monitor.Target)
	}
	lines = append(lines, fmt.Sprintf("เวลา (%s): %s", time.Local, e.Time.Local().Format(time.DateTime)))
	return strings.Join(lines, "\n")
}

func duration(s int64) string {
	switch {
	case s < 60:
		return fmt.Sprintf("%d วินาที", s)
	case s < 3600:
		return fmt.Sprintf("%d นาที", s/60)
	case s < 86400:
		return fmt.Sprintf("%d ชั่วโมง %d นาที", s/3600, s%3600/60)
	default:
		return fmt.Sprintf("%d วัน %d ชั่วโมง", s/86400, s%86400/3600)
	}
}
