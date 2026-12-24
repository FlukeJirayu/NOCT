package api

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func ntfyInput(t *testing.T, fields map[string]any) NotificationInput {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"name": "n", "type": "ntfy", "ntfy": fields})
	var in NotificationInput
	if err := json.Unmarshal(b, &in); err != nil {
		t.Fatal(err)
	}
	return in
}

func TestNtfyConfig(t *testing.T) {
	const url = "https://ntfy.example.com"
	type m = map[string]any
	token := `{"serverUrl":"` + url + `","topic":"kept-topic","auth":"token","token":"kept-token","priority":2}`
	basic := `{"serverUrl":"` + url + `","topic":"kept-topic","auth":"basic","username":"u","password":"kept-pw","priority":2}`
	for name, tc := range map[string]struct {
		stored string
		in     m
		want   string // the stored config, or the fields with errors
	}{
		"minimal":        {"", m{"serverUrl": url + "/", "topic": "a_B-9", "auth": "none"}, `{"serverUrl":"` + url + `","topic":"a_B-9","auth":"none","priority":4}`},
		"LAN":            {"", m{"serverUrl": "http://192.168.1.5:8080", "topic": "t", "auth": "none", "priority": 1}, `{"serverUrl":"http://192.168.1.5:8080","topic":"t","auth":"none","priority":1}`},
		"no scheme":      {"", m{"serverUrl": "ntfy.example.com", "topic": "t", "auth": "none"}, "ntfy.serverUrl"},
		"ftp":            {"", m{"serverUrl": "ftp://ntfy.example.com", "topic": "t", "auth": "none"}, "ntfy.serverUrl"},
		"user in URL":    {"", m{"serverUrl": "https://u:p@ntfy.example.com", "topic": "t", "auth": "none"}, "ntfy.serverUrl"},
		"query":          {"", m{"serverUrl": url + "?auth=x", "topic": "t", "auth": "none"}, "ntfy.serverUrl"},
		"topic in URL":   {"", m{"serverUrl": url + "/mytopic", "topic": "t", "auth": "none"}, "ntfy.serverUrl"},
		"all empty":      {"", m{"serverUrl": "", "topic": "", "auth": "none"}, "ntfy.serverUrl ntfy.topic"},
		"bad topic":      {"", m{"serverUrl": url, "topic": "a/b", "auth": "none"}, "ntfy.topic"},
		"long topic":     {"", m{"serverUrl": url, "topic": strings.Repeat("a", 65), "auth": "none"}, "ntfy.topic"},
		"Thai topic":     {"", m{"serverUrl": url, "topic": "เว็บ", "auth": "none"}, "ntfy.topic"},
		"both, token":    {"", m{"serverUrl": url, "topic": "t", "auth": "token", "token": "tk", "username": "u", "password": "p"}, "ntfy.password"},
		"both, basic":    {"", m{"serverUrl": url, "topic": "t", "auth": "basic", "token": "tk", "username": "u", "password": "p"}, "ntfy.token"},
		"no token":       {"", m{"serverUrl": url, "topic": "t", "auth": "token"}, "ntfy.token"},
		"token newline":  {"", m{"serverUrl": url, "topic": "t", "auth": "token", "token": "a\r\nX: y"}, "ntfy.token"},
		"no user":        {"", m{"serverUrl": url, "topic": "t", "auth": "basic"}, "ntfy.username ntfy.password"},
		"keep token":     {token, m{"serverUrl": url + "/", "topic": "", "auth": "token", "token": "", "priority": 2}, token},
		"keep password":  {basic, m{"serverUrl": url, "topic": "", "auth": "basic", "username": "u", "password": "", "priority": 2}, basic},
		"drop token":     {token, m{"serverUrl": url, "topic": "", "auth": "none"}, `{"serverUrl":"` + url + `","topic":"kept-topic","auth":"none","priority":4}`},
		"token to basic": {token, m{"serverUrl": url, "topic": "", "auth": "basic", "username": "u", "password": "p"}, `{"serverUrl":"` + url + `","topic":"kept-topic","auth":"basic","username":"u","password":"p","priority":4}`},
		"basic to token": {basic, m{"serverUrl": url, "topic": "", "auth": "token"}, "ntfy.token"},
		// Kept secrets must not follow the channel to another server.
		"move token":    {token, m{"serverUrl": "https://other.example.com", "topic": "", "auth": "token"}, "ntfy.topic ntfy.token"},
		"move password": {basic, m{"serverUrl": "http://ntfy.example.com", "topic": "t", "auth": "basic", "username": "u"}, "ntfy.password"},
	} {
		got, errs := notificationConfig(ntfyInput(t, tc.in), tc.stored)
		if errs != nil {
			var fields []string
			for _, e := range errs {
				fields = append(fields, e.Field)
			}
			got = strings.Join(fields, " ")
		}
		if got != tc.want {
			t.Errorf("%s: %s\nwant %s", name, got, tc.want)
		}
	}
}

