package notify

import (
	"fmt"
	"math"
	"strings"
	"time"
)

// This file is the only place with alert texts: a new event needs one entry in events of each
// language.

// Languages of alerts, as stored and as in Event.Language.
const (
	Thai    = "th"
	English = "en"
)

var catalogue = map[string]*texts{Thai: &thai, English: &english}

// in returns the texts of language. Anything unknown is Thai: alerts queued before there was a
// choice have no language, and their messages are Thai.
func in(language string) *texts {
	if l, ok := catalogue[language]; ok {
		return l
	}
	return &thai
}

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
	Affected       int64    // docker monitors that Docker does not answer
	Reason         string   // what the latest try to reach Docker got
	Listed         bool     // Docker still answers the container list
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
func Message(language, event string, f Facts) string {
	return in(language).event(event).message(f)
}

// event returns the texts of an event. One without texts shows its name: a test finds it, but an
// alert must never be lost or empty because of it.
func (l *texts) event(name string) eventText {
	t := l.events[name]
	if t.head == "" {
		t.head = "[" + name + "]"
	}
	if t.message == nil {
		t.message = func(Facts) string { return name }
	}
	return t
}

var thai = texts{
	events: map[string]eventText{
		"monitor.down":       {head: "[🔴 Down]"},
		"monitor.up":         {head: "[✅ Up]"},
		"monitor.still_down": {head: "[🔴 ยังล่มอยู่]"},
		"test": {head: "[🔔 ทดสอบ]", message: func(Facts) string {
			return "ช่องทางนี้รับข้อความแจ้งเตือนได้แล้ว"
		}},
		"docker.unreachable": {head: "[🔴 Down]", message: func(f Facts) string {
			what := "ติดต่อ Docker ไม่ได้"
			if f.Listed {
				what = "Docker ตอบรายการ container แต่ไม่ตอบสถานะของแต่ละตัว"
			}
			return fmt.Sprintf("%s จึงไม่รู้สถานะของ docker monitor %d ตัว (%s)", what, f.Affected, f.Reason)
		}},
		"docker.reachable": {head: "[✅ Up]", message: func(Facts) string { return "ติดต่อ Docker ได้แล้ว" }},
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

var english = texts{
	events: map[string]eventText{
		"monitor.down":       {head: "[🔴 Down]"},
		"monitor.up":         {head: "[✅ Up]"},
		"monitor.still_down": {head: "[🔴 Still down]"},
		"test":               {head: "[🔔 Test]", message: func(Facts) string { return "This channel can receive alerts" }},
		"docker.unreachable": {head: "[🔴 Down]", message: func(f Facts) string {
			what, whose := "Cannot reach Docker", fmt.Sprintf("%d docker monitors", f.Affected)
			if f.Listed {
				what = "Docker answers the container list, but not about any container"
			}
			if f.Affected == 1 {
				whose = "1 docker monitor"
			}
			return fmt.Sprintf("%s, so the status of %s is unknown (%s)", what, whose, f.Reason)
		}},
		"docker.reachable": {head: "[✅ Up]", message: func(Facts) string { return "Docker answers again" }},
		"cert.expiring": {head: "[⚠️ Cert]", message: func(f Facts) string {
			date := f.date(englishDate)
			switch {
			case f.expired():
				return fmt.Sprintf("The certificate of %s has expired (%s)", f.Subject, date)
			case f.days() == 0:
				return fmt.Sprintf("The certificate of %s expires within 24 hours (%s)", f.Subject, date)
			}
			return fmt.Sprintf("The certificate of %s expires in %s (%s)", f.Subject, englishDays(f.days()), date)
		}},
		"domain.expiring": {head: "[⚠️ Domain]", message: func(f Facts) string {
			date := f.date(englishDate)
			msg := fmt.Sprintf("The domain %s expires in %s (%s)", f.Subject, englishDays(f.days()), date)
			switch {
			case f.Gone:
				msg = fmt.Sprintf("The registry no longer has the domain %s (last known expiry date %s). Check with your registrar now", f.Subject, date)
			case f.expired():
				msg = fmt.Sprintf("The domain %s has expired (%s). Renew it now", f.Subject, date)
			case f.days() == 0:
				msg = fmt.Sprintf("The domain %s expires within 24 hours (%s)", f.Subject, date)
			}
			names, more := f.names()
			msg += "\nUsed by: " + names
			if more > 0 {
				msg += fmt.Sprintf(" and %d more", more)
			}
			return msg
		}},
	},
	wasDown: "Was down for %s",
	duration: func(s int64) string {
		switch {
		case s < 60:
			return fmt.Sprintf("%d s", s)
		case s < 3600:
			return fmt.Sprintf("%d min", s/60)
		case s < 86400:
			return fmt.Sprintf("%d h %d min", s/3600, s%3600/60)
		default:
			return fmt.Sprintf("%s %d h", englishDays(s/86400), s%86400/3600)
		}
	},
	time:  "Time (%s): %s",
	clock: englishDate + " " + time.TimeOnly,
}

const englishDate = "2 Jan 2006" // the month as a word: 01/02 is two dates

func englishDays(n int64) string {
	if n == 1 {
		return "1 day"
	}
	return fmt.Sprintf("%d days", n)
}
