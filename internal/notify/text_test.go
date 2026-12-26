package notify

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"mime"
	"net/http"
	"net/mail"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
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
			th: "[🔴 Down] site\nHTTP 503\nhttps://example.com\nเวลา (Asia/Bangkok): 2027-01-04 10:04:05",
			en: "[🔴 Down] site\nHTTP 503\nhttps://example.com\nTime (Asia/Bangkok): 4 Jan 2027 10:04:05"},
		{e: Event{Event: "monitor.still_down", Monitor: site, Message: "HTTP 503", Time: at},
			th: "[🔴 ยังล่มอยู่] site\nHTTP 503\nhttps://example.com\nเวลา (Asia/Bangkok): 2027-01-04 10:04:05",
			en: "[🔴 Still down] site\nHTTP 503\nhttps://example.com\nTime (Asia/Bangkok): 4 Jan 2027 10:04:05"},
		{e: Event{Event: "test", Monitor: Monitor{Name: "team"}, Time: at},
			th: "[🔔 ทดสอบ] team\nช่องทางนี้รับข้อความแจ้งเตือนได้แล้ว\nเวลา (Asia/Bangkok): 2027-01-04 10:04:05",
			en: "[🔔 Test] team\nThis channel can receive alerts\nTime (Asia/Bangkok): 4 Jan 2027 10:04:05"},
	}
	for _, d := range []struct {
		s      int64
		th, en string
	}{
		{0, "0 วินาที", "0 s"},
		{59, "59 วินาที", "59 s"},
		{60, "1 นาที", "1 min"},
		{3599, "59 นาที", "59 min"},
		{3600, "1 ชั่วโมง 0 นาที", "1 h 0 min"},
		{86399, "23 ชั่วโมง 59 นาที", "23 h 59 min"},
		{86400, "1 วัน 0 ชั่วโมง", "1 day 0 h"},
		{2*86400 + 3*3600, "2 วัน 3 ชั่วโมง", "2 days 3 h"},
	} {
		out = append(out, goldenText{e: Event{Event: "monitor.up", Monitor: site, Message: "200 OK", DowntimeSeconds: seconds(d.s), Time: at},
			th: "[✅ Up] site\n200 OK\nล่มไป " + d.th + "\nhttps://example.com\nเวลา (Asia/Bangkok): 2027-01-04 10:04:05",
			en: "[✅ Up] site\n200 OK\nWas down for " + d.en + "\nhttps://example.com\nTime (Asia/Bangkok): 4 Jan 2027 10:04:05"})
	}
	for _, c := range []struct {
		left   time.Duration
		th, en string
	}{
		{14*day + time.Hour, "จะหมดอายุในอีก 14 วัน (2027-01-18)", "expires in 14 days (18 Jan 2027)"},
		{day, "จะหมดอายุในอีก 1 วัน (2027-01-05)", "expires in 1 day (5 Jan 2027)"},
		{time.Hour, "จะหมดอายุภายใน 24 ชั่วโมง (2027-01-04)", "expires within 24 hours (4 Jan 2027)"},
		{0, "หมดอายุแล้ว (2027-01-04)", "has expired (4 Jan 2027)"},
		{-3 * day, "หมดอายุแล้ว (2027-01-01)", "has expired (1 Jan 2027)"},
	} {
		e, f := expiring("cert.expiring", c.left, Facts{})
		out = append(out, goldenText{e: e, f: f, th: "[⚠️ Cert] site: cert ของ example.com " + c.th, en: "[⚠️ Cert] site: The certificate of example.com " + c.en})
	}
	docker := Monitor{Name: "Docker", Type: "docker"}
	for _, d := range []struct {
		f      Facts
		th, en string
	}{
		{Facts{Affected: 1}, "ติดต่อ Docker ไม่ได้ จึงไม่รู้สถานะของ docker monitor 1 ตัว", "Cannot reach Docker, so the status of 1 docker monitor is unknown"},
		{Facts{Affected: 7}, "ติดต่อ Docker ไม่ได้ จึงไม่รู้สถานะของ docker monitor 7 ตัว", "Cannot reach Docker, so the status of 7 docker monitors is unknown"},
		{Facts{Affected: 7, Listed: true}, "Docker ตอบรายการ container แต่ไม่ตอบสถานะของแต่ละตัว จึงไม่รู้สถานะของ docker monitor 7 ตัว",
			"Docker answers the container list, but not about any container, so the status of 7 docker monitors is unknown"},
	} {
		d.f.Reason = "timeout"
		out = append(out, goldenText{e: Event{Event: "docker.unreachable", Monitor: docker, Time: at}, f: &d.f,
			th: "[🔴 Down] Docker\n" + d.th + " (timeout)\nเวลา (Asia/Bangkok): 2027-01-04 10:04:05",
			en: "[🔴 Down] Docker\n" + d.en + " (timeout)\nTime (Asia/Bangkok): 4 Jan 2027 10:04:05"})
	}
	out = append(out, goldenText{e: Event{Event: "docker.reachable", Monitor: docker, DowntimeSeconds: seconds(90), Time: at}, f: &Facts{},
		th: "[✅ Up] Docker\nติดต่อ Docker ได้แล้ว\nล่มไป 1 นาที\nเวลา (Asia/Bangkok): 2027-01-04 10:04:05",
		en: "[✅ Up] Docker\nDocker answers again\nWas down for 1 min\nTime (Asia/Bangkok): 4 Jan 2027 10:04:05"})
	seven := []string{"a", "b", "c", "d", "e", "f", "g"}
	for _, d := range []struct {
		left     time.Duration
		gone     bool
		monitors []string
		th, en   string
	}{
		{30 * day, false, seven[:1], "โดเมน example.com จะหมดอายุในอีก 30 วัน (2027-02-03)\nmonitor ที่ใช้: a",
			"The domain example.com expires in 30 days (3 Feb 2027)\nUsed by: a"},
		{day, false, seven[:5], "โดเมน example.com จะหมดอายุในอีก 1 วัน (2027-01-05)\nmonitor ที่ใช้: a, b, c, d, e",
			"The domain example.com expires in 1 day (5 Jan 2027)\nUsed by: a, b, c, d, e"},
		{time.Hour, false, seven[:6], "โดเมน example.com จะหมดอายุภายใน 24 ชั่วโมง (2027-01-04)\nmonitor ที่ใช้: a, b, c, d, e และอีก 1 ตัว",
			"The domain example.com expires within 24 hours (4 Jan 2027)\nUsed by: a, b, c, d, e and 1 more"},
		{-day, false, seven, "โดเมน example.com หมดอายุแล้ว (2027-01-03) ควรต่ออายุทันที\nmonitor ที่ใช้: a, b, c, d, e และอีก 2 ตัว",
			"The domain example.com has expired (3 Jan 2027). Renew it now\nUsed by: a, b, c, d, e and 2 more"},
		{day, true, seven[:2], "ทะเบียนไม่มีโดเมน example.com แล้ว (วันหมดอายุที่ทราบล่าสุด 2027-01-05) ควรตรวจกับผู้ให้บริการจดโดเมนทันที\nmonitor ที่ใช้: a, b",
			"The registry no longer has the domain example.com (last known expiry date 5 Jan 2027). Check with your registrar now\nUsed by: a, b"},
	} {
		e, f := expiring("domain.expiring", d.left, Facts{Gone: d.gone, Monitors: d.monitors})
		out = append(out, goldenText{e: e, f: f, th: "[⚠️ Domain] " + d.th, en: "[⚠️ Domain] " + d.en})
	}
	return out
}