func TestNtfyServerURLMessages(t *testing.T) {
	for url, want := range map[string]string{
		"":                             "must be an http or https URL",
		"ntfy.example.com":             "must be an http or https URL",
		"http://:80":                   "host name",
		"https://":                     "host name",
		"https://u:p@ntfy.example.com": "user:password",
		"https://ntfy.example.com?x":   "query",
		"https://ntfy.example.com/#":   "fragment",
		"https://ntfy.example.com/t":   "path",
	} {
		_, errs := notificationConfig(ntfyInput(t, map[string]any{"serverUrl": url, "topic": "t", "auth": "none"}), "")
		if len(errs) != 1 || errs[0].Field != "ntfy.serverUrl" || !strings.Contains(errs[0].Message, want) {
			t.Errorf("%q: %v, want %q", url, errs, want)
		}
	}
}

func TestNtfyChannel(t *testing.T) {
	code, got := http.StatusOK, make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got <- r.Header.Get("Authorization") + " " + string(b)
		w.WriteHeader(code)
		_, _ = w.Write(b)
	}))
	defer srv.Close()
	c := loggedIn(t)
	var raw json.RawMessage
	body := map[string]any{"name": "มือถือ", "type": "ntfy", "ntfy": map[string]any{"serverUrl": srv.URL, "topic": secret, "auth": "token", "token": "tk_" + secret}}
	if res := c.do("POST", "/notifications", body, &raw); res.StatusCode != 201 || strings.Contains(string(raw), secret) || !strings.Contains(string(raw), `"ntfy":{"auth":"token","priority":4,"serverUrl":"`+srv.URL+`","username":null}`) {
		t.Fatalf("create = %d %s", res.StatusCode, raw)
	}
	var n Notification
	_ = json.Unmarshal(raw, &n)
	path := "/notifications/" + itoa(n.Id)
	if res := c.do("POST", path+"/test", nil, nil); res.StatusCode != 204 {
		t.Fatalf("test = %d", res.StatusCode)
	}
	if s := <-got; !strings.HasPrefix(s, "Bearer tk_"+secret+" ") || !strings.Contains(s, `"title":"มือถือ"`) {
		t.Errorf("sent %s", s)
	}
	code = http.StatusUnauthorized
	var p Problem
	if res := c.do("POST", path+"/test", nil, &p); res.StatusCode != 502 || val(p.Detail) != "authentication failed (401 Unauthorized)" {
		t.Errorf("rejected test = %d %q", res.StatusCode, val(p.Detail))
	}
	for _, priority := range []int{0, 6} {
		body["ntfy"].(map[string]any)["priority"] = priority
		if res := c.do("POST", "/notifications", body, nil); res.StatusCode != 422 {
			t.Errorf("priority %d = %d, want 422", priority, res.StatusCode)
		}
	}
}
