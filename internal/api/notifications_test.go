package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/store"
)

// fakeDiscord stands in for discord.com: the webhook URL check only allows Discord hosts,
// so the provider is swapped at the transport instead. Local test servers stay reachable.
type fakeDiscord struct {
	code   atomic.Int32
	reply  atomic.Value // string body
	bodies chan string
}

func (f *fakeDiscord) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Hostname() == "127.0.0.1" {
		return http.DefaultTransport.RoundTrip(r)
	}
	b, _ := io.ReadAll(r.Body)
	select {
	case f.bodies <- string(b):
	default:
	}
	reply, _ := f.reply.Load().(string)
	code := int(f.code.Load())
	return &http.Response{StatusCode: code, Status: http.StatusText(code), Body: io.NopCloser(strings.NewReader(reply)), Header: http.Header{}, Request: r}, nil
}

// discords has the fake Discord of each test: tests run side by side, and each must see only
// what its own servers sent.
var discords sync.Map

// discordOf is the fake Discord of t, which answers 204 until reset says otherwise.
func discordOf(t *testing.T) *fakeDiscord {
	f := &fakeDiscord{bodies: make(chan string, 16)}
	f.code.Store(204)
	got, loaded := discords.LoadOrStore(t, f)
	if !loaded {
		t.Cleanup(func() { discords.Delete(t) })
	}
	return got.(*fakeDiscord)
}

func (f *fakeDiscord) reset(code int, reply string) {
	f.code.Store(int32(code))
	f.reply.Store(reply)
	for len(f.bodies) > 0 {
		<-f.bodies
	}
}

const hook = "https://discord.com/api/webhooks/123/secret-token"

