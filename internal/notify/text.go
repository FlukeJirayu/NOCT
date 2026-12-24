package notify

import (
	"fmt"
	"math"
	"strings"
	"time"
)

// This file is the only place with alert texts: a new event needs one entry in events.

// texts is everything Noct writes in an alert.
type texts struct {
	events   map[string]eventText // by Event.Event
	wasDown  string               // %s is a duration
	duration func(seconds int64) string
	time     string // %s is the time zone, then the time
	clock    string // layout of that time
}

type eventText struct {
	head string // first line, before the name
	// message is what Noct says about the event; nil when the message is a check's result.
	message func(Facts) string
}

// Facts are what Message puts in a text.
type Facts struct {
	Subject        string // host of the certificate, or the domain
	ExpiresAt, Now time.Time
	Gone           bool     // the registry no longer knows the domain
	Monitors       []string // that use the domain
}

func (f Facts) expired() bool { return !f.ExpiresAt.After(f.Now) }

// days left, rounded down.
func (f Facts) days() int64 { return int64(math.Floor(f.ExpiresAt.Sub(f.Now).Hours() / 24)) }

func (f Facts) date(layout string) string { return f.ExpiresAt.Local().Format(layout) }

const maxNames = 5 // monitors named in an alert

// names are the monitors to name, and how many are left out.
func (f Facts) names() (shown string, more int) {
	n := min(len(f.Monitors), maxNames)
	return strings.Join(f.Monitors[:n], ", "), len(f.Monitors) - n
}

// Message is Event.Message of an event that Noct words itself.
func Message(event string, f Facts) string { return thai.events[event].message(f) }

var thai = texts{
	events: map[string]eventText{
		"monitor.down":       {head: "[🔴 Down]"},
		"monitor.up":         {head: "[✅ Up]"},
		"monitor.still_down": {head: "[🔴 ยังล่มอยู่]"},
		"test": {head: "[🔔 ทดสอบ]", message: func(Facts) string {
			return "ช่องทางนี้รับข้อความแจ้งเตือนได้แล้ว"
		}},
		"cert.expiring": {head: "[⚠️ Cert]", message: func(f Facts) string {
			date := f.date(time.DateOnly)
			switch {
			case f.expired():
				return fmt.Sprintf("cert ของ %s หมดอายุแล้ว (%s)", f.Subject, date)
			case f.days() == 0:
				return fmt.Sprintf("cert ของ %s จะหมดอายุภายใน 24 ชั่วโมง (%s)", f.Subject, date)
			}
			return fmt.Sprintf("cert ของ %s จะหมดอายุในอีก %d วัน (%s)", f.Subject, f.days(), date)
		}},
		"domain.expiring": {head: "[⚠️ Domain]", message: func(f Facts) string {
			date := f.date(time.DateOnly)
			msg := fmt.Sprintf("โดเมน %s จะหมดอายุในอีก %d วัน (%s)", f.Subject, f.days(), date)
			switch {
			case f.Gone:
				msg = fmt.Sprintf("ทะเบียนไม่มีโดเมน %s แล้ว (วันหมดอายุที่ทราบล่าสุด %s) ควรตรวจกับผู้ให้บริการจดโดเมนทันที", f.Subject, date)
			case f.expired():
				msg = fmt.Sprintf("โดเมน %s หมดอายุแล้ว (%s) ควรต่ออายุทันที", f.Subject, date)
			case f.days() == 0:
				msg = fmt.Sprintf("โดเมน %s จะหมดอายุภายใน 24 ชั่วโมง (%s)", f.Subject, date)
			}
			names, more := f.names()
			msg += "\nmonitor ที่ใช้: " + names
			if more > 0 {
				msg += fmt.Sprintf(" และอีก %d ตัว", more)
			}
			return msg
		}},
	},
	wasDown: "ล่มไป %s",
	duration: func(s int64) string {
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
	},
	time:  "เวลา (%s): %s",
	clock: time.DateTime,
}
