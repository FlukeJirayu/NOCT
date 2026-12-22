// Package notify delivers alerts through notification channels.
package notify

import (
	"fmt"
	"strings"
	"time"
)

// Event is what a job carries: a snapshot taken when the alert fired, so later edits or
// deletes of the monitor do not change the message. It is also the webhook payload.
type Event struct {
	Event           string    `json:"event"` // monitor.down | monitor.up | monitor.still_down | cert.expiring | test
	Monitor         Monitor   `json:"monitor"`
	Status          string    `json:"status"`
	PreviousStatus  *string   `json:"previousStatus"`
	Message         string    `json:"message"`
	Time            time.Time `json:"time"`
	DowntimeSeconds *int64    `json:"downtimeSeconds"`
}

type Monitor struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Type   string `json:"type"`
	Target string `json:"target"`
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