func TestNotificationLifecycle(t *testing.T) {
	discord := discordOf(t)
	discord.reset(204, "")
	c := loggedIn(t)

	for _, tc := range []struct {
		body  map[string]any
		field string
	}{
		{map[string]any{"name": "x", "type": "discord", "discord": map[string]any{"webhookUrl": "https://example.com/api/webhooks/1/x"}}, "discord.webhookUrl"},
		{map[string]any{"name": "x", "type": "discord", "discord": map[string]any{"webhookUrl": "http://discord.com/api/webhooks/1/x"}}, "discord.webhookUrl"},
		{map[string]any{"name": "x", "type": "discord"}, "discord"},
		{map[string]any{"name": "x", "type": "line", "line": map[string]any{"channelAccessToken": "t", "to": "U1"}}, "type"},
		{map[string]any{"name": "x", "type": "telegram", "telegram": map[string]any{"botToken": "nope", "chatId": "1"}}, "telegram.botToken"},
		{map[string]any{"name": "x", "type": "webhook", "webhook": map[string]any{"url": "ftp://x"}}, "webhook.url"},
		{map[string]any{"name": "x", "type": "email", "email": map[string]any{"smtpHost": "mail.test", "smtpPort": 25, "security": "none", "from": "a@b.test", "to": []string{"x@y.test\r\nBcc: z@z.test"}}}, "email.to.0"},
		{map[string]any{"name": "x", "type": "email", "email": map[string]any{"smtpHost": "mail.test", "smtpPort": 25, "security": "none", "from": "x", "to": []string{"ops@"}}}, "email.from"},
		{map[string]any{"name": "x", "type": "email", "email": map[string]any{"smtpHost": "smtp://mail.test", "smtpPort": 25, "security": "none", "from": "a@b.test", "to": []string{"x@y.test"}}}, "email.smtpHost"},
	} {
		var p Problem
		if res := c.do("POST", "/notifications", tc.body, &p); res.StatusCode != 422 || p.Errors == nil || (*p.Errors)[0].Field != tc.field {
			t.Errorf("%v: got %d %+v, want 422 on %s", tc.body, res.StatusCode, p.Errors, tc.field)
		}
	}

	var raw json.RawMessage
	if res := c.do("POST", "/notifications", map[string]any{"name": "ทีม", "type": "discord", "isDefault": true, "discord": map[string]any{"webhookUrl": hook}}, &raw); res.StatusCode != 201 {
		t.Fatalf("create = %d %s", res.StatusCode, raw)
	}
	if strings.Contains(string(raw), "secret-token") || !strings.Contains(string(raw), `"discord":{}`) {
		t.Fatalf("response leaks or drops discord: %s", raw)
	}
	var n Notification
	_ = json.Unmarshal(raw, &n)
	id := itoa(n.Id)

	// "" keeps the stored webhook, so the test send below still reaches it.
	if res := c.do("PUT", "/notifications/"+id, map[string]any{"name": "ทีม 2", "type": "discord", "discord": map[string]any{"webhookUrl": ""}}, &n); res.StatusCode != 200 || n.Name != "ทีม 2" || n.IsDefault {
		t.Fatalf("update = %d %+v", res.StatusCode, n)
	}
	if res := c.do("PUT", "/notifications/"+id, map[string]any{"name": "x", "type": "webhook", "webhook": map[string]any{"url": "https://x"}}, nil); res.StatusCode != 422 {
		t.Errorf("type change = %d, want 422", res.StatusCode)
	}

	if res := c.do("POST", "/notifications/"+id+"/test", nil, nil); res.StatusCode != 204 {
		t.Fatalf("test = %d", res.StatusCode)
	}
	select {
	case body := <-discord.bodies:
		if !strings.Contains(body, "ทีม 2") || !strings.Contains(body, `"allowed_mentions":{"parse":[]}`) {
			t.Errorf("test message = %s", body)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no test message")
	}

	discord.reset(401, `{"message": "Invalid Webhook Token", "code": 50027}`)
	var p Problem
	if res := c.do("POST", "/notifications/"+id+"/test", nil, &p); res.StatusCode != 502 || p.Detail == nil || *p.Detail != "401 Unauthorized: Invalid Webhook Token" {
		t.Errorf("rejected test = %d %+v", res.StatusCode, p.Detail)
	}

	var list struct{ Items []Notification }
	c.do("GET", "/notifications", nil, &list)
	if len(list.Items) != 1 || list.Items[0].LastError != nil {
		t.Errorf("list = %+v (a failed test send must not set lastError)", list.Items)
	}
	if res := c.do("DELETE", "/notifications/"+id, nil, nil); res.StatusCode != 204 {
		t.Errorf("delete = %d", res.StatusCode)
	}
	if res := c.do("DELETE", "/notifications/"+id, nil, nil); res.StatusCode != 404 {
		t.Errorf("second delete = %d, want 404", res.StatusCode)
	}
}

// TestAlertReachesChannel runs the whole pipe: check fails, the writer queues the alert with
// the status change, the worker sends it; then recovery sends up with the downtime. A change of
// the language in between applies without a restart.
func TestAlertReachesChannel(t *testing.T) {
	discord := discordOf(t)
	discord.reset(204, "")
	c := loggedIn(t)
	c.do("PUT", "/settings", map[string]any{"alertLanguage": "th"}, nil)
	tg := newTarget(t)
	tg.code.Store(503)
	c.do("POST", "/notifications", map[string]any{"name": "ทีม", "type": "discord", "isDefault": true, "discord": map[string]any{"webhookUrl": hook}}, nil)
	var m Monitor
	c.do("POST", "/monitors", map[string]any{"name": "เว็บหลัก", "type": "http", "intervalSeconds": 20, "retryIntervalSeconds": 20, "timeoutSeconds": 5, "retries": 0, "http": map[string]any{"url": tg.URL}}, &m)
	if len(m.NotificationIds) != 1 {
		t.Fatalf("default channel not linked: %+v", m.NotificationIds)
	}

	var body string
	select {
	case body = <-discord.bodies:
	case <-time.After(5 * time.Second):
		t.Fatal("no down alert")
	}
	for _, want := range []string{"[🔴 Down] เว็บหลัก", "503", tg.URL, "เวลา ("} {
		if !strings.Contains(body, want) {
			t.Errorf("down alert missing %q: %s", want, body)
		}
	}

	// Recovery waits for the next check (20s, the minimum interval): pause/resume or an edit
	// would reset lastConfirmed, and null -> up sends nothing.
	c.do("PUT", "/settings", map[string]any{"alertLanguage": "en"}, nil)
	tg.code.Store(200)
	select {
	case body = <-discord.bodies:
	case <-time.After(30 * time.Second):
		t.Fatal("no up alert")
	}
	if !strings.Contains(body, "[✅ Up] เว็บหลัก") || !strings.Contains(body, "Was down for ") || !strings.Contains(body, "Time (") {
		t.Errorf("up alert = %s", body)
	}
}

// TestAlertDelivery covers the alerts field of the list and of one monitor.
func TestAlertDelivery(t *testing.T) {
	discord := discordOf(t)
	discord.reset(204, "")
	c := loggedIn(t)
	ctx := t.Context()
	channel := func(name string) int64 {
		var n Notification
		if res := c.do("POST", "/notifications", map[string]any{"name": name, "type": "discord", "discord": map[string]any{"webhookUrl": hook}}, &n); res.StatusCode != 201 {
			t.Fatalf("create channel = %d", res.StatusCode)
		}
		return n.Id
	}
	fail := func(id int64) {
		msg, at := "no route to host", time.Now().UnixMilli()
		if err := c.store().Tx(ctx, func(q *store.Queries) error {
			return q.SetNotificationError(ctx, store.SetNotificationErrorParams{Error: &msg, At: &at, ID: id})
		}); err != nil {
			t.Fatal(err)
		}
	}
	a, b := channel("a"), channel("b")
	tg := newTarget(t)
	monitor := func(name string, ids ...int64) int64 {
		var m Monitor
		if res := c.do("POST", "/monitors", map[string]any{"name": name, "type": "http", "retries": 0, "notificationIds": append([]int64{}, ids...), "http": map[string]any{"url": tg.URL}}, &m); res.StatusCode != 201 {
			t.Fatalf("create monitor = %d", res.StatusCode)
		}
		return m.Id
	}
	none, onlyA, both := monitor("none"), monitor("only a", a), monitor("both", a, b)
	expect := func(when string, want map[int64]AlertDelivery) {
		t.Helper()
		for _, m := range c.list() {
			if m.Alerts != want[m.Id] {
				t.Errorf("%s: list %q = %q, want %q", when, m.Name, m.Alerts, want[m.Id])
			}
			if one, _ := c.monitor(m.Id); one.Alerts != want[m.Id] {
				t.Errorf("%s: monitor %q = %q, want %q", when, m.Name, one.Alerts, want[m.Id])
			}
		}
	}

	expect("new", map[int64]AlertDelivery{none: "none", onlyA: "ok", both: "ok"})
	fail(a)
	expect("a fails", map[int64]AlertDelivery{none: "none", onlyA: "failing", both: "ok"})
	fail(b)
	expect("both fail", map[int64]AlertDelivery{none: "none", onlyA: "failing", both: "failing"})

	// A rejected test leaves the error; a delivered one clears it.
	discord.reset(401, "")
	if res := c.do("POST", "/notifications/"+itoa(b)+"/test", nil, nil); res.StatusCode != 502 {
		t.Fatalf("rejected test = %d", res.StatusCode)
	}
	expect("test of b rejected", map[int64]AlertDelivery{none: "none", onlyA: "failing", both: "failing"})
	discord.reset(204, "")
	if res := c.do("POST", "/notifications/"+itoa(b)+"/test", nil, nil); res.StatusCode != 204 {
		t.Fatalf("test = %d", res.StatusCode)
	}
	expect("test of b delivered", map[int64]AlertDelivery{none: "none", onlyA: "failing", both: "ok"})
	var chans struct{ Items []Notification }
	c.do("GET", "/notifications", nil, &chans)
	for _, n := range chans.Items {
		if n.Id == b && (n.LastError != nil || n.LastErrorAt != nil) {
			t.Errorf("lastError after a delivered test = %v at %v", n.LastError, n.LastErrorAt)
		}
	}
	fail(b)

	// A real alert that arrives through a clears its error.
	tg.code.Store(503)
	down := monitor("down", a)
	waitFor(t, "the error to clear", func() bool {
		m, _ := c.monitor(down)
		return m.Alerts == AlertDeliveryOk
	})
	expect("a delivered", map[int64]AlertDelivery{none: "none", onlyA: "ok", both: "ok", down: "ok"})

	// b still fails, so "both" is left with a failing channel only.
	if res := c.do("DELETE", "/notifications/"+itoa(a), nil, nil); res.StatusCode != 204 {
		t.Fatalf("delete = %d", res.StatusCode)
	}
	expect("a deleted", map[int64]AlertDelivery{none: "none", onlyA: "none", both: "failing", down: "none"})
}

// The channel state of the list comes from one query, however many monitors there are.
func TestAlertDeliveryManyMonitors(t *testing.T) {
	c := loggedIn(t)
	ctx := t.Context()
	const n = 200
	if err := c.store().Tx(ctx, func(q *store.Queries) error { // straight to the store: no checks run
		ch, err := q.CreateNotification(ctx, store.CreateNotificationParams{Name: "a", Type: "webhook", Config: "{}"})
		if err != nil {
			return err
		}
		for i := range n {
			m, err := q.CreateMonitor(ctx, store.CreateMonitorParams{Name: itoa(int64(i)), Type: "tcp", IntervalS: 60, TimeoutS: 5, Status: "up", Tags: "[]", Config: `{"host":"localhost","port":1}`})
			if err != nil {
				return err
			}
			if i%2 == 0 {
				if err := setNotifications(ctx, q, m.ID, []int64{ch.ID}); err != nil {
					return err
				}
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	db := &countingDB{DBTX: c.store().R}
	alerts, err := alertDelivery(ctx, store.New(db))
	if err != nil {
		t.Fatal(err)
	}
	got := map[AlertDelivery]int{}
	for _, m := range c.list() {
		if m.Alerts != alerts(m.Id) {
			t.Errorf("monitor %d: list %q, lookup %q", m.Id, m.Alerts, alerts(m.Id))
		}
		got[m.Alerts]++
	}
	if got[AlertDeliveryOk] != n/2 || got[AlertDeliveryNone] != n/2 {
		t.Errorf("states = %v, want %d ok and %d none", got, n/2, n/2)
	}
	if db.queries != 1 {
		t.Errorf("queries = %d, want 1", db.queries)
	}
}

type countingDB struct {
	store.DBTX
	queries int
}

func (d *countingDB) QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	d.queries++
	return d.DBTX.QueryContext(ctx, q, args...)
}

func TestChannelTypes(t *testing.T) {
	discord := discordOf(t)
	discord.reset(200, "")
	c := loggedIn(t)
	for _, tc := range []struct {
		body   map[string]any
		secret string
		update map[string]any // PUT with the secret blank
	}{
		{map[string]any{"name": "tg", "type": "telegram", "telegram": map[string]any{"botToken": "123:tok-SECRET", "chatId": "-100"}},
			"tok-SECRET", map[string]any{"name": "tg", "type": "telegram", "telegram": map[string]any{"botToken": "", "chatId": "-200"}}},
		{map[string]any{"name": "hook", "type": "webhook", "webhook": map[string]any{"url": "http://192.168.1.5:5678/hook", "secret": "hmac-SECRET"}},
			"hmac-SECRET", map[string]any{"name": "hook", "type": "webhook", "webhook": map[string]any{"url": "http://192.168.1.5:5678/hook2", "secret": ""}}},
		{map[string]any{"name": "mail", "type": "email", "email": map[string]any{"smtpHost": "smtp.example.test", "smtpPort": 587, "security": "starttls", "username": "u", "password": "pw-SECRET", "from": "mon@example.test", "to": []string{"ops@example.test"}}},
			"pw-SECRET", map[string]any{"name": "mail", "type": "email", "email": map[string]any{"smtpHost": "smtp.example.test", "smtpPort": 587, "security": "starttls", "username": "u", "password": "", "from": "mon@example.test", "to": []string{"ops@example.test", "dev@example.test"}}}},
	} {
		var raw json.RawMessage
		if res := c.do("POST", "/notifications", tc.body, &raw); res.StatusCode != 201 {
			t.Fatalf("%v = %d %s", tc.body, res.StatusCode, raw)
		}
		if strings.Contains(string(raw), tc.secret) {
			t.Errorf("create response leaks the secret: %s", raw)
		}
		var n Notification
		_ = json.Unmarshal(raw, &n)
		if res := c.do("PUT", "/notifications/"+itoa(n.Id), tc.update, &raw); res.StatusCode != 200 || strings.Contains(string(raw), tc.secret) {
			t.Errorf("update = %d %s", res.StatusCode, raw)
		}

		// A blank secret on PUT keeps the stored one (checked on the pure function, since
		// the stored config is not visible through the API).
		var in, up NotificationInput
		b, _ := json.Marshal(tc.body)
		_ = json.Unmarshal(b, &in)
		b, _ = json.Marshal(tc.update)
		_ = json.Unmarshal(b, &up)
		stored, errs := notificationConfig(in, "")
		kept, errs2 := notificationConfig(up, stored)
		if errs != nil || errs2 != nil || !strings.Contains(kept, tc.secret) {
			t.Errorf("kept config %s (%v %v), want the secret", kept, errs, errs2)
		}
	}

	// The stored SMTP password must not follow the channel to a new host.
	in := NotificationInput{Name: "m", Type: Email}
	b, _ := json.Marshal(map[string]any{"smtpHost": "smtp.example.test", "smtpPort": 587, "security": "starttls", "username": "u", "password": "pw", "from": "a@example.test", "to": []string{"b@example.test"}})
	_ = json.Unmarshal(b, &in.Email)
	stored, _ := notificationConfig(in, "")
	in.Email.SmtpHost, in.Email.Password = "evil.example.test", nil
	if _, errs := notificationConfig(in, stored); len(errs) != 1 || errs[0].Field != "email.password" {
		t.Errorf("moved host with kept password: errs %v, want email.password", errs)
	}
}
