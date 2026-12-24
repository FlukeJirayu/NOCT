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
	Event           string    `json:"event"`   // monitor.down | monitor.up | monitor.still_down | cert.expiring | domain.expiring | docker.unreachable | docker.reachable | test
	Monitor         Monitor   `json:"monitor"` // of domain.expiring: the first one that uses the domain
	Status          string    `json:"status"`
	PreviousStatus  *string   `json:"previousStatus"`
	Message         string    `json:"message"`
	Language        string    `json:"language"` // th | en: of the alert, set when it fired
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
	case strings.HasPrefix(e.Event, "docker."):
		return base + "/containers"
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

// Sample is an example alert, to show what a language looks like.
func Sample(language string) string {
	down := int64(3 * 60)
	return Text(Event{Event: "monitor.up", Language: language, Monitor: Monitor{Name: "example.com", Target: "https://example.com"},
		DowntimeSeconds: &down, Time: time.Now()})
}

// Text renders the chat message in the server's time zone.
func Text(e Event) string {
	l := in(e.Language)
	about := l.event(e.Event)
	switch e.Event {
	case "cert.expiring": // one line
		return about.head + " " + e.Monitor.Name + ": " + e.Message
	case "domain.expiring": // the message names the monitors: there can be several
		return about.head + " " + e.Message
	}
	lines := []string{about.head + " " + e.Monitor.Name}
	if e.Event == "test" { // not in Message, which a webhook gets empty
		lines = append(lines, about.message(Facts{}))
	}
	if e.Message != "" {
		lines = append(lines, e.Message)
	}
	if e.DowntimeSeconds != nil {
		lines = append(lines, fmt.Sprintf(l.wasDown, l.duration(*e.DowntimeSeconds)))
	}
	if e.Monitor.Target != "" {
		lines = append(lines, e.Monitor.Target)
	}
	lines = append(lines, fmt.Sprintf(l.time, time.Local, e.Time.Local().Format(l.clock)))
	return strings.Join(lines, "\n")
}