type goldenText struct {
	e  Event
	f  *Facts // when Noct words the message
	th string
	en string
}

func TestGoldenTexts(t *testing.T) {
	for _, g := range golden() {
		for language, want := range map[string]string{Thai: g.th, English: g.en, "": g.th} { // "": queued before languages
			if g.f != nil {
				g.e.Message = Message(language, g.e.Event, *g.f)
			}
			g.e.Language = language
			if got := Text(g.e); got != want {
				t.Errorf("%s in %q:\n got %q\nwant %q", g.e.Event, language, got, want)
			}
		}
	}
}

var leftover = regexp.MustCompile(`%!|%[a-z]`)

// Every alert, in every language, through every type of channel.
func TestAlertsThroughEveryChannel(t *testing.T) {
	rt := &roundTrip{}
	w := New(nil, &http.Client{Transport: rt}, quiet)
	for _, g := range golden() {
		for language := range catalogue {
			e, want := g.e, map[string]string{Thai: g.th, English: g.en}[language]
			e.Language = language
			if g.f != nil {
				e.Message = Message(language, e.Event, *g.f)
			}
			for typ, config := range map[string]string{
				"discord":  `{"webhookUrl":"https://discord.com/api/webhooks/1/tok"}`,
				"telegram": `{"botToken":"1:a","chatId":"1"}`,
				"ntfy":     `{"serverUrl":"http://ntfy.test","topic":"t","auth":"none","priority":4}`,
				"webhook":  `{"url":"http://hook.test"}`,
				"email":    "",
			} {
				if typ == "email" {
					port, data := fakeSMTP(t)
					config = fmt.Sprintf(`{"smtpHost":"127.0.0.1","smtpPort":%d,"security":"none","from":"a@example.test","to":["b@example.test"]}`, port)
					if err := w.Send(t.Context(), typ, config, e); err != nil {
						t.Fatal(err)
					}
					head, body, _ := strings.Cut(<-data, "\r\n\r\n")
					text, err := base64.StdEncoding.DecodeString(body)
					if got := strings.ReplaceAll(string(text), "\r\n", "\n"); err != nil || got != want {
						t.Errorf("email, %s in %s: %q, want %q", e.Event, language, got, want)
					}
					m, err := mail.ReadMessage(strings.NewReader(head + "\r\n\r\n"))
					if err != nil {
						t.Fatal(err)
					}
					subject, err := new(mime.WordDecoder).DecodeHeader(m.Header.Get("Subject"))
					if first, _, _ := strings.Cut(want, "\n"); err != nil || subject != first {
						t.Errorf("email subject %q (%v), want %q", subject, err, first)
					}
					continue
				}
				if err := w.Send(t.Context(), typ, config, e); err != nil {
					t.Fatal(err)
				}
				var body struct{ Content, Text, Message, Language, Event string }
				if err := json.Unmarshal(rt.body, &body); err != nil {
					t.Fatal(err)
				}
				got := body.Content + body.Text + body.Message // each type sets one
				if typ == "webhook" {
					if body.Event != e.Event || body.Language != language || got != e.Message {
						t.Errorf("webhook, %s in %s: %s", e.Event, language, rt.body)
					}
				} else if got != want {
					t.Errorf("%s, %s in %s: %q, want %q", typ, e.Event, language, got, want)
				}
				if all := string(rt.body); leftover.MatchString(all) || language != Thai && hasThai(all) {
					t.Errorf("%s, %s in %s: %s", typ, e.Event, language, all)
				}
			}
		}
	}
}

