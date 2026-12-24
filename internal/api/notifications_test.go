package api

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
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

var discord = &fakeDiscord{bodies: make(chan string, 16)}

func resetDiscord(code int, reply string) {
	discord.code.Store(int32(code))
	discord.reply.Store(reply)
	for len(discord.bodies) > 0 {
		<-discord.bodies
	}
}

const hook = "https://discord.com/api/webhooks/123/secret-token"

func TestNotificationLifecycle(t *testing.T) {
	resetDiscord(204, "")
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

	resetDiscord(401, `{"message": "Invalid Webhook Token", "code": 50027}`)
	var p Problem
	if res := c.do("POST", "/notifications/"+id+"/test", nil, &p); res.StatusCode != 502 || p.Detail == nil || *p.Detail != "Unauthorized: Invalid Webhook Token" {
		t.Errorf("rejected test = %d %+v", res.StatusCode, p.Detail)
	}

	var list struct{ Items []Notification }
	c.do("GET", "/notifications", nil, &list)
	if len(list.Items) != 1 || list.Items[0].LastError != nil {
		t.Errorf("list = %+v (a test send must not touch lastError)", list.Items)
	}
	if res := c.do("DELETE", "/notifications/"+id, nil, nil); res.StatusCode != 204 {
		t.Errorf("delete = %d", res.StatusCode)
	}
	if res := c.do("DELETE", "/notifications/"+id, nil, nil); res.StatusCode != 404 {
		t.Errorf("second delete = %d, want 404", res.StatusCode)
	}
}

// TestAlertReachesChannel runs the whole pipe: check fails, the writer queues the alert with
// the status change, the worker sends it; then recovery sends up with the downtime.
func TestAlertReachesChannel(t *testing.T) {
	resetDiscord(204, "")
	c := loggedIn(t)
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
	tg.code.Store(200)
	select {
	case body = <-discord.bodies:
	case <-time.After(30 * time.Second):
		t.Fatal("no up alert")
	}
	if !strings.Contains(body, "[✅ Up] เว็บหลัก") || !strings.Contains(body, "ล่มไป ") {
		t.Errorf("up alert = %s", body)
	}
}

func TestChannelTypes(t *testing.T) {
	resetDiscord(200, "")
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
