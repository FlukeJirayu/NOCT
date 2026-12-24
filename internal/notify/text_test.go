package notify

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode"
)

func TestMain(m *testing.M) {
	time.Local = time.FixedZone("Asia/Bangkok", 7*3600) // alerts show local times
	os.Exit(m.Run())
}

var (
	at   = time.Date(2027, 1, 4, 3, 4, 5, 0, time.UTC)
	site = Monitor{ID: 1, Name: "site", Type: "http", Target: "https://example.com"}
)

func seconds(s int64) *int64 { return &s }

func expiring(event string, left time.Duration, f Facts) (Event, *Facts) {
	f.Subject, f.ExpiresAt, f.Now = "example.com", at.Add(left), at
	return Event{Event: event, Monitor: site, Time: at}, &f
}

// golden is every alert text. A change here is a change of what users get.
func golden() []goldenText {
	const day = 24 * time.Hour
	out := []goldenText{
		{e: Event{Event: "monitor.down", Monitor: site, Message: "HTTP 503", Time: at},
			th: "[🔴 Down] site\nHTTP 503\nhttps://example.com\nเวลา (Asia/Bangkok): 2027-01-04 10:04:05"},
		{e: Event{Event: "monitor.still_down", Monitor: site, Message: "HTTP 503", Time: at},
			th: "[🔴 ยังล่มอยู่] site\nHTTP 503\nhttps://example.com\nเวลา (Asia/Bangkok): 2027-01-04 10:04:05"},
		{e: Event{Event: "test", Monitor: Monitor{Name: "team"}, Time: at},
			th: "[🔔 ทดสอบ] team\nช่องทางนี้รับข้อความแจ้งเตือนได้แล้ว\nเวลา (Asia/Bangkok): 2027-01-04 10:04:05"},
	}
	for _, d := range []struct {
		s  int64
		th string
	}{
		{0, "0 วินาที"}, {59, "59 วินาที"}, {60, "1 นาที"}, {3599, "59 นาที"},
		{3600, "1 ชั่วโมง 0 นาที"}, {86399, "23 ชั่วโมง 59 นาที"},
		{86400, "1 วัน 0 ชั่วโมง"}, {2*86400 + 3*3600, "2 วัน 3 ชั่วโมง"},
	} {
		out = append(out, goldenText{e: Event{Event: "monitor.up", Monitor: site, Message: "200 OK", DowntimeSeconds: seconds(d.s), Time: at},
			th: "[✅ Up] site\n200 OK\nล่มไป " + d.th + "\nhttps://example.com\nเวลา (Asia/Bangkok): 2027-01-04 10:04:05"})
	}
	for _, c := range []struct {
		left time.Duration
		th   string
	}{
		{14*day + time.Hour, "จะหมดอายุในอีก 14 วัน (2027-01-18)"},
		{day, "จะหมดอายุในอีก 1 วัน (2027-01-05)"},
		{time.Hour, "จะหมดอายุภายใน 24 ชั่วโมง (2027-01-04)"},
		{0, "หมดอายุแล้ว (2027-01-04)"},
		{-3 * day, "หมดอายุแล้ว (2027-01-01)"},
	} {
		e, f := expiring("cert.expiring", c.left, Facts{})
		out = append(out, goldenText{e: e, f: f, th: "[⚠️ Cert] site: cert ของ example.com " + c.th})
	}
	seven := []string{"a", "b", "c", "d", "e", "f", "g"}
	for _, d := range []struct {
		left     time.Duration
		gone     bool
		monitors []string
		th       string
	}{
		{30 * day, false, seven[:1], "โดเมน example.com จะหมดอายุในอีก 30 วัน (2027-02-03)\nmonitor ที่ใช้: a"},
		{day, false, seven[:5], "โดเมน example.com จะหมดอายุในอีก 1 วัน (2027-01-05)\nmonitor ที่ใช้: a, b, c, d, e"},
		{time.Hour, false, seven[:6], "โดเมน example.com จะหมดอายุภายใน 24 ชั่วโมง (2027-01-04)\nmonitor ที่ใช้: a, b, c, d, e และอีก 1 ตัว"},
		{-day, false, seven, "โดเมน example.com หมดอายุแล้ว (2027-01-03) ควรต่ออายุทันที\nmonitor ที่ใช้: a, b, c, d, e และอีก 2 ตัว"},
		{day, true, seven[:2], "ทะเบียนไม่มีโดเมน example.com แล้ว (วันหมดอายุที่ทราบล่าสุด 2027-01-05) ควรตรวจกับผู้ให้บริการจดโดเมนทันที\nmonitor ที่ใช้: a, b"},
	} {
		e, f := expiring("domain.expiring", d.left, Facts{Gone: d.gone, Monitors: d.monitors})
		out = append(out, goldenText{e: e, f: f, th: "[⚠️ Domain] " + d.th})
	}
	return out
}

type goldenText struct {
	e  Event
	f  *Facts // when Noct words the message
	th string
}

func TestGoldenTexts(t *testing.T) {
	for _, g := range golden() {
		if g.f != nil {
			g.e.Message = Message(g.e.Event, *g.f)
		}
		if got := Text(g.e); got != g.th {
			t.Errorf("%s:\n got %q\nwant %q", g.e.Event, got, g.th)
		}
	}
}

// sources calls fn with every Go file of the server that is not a test, by path from internal/.
func sources(t *testing.T, fn func(path, code string)) {
	t.Helper()
	n := 0
	for _, dir := range []string{"../../internal", "../../cmd"} {
		err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return err
			}
			b, err := os.ReadFile(p)
			n++
			fn(strings.TrimPrefix(filepath.ToSlash(p), "../../"), string(b))
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if n < 50 {
		t.Fatalf("only %d source files read", n)
	}
}

func hasThai(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return unicode.Is(unicode.Thai, r) })
}

// Alert texts written anywhere else would not be translated.
func TestThaiOnlyInCatalogue(t *testing.T) {
	sources(t, func(path, code string) {
		if hasThai(code) != (path == "internal/notify/text.go") {
			t.Errorf("%s: Thai text belongs in internal/notify/text.go, and only there", path)
		}
	})
}

var eventName = regexp.MustCompile(`"((?:monitor|cert|domain|docker)\.[a-z_]+)"`)

// Every event the server can send has its texts and a golden text.
func TestEveryEventHasTexts(t *testing.T) {
	used := map[string]bool{"test": true}
	sources(t, func(path, code string) {
		// The api package has names of its own, such as docker.containers, and sends only "test".
		if strings.HasPrefix(path, "internal/api/") || strings.HasPrefix(path, "cmd/") {
			return
		}
		for _, m := range eventName.FindAllStringSubmatch(code, -1) {
			used[m[1]] = true
		}
	})
	if len(used) < 6 {
		t.Fatalf("found only the events %v", used)
	}
	tested := map[string]bool{}
	for _, g := range golden() {
		tested[g.e.Event] = true
	}
	for event := range used {
		if !tested[event] {
			t.Errorf("%s has no golden text", event)
		}
		if thai.events[event].head == "" {
			t.Errorf("%s has no text", event)
		}
	}
}