func TestSample(t *testing.T) {
	if s := Sample(English); hasThai(s) || !strings.Contains(s, "Was down for 3 min") {
		t.Errorf("English sample %q", s)
	}
	if s := Sample(Thai); !strings.Contains(s, "ล่มไป 3 นาที") {
		t.Errorf("Thai sample %q", s)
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

// sentEvents lists the kinds of event that the code can send: every constant of type Alert, and
// what is given to notify.Event or to a function that makes one from a parameter called event. An
// event it cannot name is an error, so that a new way to send one is not missed.
func sentEvents(t *testing.T) map[string]bool {
	t.Helper()
	var files []*ast.File
	fset := token.NewFileSet()
	sources(t, func(path, code string) {
		f, err := parser.ParseFile(fset, path, code, 0)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
	})
	name := func(e ast.Expr) string { // of a type or function, without its package
		if s, ok := e.(*ast.SelectorExpr); ok {
			return s.Sel.Name
		}
		if id, ok := e.(*ast.Ident); ok {
			return id.Name
		}
		return ""
	}
	inspect := func(fn func(ast.Node)) {
		for _, f := range files {
			ast.Inspect(f, func(n ast.Node) bool { fn(n); return true })
		}
	}

	makers := map[string]int{} // function name: position of its parameter event
	inspect(func(n ast.Node) {
		f, ok := n.(*ast.FuncDecl)
		if !ok || f.Type.Results == nil || name(f.Type.Results.List[0].Type) != "Event" {
			return
		}
		i := 0
		for _, field := range f.Type.Params.List {
			for _, p := range field.Names {
				if p.Name == "event" {
					makers[f.Name.Name] = i
				}
				i++
			}
		}
	})

	sent := map[string]bool{}
	add := func(e ast.Expr) {
		if lit, ok := e.(*ast.BasicLit); ok && lit.Kind == token.STRING {
			s, _ := strconv.Unquote(lit.Value)
			if s != "" { // NoAlert
				sent[s] = true
			}
			return
		}
		if id, ok := e.(*ast.Ident); ok && id.Name == "event" {
			return // the parameter of a maker, whose calls are read
		}
		if c, ok := e.(*ast.CallExpr); ok && name(c.Fun) == "string" && name(c.Args[0]) == "Alert" {
			return // string(b.Alert): one of the constants
		}
		t.Errorf("%s: cannot tell which event this sends; use a string or an Alert constant", fset.Position(e.Pos()))
	}
	inspect(func(n ast.Node) {
		switch n := n.(type) {
		case *ast.ValueSpec:
			if name(n.Type) == "Alert" {
				for _, v := range n.Values {
					add(v)
				}
			}
		case *ast.CompositeLit:
			if name(n.Type) != "Event" {
				return
			}
			for _, el := range n.Elts {
				if kv, ok := el.(*ast.KeyValueExpr); ok && name(kv.Key) == "Event" {
					add(kv.Value)
				}
			}
		case *ast.CallExpr:
			if i, ok := makers[name(n.Fun)]; ok {
				add(n.Args[i])
			} else if name(n.Fun) == "Alert" && len(n.Args) == 1 {
				add(n.Args[0])
			}
		}
	})
	return sent
}

// Every event the server can send has its texts and a golden text.
func TestEveryEventHasTexts(t *testing.T) {
	sent := sentEvents(t)
	if len(sent) < 6 {
		t.Fatalf("found only the events %v", sent)
	}
	tested := map[string]bool{}
	for _, g := range golden() {
		tested[g.e.Event] = true
	}
	for event := range sent {
		if !tested[event] {
			t.Errorf("%s has no golden text", event)
		}
		for language, l := range catalogue {
			if l.events[event].head == "" {
				t.Errorf("%s has no text in %s", event, language)
			}
			if (l.events[event].message == nil) != (thai.events[event].message == nil) {
				t.Errorf("%s has a message in one language only", event)
			}
		}
	}
}

// An event that somehow has no texts still says what it is.
func TestEventWithoutTexts(t *testing.T) {
	for language := range catalogue {
		if got := Message(language, "container.restarted", Facts{}); got != "container.restarted" {
			t.Errorf("message in %s = %q", language, got)
		}
		if got := Text(Event{Event: "container.restarted", Language: language, Monitor: site}); !strings.HasPrefix(got, "[container.restarted] site\n") {
			t.Errorf("text in %s = %q", language, got)
		}
	}
}
