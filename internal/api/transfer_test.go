package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// everyMonitor has one monitor of each type with every field set to something other than its
// default, so that a field the file loses shows up as a difference.
func everyMonitor() []MonitorInput {
	base := func(name string, typ MonitorType) MonitorInput {
		return MonitorInput{Name: name, Type: typ, IntervalSeconds: new(3600), RetryIntervalSeconds: new(1800), TimeoutSeconds: new(7),
			Retries: new(9), ResendEveryChecks: new(5), UpsideDown: new(true), Tags: &[]string{"prod", "ก"}, NotificationIds: &[]int64{1, 3}}
	}
	list := []MonitorInput{base("web", Http), base("tcp", Tcp), base("ping", Ping), base("dns", Dns), base("cron", Push), base("docker", Docker), base("memory", Memory), base("gpu", Metric), base("disk", Disk)}
	list[0].Http = &HttpConfig{Url: "http://u:" + secret + "@127.0.0.1:1/health/live?k=" + secret + "#" + secret, Method: new(HttpConfigMethod("POST")), Body: new(secret),
		Headers: &map[string]string{"X-Key": secret, "X.Dotted.Key": secret}, AcceptedStatusCodes: &[]string{"200", "401-403"}, MaxRedirects: new(3),
		Keyword: new("fine"), InvertKeyword: new(true), IgnoreTls: new(true), CertExpiryAlert: new(false), DomainExpiryAlert: new(true)}
	*list[0].UpsideDown = false
	list[1].Tcp = &TcpConfig{Host: "127.0.0.1", Port: 1}
	list[2].Ping = &PingConfig{Host: "127.0.0.1", Packets: new(1)}
	list[3].Dns = &DnsConfig{Host: "example.com", RecordType: "MX", Resolver: new("127.0.0.1:1"), ExpectedValue: new("mail")}
	list[4].Push = &PushConfig{}
	list[5].Docker = &DockerConfig{Containers: []string{"web", "api"}}
	list[6].Memory = &MemoryConfig{Containers: &[]string{"web"}, Threshold: 512, Unit: new(MemoryConfigUnit("mb"))}
	list[7].Metric = &MetricConfig{Url: "http://127.0.0.1:1/metrics", Metric: "temp", Labels: &map[string]string{"gpu": "0"}, Aggregate: new(MetricConfigAggregate("sum")), Op: "lt", Threshold: 0.1}
	list[8].Disk = &DiskConfig{Path: new("/tmp"), Threshold: 77}
	return list
}

// everyChannel is everyMonitor for channels. Line cannot be created yet, and ntfy needs two:
// it has either a token or a password.
func everyChannel(t *testing.T) []NotificationInput {
	t.Helper()
	var list []NotificationInput
	err := json.Unmarshal([]byte(strings.ReplaceAll(`[
		{"name":"ops","type":"webhook","isDefault":true,"webhook":{"url":"http://127.0.0.1:1/SECRET?k=SECRET","secret":"SECRET"}},
		{"name":"ops","type":"telegram","isDefault":true,"telegram":{"botToken":"1:SECRET","chatId":"-100"}},
		{"name":"chat","type":"discord","isDefault":true,"discord":{"webhookUrl":"https://discord.com/api/webhooks/1/SECRET"}},
		{"name":"mail","type":"email","isDefault":true,"email":{"smtpHost":"127.0.0.1","smtpPort":1,"security":"none","username":"u","password":"SECRET","from":"a@example.com","to":["b@example.com","c@example.com"]}},
		{"name":"phone","type":"ntfy","isDefault":true,"ntfy":{"serverUrl":"http://127.0.0.1:1","topic":"SECRET","auth":"token","token":"SECRET","priority":5}},
		{"name":"tablet","type":"ntfy","isDefault":true,"ntfy":{"serverUrl":"http://127.0.0.1:1","topic":"SECRET","auth":"basic","username":"u","password":"SECRET","priority":2}}
	]`, "SECRET", secret)), &list)
	if err != nil {
		t.Fatal(err)
	}
	return list
}

// unset lists the fields of v that are zero, below pointers and structs.
func unset(v reflect.Value, path string) (paths []string) {
	for v.Kind() == reflect.Pointer && !v.IsNil() && v.Elem().Kind() == reflect.Struct {
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		if v.Kind() == reflect.Pointer && !v.IsNil() {
			return nil // a set pointer is a choice, even to false
		}
		if v.IsZero() {
			return []string{path}
		}
		return nil
	}
	for i := range v.NumField() {
		paths = append(paths, unset(v.Field(i), path+"."+v.Type().Field(i).Name)...)
	}
	return paths
}

// A field added to MonitorInput or NotificationInput fails here until the seeds above set it;
// TestExportImportEverything then proves that the file carries it.
func TestSeedsSetEveryField(t *testing.T) {
	configs := []string{"Http", "Tcp", "Ping", "Dns", "Push", "Docker", "Memory", "Metric", "Disk", "Discord", "Telegram", "Email", "Webhook", "Ntfy", "Line"}
	seeds, zero := map[string]int{}, map[[2]string]int{} // per type, and per type and field
	check := func(typ string, v any) {
		seeds[typ]++
		for _, path := range unset(reflect.ValueOf(v), "") {
			field := strings.TrimPrefix(path, ".")
			other := slices.Contains(configs, field) && !strings.EqualFold(field, typ)
			if !other && field != "Push.Token" && field != "Push.Url" { // read-only
				zero[[2]string{typ, field}]++
			}
		}
	}
	for _, m := range everyMonitor() {
		check(string(m.Type), m)
	}
	for _, n := range everyChannel(t) {
		check(string(n.Type), n)
	}
	for k, n := range zero {
		if n == seeds[k[0]] {
			t.Errorf("no %s seed sets %s", k[0], k[1])
		}
	}
	spec, err := GetSwagger()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"MonitorType", "NotificationType"} {
		for _, typ := range spec.Components.Schemas[name].Value.Enum {
			if seeds[typ.(string)] == 0 && typ != "line" {
				t.Errorf("no seed for type %s", typ)
			}
		}
	}
}

func dockerClient(t *testing.T) *client {
	t.Helper()
	c := newClient(t, newTestServerDocker(t, "", false, fakeDocker(t)))
	c.do("POST", "/auth/setup", admin, nil)
	return c
}

// seedEverything also pauses the tcp monitor.
func seedEverything(t *testing.T, c *client) {
	t.Helper()
	for _, n := range everyChannel(t) {
		if res := c.do("POST", "/notifications", n, nil); res.StatusCode != 201 {
			t.Fatalf("create channel %s = %d", n.Type, res.StatusCode)
		}
	}
	for _, m := range everyMonitor() {
		var p any
		if res := c.do("POST", "/monitors", m, &p); res.StatusCode != 201 {
			t.Fatalf("create monitor %s = %d %v", m.Type, res.StatusCode, p)
		}
	}
	c.do("POST", "/monitors/2/pause", nil, nil)
}

func (c *client) export(query string) Configuration {
	c.t.Helper()
	var f Configuration
	res := c.do("GET", "/export"+query, nil, &f)
	if res.StatusCode != 200 || res.Header.Get("Cache-Control") != "no-store" || !regexp.MustCompile(`^attachment; filename="noct-export-\d{4}-\d\d-\d\d\.json"$`).MatchString(res.Header.Get("Content-Disposition")) {
		c.t.Fatalf("export = %d %v", res.StatusCode, res.Header)
	}
	return f
}

func (c *client) importFile(query string, f any) ImportResult {
	c.t.Helper()
	var r struct {
		ImportResult
		Problem
	}
	if res := c.do("POST", "/import"+query, f, &r); res.StatusCode != 200 {
		c.t.Fatalf("import = %d %+v", res.StatusCode, r.Problem)
	}
	return r.ImportResult
}

// settings is what the API says about every monitor and channel, by name and type, without
// what belongs to one machine. Links are the names of the channels.
func (c *client) settings() map[string]tree {
	c.t.Helper()
	out := map[string]tree{}
	var channels struct{ Items []tree }
	c.do("GET", "/notifications", nil, &channels)
	names := map[any]string{}
	for _, n := range channels.Items {
		key := fmt.Sprint(n["type"], "/", n["name"])
		names[n["id"]] = key
		for _, k := range []string{"id", "createdAt", "lastErrorAt"} {
			delete(n, k)
		}
		out["channel "+key] = n
	}
	for _, s := range c.list() {
		var m tree
		c.do("GET", "/monitors/"+itoa(s.Id), nil, &m)
		links := []string{}
		for _, id := range m["notificationIds"].([]any) {
			links = append(links, names[id])
		}
		slices.Sort(links)
		m["links"], m["paused"] = links, m["status"] == "paused"
		if p, ok := m["push"].(tree); ok {
			delete(p, "url")
		}
		for _, k := range []string{"id", "createdAt", "updatedAt", "status", "notificationIds"} {
			delete(m, k)
		}
		out["monitor "+s.Name] = m
	}
	return out
}

// config is every row that an import can change, as text.
func (c *client) config() string {
	c.t.Helper()
	var b strings.Builder
	for _, q := range []string{
		"SELECT id||name||type||interval_s||config||tags||coalesce(push_token,'')||(status='paused')||updated_at FROM monitors ORDER BY id",
		"SELECT id||name||type||is_default||config||coalesce(last_error,'') FROM notifications ORDER BY id",
		"SELECT monitor_id||'-'||notification_id FROM monitor_notifications ORDER BY 1",
	} {
		rows, err := c.store().R.Query(q)
		if err != nil {
			c.t.Fatal(err)
		}
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				c.t.Fatal(err)
			}
			b.WriteString(s + "\n")
		}
		if err := rows.Err(); err != nil {
			c.t.Fatal(err)
		}
		_ = rows.Close()
	}
	return b.String()
}

func sameSettings(t *testing.T, want, got map[string]tree) {
	t.Helper()
	if len(want) != len(got) {
		t.Errorf("%d items, want %d", len(got), len(want))
	}
	for name, w := range want {
		for _, k := range slices.Sorted(maps.Keys(w)) {
			if !reflect.DeepEqual(w[k], got[name][k]) {
				t.Errorf("%s: %s = %v, want %v", name, k, got[name][k], w[k])
			}
		}
	}
}

func TestExportImportEverything(t *testing.T) {
	a := dockerClient(t)
	seedEverything(t, a)

	t.Run("with secrets", func(t *testing.T) {
		b := dockerClient(t)
		file := a.export("?secrets=true")
		r := b.importFile("", file)
		if r.Created != (ImportCount{9, 6}) || len(r.Failed)+len(r.Skipped)+len(r.NeedsSecrets)+len(r.Unlinked) != 0 {
			t.Fatalf("import = %+v", r)
		}
		sameSettings(t, a.settings(), b.settings())
		again := b.export("?secrets=true") // also compares the secrets that no other GET shows
		again.Noct = file.Noct
		if !reflect.DeepEqual(file, again) {
			t.Errorf("export of B = %+v\nwant %+v", again, file)
		}
	})

	t.Run("without secrets", func(t *testing.T) {
		b := dockerClient(t)
		file := a.export("")
		dry := b.importFile("?dryRun=true", file)
		if got := b.config(); got != "" {
			t.Fatalf("a dry run wrote %s", got)
		}
		r := b.importFile("", file)
		if r.Created != (ImportCount{8, 6}) || len(r.Failed) != 1 || len(r.Skipped)+len(r.Unlinked) != 0 {
			t.Fatalf("import = %+v", r)
		}
		// The one with a header, a body and a cut URL: it could only run with something else.
		var lost []string
		for _, e := range r.Failed[0].Errors {
			lost = append(lost, e.Field)
		}
		if f := r.Failed[0]; f.Name != "web" || f.Reason != ImportFailureReasonNeedsSecrets ||
			!slices.Equal(lost, []string{"http.body", "http.headers.X-Key", "http.headers.X.Dotted.Key", "http.url.fragment", "http.url.query", "http.url.userinfo"}) {
			t.Errorf("failed = %+v", f)
		}
		needs := map[string][]string{}
		for i, n := range r.NeedsSecrets {
			needs[fmt.Sprint(n.Name, i)] = n.Fields
			if n.Id == nil || dry.NeedsSecrets[i].Id != nil {
				t.Errorf("ids = %v, dry run %v", n.Id, dry.NeedsSecrets[i].Id)
			}
			r.NeedsSecrets[i].Id = nil
		}
		if want := map[string][]string{
			"ops0": {"webhook.secret", "webhook.url"}, "ops1": {"telegram.botToken"}, "chat2": {"discord.webhookUrl"}, "mail3": {"email.password"},
			"phone4": {"ntfy.token", "ntfy.topic"}, "tablet5": {"ntfy.password", "ntfy.topic"}, "cron6": {"pushToken"},
		}; !reflect.DeepEqual(needs, want) {
			t.Errorf("needsSecrets = %v, want %v", needs, want)
		}
		r.DryRun = true
		if !reflect.DeepEqual(dry, r) {
			t.Errorf("dry run = %+v, import = %+v", dry, r)
		}

		// Everything but the secrets matches.
		want, got := a.settings(), b.settings()
		delete(want, "monitor web")
		want["channel webhook/ops"]["webhook"] = tree{"url": ""}
		token := got["monitor cron"]["push"].(tree)["token"].(string)
		if token == want["monitor cron"]["push"].(tree)["token"] || len(token) != 32 {
			t.Errorf("push token = %s, want a new one", token)
		}
		delete(want["monitor cron"], "push")
		for name := range want {
			if strings.HasPrefix(name, "channel ") {
				if e, _ := got[name]["lastError"].(string); !strings.Contains(e, "secret is missing") {
					t.Errorf("%s: lastError = %q", name, e)
				}
				delete(want[name], "lastError")
			}
			delete(want[name], "alerts") // failing, because of lastError
		}
		sameSettings(t, want, got)

		for _, id := range []int64{1, 2, 3, 4, 5, 6} { // nothing is sent without the secret
			var p Problem
			if res := b.do("POST", "/notifications/"+itoa(id)+"/test", nil, &p); res.StatusCode != 502 || p.Detail == nil || !strings.Contains(*p.Detail, "secret is missing") {
				t.Errorf("test of channel %d without its secret = %d %+v", id, res.StatusCode, p)
			}
		}

		before := b.config()
		r = b.importFile("", file)
		if len(r.Skipped) != 14 || r.Created != (ImportCount{}) || len(r.Failed) != 1 || len(r.NeedsSecrets) != 0 {
			t.Errorf("second import = %+v", r)
		}
		if after := b.config(); after != before {
			t.Errorf("a second import changed\n%s\nto\n%s", before, after)
		}
	})
}

// One bad item does not stop the others, and a name that is not unique is never guessed.
func TestImportItemFailures(t *testing.T) {
	c := loggedIn(t)
	c.webhook("default") // must not be attached to an imported monitor
	c.pushMonitor("twice here")
	c.pushMonitor("twice here")
	var owner Monitor
	c.do("GET", "/monitors/1", nil, &owner)
	tcp := func(name string, more tree) tree {
		m := tree{"name": name, "type": "tcp", "tcp": tree{"host": "127.0.0.1", "port": 1}}
		maps.Copy(m, more)
		return m
	}
	push := func(name, token string) tree {
		return tree{"name": name, "type": "push", "push": tree{}, "pushToken": token}
	}
	free := strings.Repeat("a", 32)
	file := tree{"noct": tree{"format": 1}, "somethingNew": true, "notifications": []tree{
		{"name": "bad", "type": "webhook", "webhook": tree{"url": "ftp://example.com"}},
		{"name": "no token", "type": "telegram", "telegram": tree{"botToken": "", "chatId": "1"}},
		// "secrets" must not switch off any other check.
		{"name": "no config", "type": "webhook", "secrets": []string{"webhook", "type"}},
		{"name": "no chat", "type": "telegram", "telegram": tree{"botToken": "", "chatId": ""}, "secrets": []string{"telegram.botToken", "telegram.chatId"}},
		{"name": "no host", "type": "email", "email": tree{"smtpHost": "", "smtpPort": 1, "security": "none", "from": "", "to": []string{"b@example.com"}}, "secrets": []string{"email.smtpHost", "email.from"}},
		{"name": "no server", "type": "ntfy", "ntfy": tree{"serverUrl": "", "topic": "", "auth": "basic"}, "secrets": []string{"ntfy.serverUrl", "ntfy.topic", "ntfy.username", "ntfy.password"}},
		{"name": "user, no login", "type": "ntfy", "ntfy": tree{"serverUrl": "http://127.0.0.1:1", "topic": "t", "auth": "none", "username": "u"}, "secrets": []string{"ntfy.password"}},
		{"name": "other type", "type": "ntfy", "ntfy": tree{"serverUrl": "http://127.0.0.1:1", "topic": "", "auth": "none"}, "secrets": []string{"webhook.url", "ntfy"}},
	}, "monitors": []tree{
		tcp("defaults", tree{"notificationIds": []int64{1}, "unknown": 1}), tcp("twice", nil), tcp("twice", nil), tcp("twice", nil), tcp("twice here", nil),
		tcp("bad host", tree{"tcp": tree{"host": "http://x", "port": 1}}),
		tcp("too slow", tree{"intervalSeconds": 20, "timeoutSeconds": 20}),
		{"name": "no docker", "type": "docker", "docker": tree{"containers": []string{"web"}}},
		push("taken", *owner.Push.Token), push("first", free), push("second", free),
		tcp("links", tree{"channels": []tree{{"type": "webhook", "name": "bad"}, {"type": "webhook", "name": "gone"}, {"type": "webhook", "name": "default"}, {"type": "webhook", "name": "default"}}}),
	}}
	dry, r := c.importFile("?dryRun=true", file), c.importFile("", file)
	r.DryRun = true
	if !reflect.DeepEqual(dry, r) {
		t.Errorf("dry run = %+v, import = %+v", dry, r)
	}
	var failed []string
	for _, f := range r.Failed {
		s := fmt.Sprint(f.Name, ": ", f.Reason)
		for _, e := range f.Errors {
			s += " " + e.Field
		}
		failed = append(failed, s)
	}
	if want := []string{"bad: invalid webhook.url", "no token: invalid telegram.botToken", "no config: invalid webhook", "no chat: invalid telegram.chatId", "no host: invalid email.smtpHost email.from", "no server: invalid ntfy.serverUrl ntfy.username", "user, no login: invalid ntfy.password", "other type: invalid ntfy.topic", "twice: duplicate_in_file", "twice here: duplicate_here", "bad host: invalid tcp.host",
		"too slow: invalid timeoutSeconds", "no docker: invalid docker.containers", "taken: push_token_in_use", "second: push_token_in_use"}; !slices.Equal(failed, want) {
		t.Errorf("failed = %q\nwant %q", failed, want)
	}
	if r.Created.Monitors != 3 || len(r.Unlinked) != 2 || r.Unlinked[1].Channel.Name != "gone" || r.Unlinked[0].Monitor != "links" {
		t.Errorf("import = %+v", r)
	}
	s := c.settings()
	m := s["monitor defaults"]
	if m["intervalSeconds"] != 60. || m["timeoutSeconds"] != 10. || m["retries"] != 1. || m["retryIntervalSeconds"] != nil || len(m["links"].([]string)) != 0 {
		t.Errorf("defaults = %v", m)
	}
	if l := s["monitor links"]["links"].([]string); !slices.Equal(l, []string{"webhook/default"}) {
		t.Errorf("links = %v", l)
	}
	if got := s["monitor first"]["push"].(tree)["token"]; got != free {
		t.Errorf("push token = %v, want the one in the file", got)
	}
	// They run without a restart, spread over their interval, and only those that are not paused.
	monitors := []tree{tcp("still", tree{"paused": true, "retries": 0})}
	for i := range 20 {
		monitors = append(monitors, tcp(fmt.Sprint("runs", i), tree{"retries": 0, "intervalSeconds": 20, "timeoutSeconds": 1}))
	}
	c.importFile("", tree{"noct": tree{"format": 1}, "notifications": []tree{}, "monitors": monitors})
	deadline := time.Now().Add(15 * time.Second)
	for {
		status := map[MonitorStatus]int{}
		for _, m := range c.list() {
			if strings.HasPrefix(m.Name, "runs") {
				status[m.Status]++
			}
			if m.Name == "still" && m.Status != Paused {
				t.Fatalf("still = %s, want paused", m.Status)
			}
		}
		if status[Down] > 0 {
			if status[Pending] == 0 {
				t.Error("all were checked at the same time")
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("statuses = %v, want one down after a first check", status)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// A default export must not tell anyone a secret. Only a session and a key with full access see
// the path of a monitor's URL.
func TestExportHidesSecrets(t *testing.T) {
	const path = "path-marker"
	c := loggedIn(t)
	push := seedSecrets(t, c)
	markers := map[string]string{}
	for _, k := range []string{"user", "password", "query", "fragment", "header", "body"} {
		markers[k] = k + "-marker"
	}
	url := "http://" + markers["user"] + ":" + markers["password"] + "@127.0.0.1:1/" + path + "?k=" + markers["query"] + "#" + markers["fragment"]
	for _, m := range []tree{
		{"name": "every part", "type": "http", "http": tree{"url": url, "method": "POST", "body": markers["body"], "headers": tree{"X-Name": markers["header"]}}},
		{"name": "every metric part", "type": "metric", "metric": tree{"url": url, "metric": "temp", "op": "gt", "threshold": 1}},
	} {
		if res := c.do("POST", "/monitors", m, nil); res.StatusCode != 201 {
			t.Fatalf("create %s = %d", m["name"], res.StatusCode)
		}
	}
	markers["push token"] = push

	full, read := newKey(t, c, map[string]any{"name": "full"}).Token, newKey(t, c, map[string]any{"name": "ro", "scope": "read"}).Token
	for _, q := range []string{"", "?secrets=false"} {
		// secret is also in the path of URLs, so only the read-only key may never see it.
		got, strict := withKey(t, c, "GET", "/api/v1/export"+q, read)
		if got != 200 || strings.Contains(strict, secret) || strings.Contains(strict, path) || strings.Contains(strict, ".url.") {
			t.Errorf("export%s with a read-only key = %d %s", q, got, strict)
		}
		got, body := withKey(t, c, "GET", "/api/v1/export"+q, full)
		if got != 200 || strings.Count(body, "http://127.0.0.1:1/"+path+`"`) != 2 || !strings.Contains(body, `"X-Name":""`) {
			t.Errorf("export%s with a full-access key = %d %s", q, got, body)
		}
		session, err := json.Marshal(c.export(q))
		if err != nil || !strings.Contains(string(session), path) {
			t.Errorf("export%s with a session = %s, %v", q, session, err)
		}
		for name, marker := range markers {
			for who, answer := range map[string]string{"read-only key": strict, "full-access key": body, "session": string(session)} {
				if strings.Contains(answer, marker) || strings.Contains(answer, masked) {
					t.Errorf("export%s with a %s shows the %s: %s", q, who, name, answer)
				}
			}
		}
		// What is left of secret is the path of its two monitor URLs. No channel shows it.
		if strings.Count(body, secret) != 2 || strings.Count(body, "http://127.0.0.1:1/"+secret+`"`) != 2 {
			t.Errorf("export%s = %s", q, body)
		}
	}
	for _, q := range []string{"true", "1", "T"} {
		if got, body := withKey(t, c, "GET", "/api/v1/export?secrets="+q, read); got != 403 || !strings.Contains(body, readOnlyKey) || strings.Contains(body, secret) {
			t.Errorf("secrets=%s with a read-only key = %d %s, want 403", q, got, body)
		}
	}
	got, body := withKey(t, c, "GET", "/api/v1/export?secrets=true", full)
	if got != 200 || strings.Count(body, secret) < 15 {
		t.Errorf("secrets=true with a full-access key = %d %s", got, body)
	}
	for name, marker := range markers {
		if !strings.Contains(body, marker) {
			t.Errorf("secrets=true does not have the %s", name)
		}
	}
	f := c.export("")
	if m := f.Monitors[3]; !slices.Equal(*m.Secrets, []string{"http.url"}) || m.Http.Url != "http://127.0.0.1:1" {
		t.Errorf("monitor of a push URL = %+v", m)
	}
	if want := []string{"metric.url.fragment", "metric.url.query", "metric.url.userinfo"}; !slices.Equal(*f.Monitors[5].Secrets, want) {
		t.Errorf("secrets = %v, want %v", *f.Monitors[5].Secrets, want)
	}
}

func TestCutURL(t *testing.T) {
	for raw, want := range map[string]struct {
		url string
		cut []string
	}{
		"https://example.com":                      {"https://example.com", nil},
		"https://example.com:8443/a%2Fb/?":         {"https://example.com:8443/a%2Fb/?", nil},
		"https://token@example.com/a%2Fb":          {"https://example.com/a%2Fb", []string{"u.userinfo"}},
		"http://[::1]:80/?a=1":                     {"http://[::1]:80/", []string{"u.query"}},
		"https://example.com/#x%2Fy":               {"https://example.com/", []string{"u.fragment"}},
		"https://example.com/noct/api/v1/push/abc": {"https://example.com", []string{"u"}},
		"https://example.com/api/v1/%70ush/abc":    {"https://example.com", []string{"u"}},
		"https://example.com/%zz":                  {"", []string{"u"}},
		// Not a token path.
		"https://example.com/api/v1/push":            {"https://example.com/api/v1/push", nil},
		"https://example.com/api/webhooks/list":      {"https://example.com/api/webhooks/list", nil},
		"https://example.com/robots.txt":             {"https://example.com/robots.txt", nil},
		"https://example.com/services/a/b":           {"https://example.com/services/a/b", nil},
		"https://example.com/API/v1/monitors/a/push": {"https://example.com/API/v1/monitors/a/push", nil},
	} {
		if got, cut := cutURL("u", raw); got != want.url || !slices.Equal(cut, want.cut) {
			t.Errorf("cutURL(%s) = %s %v, want %s %v", raw, got, cut, want.url, want.cut)
		}
	}
}

// The token of a push URL must not get out in any form that a server or proxy still accepts, nor
// may that of the other services in tokenPaths.
func TestCutTokenPaths(t *testing.T) {
	for _, raw := range []string{
		"http://h/api/v1/push/tok", "http://h/api/v1/push/tok/", "http://h/noct/api/v1/push/tok", "http://h/noct/api/v1//push/tok", "http://h//api///v1/push//tok",
		"http://h/api/v1/./push/tok", "http://h/api/v1/x/../push/tok", "http://h/api/v1/push/./tok", "http://h/api/v1/push/x/../tok",
		"http://h/api/v1/%2e/push/tok", "http://h/api/v1/x/%2E%2e/push/tok", "http://h/api/v1/%252e/push/tok", "http://h/api/v1%2Fpush%2Ftok", "http://h/api/v1/%70%75sh/tok",
		"http://h/API/V1/Push/tok", `http://h/api\v1\push\tok`, "http://h/api/v1/push/tok/../../../x", "http://h/../api/v1/push/tok",
		"http://h/api/push/tok", "http://h/api/push/tok?status=up",
		"https://api.telegram.org/bot123:tok/getMe", "https://api.telegram.org/bot123%3Atok/getMe", "http://h/proxy//bot123:tok",
		"https://hooks.slack.com/services/T0/B0/tok", "https://HOOKS.slack.com:443//services/T0/B0/tok",
		"https://discord.com/api/webhooks/1/tok", "https://discord.com/api/v10/webhooks/1/tok/slack",
	} {
		got, cut := cutURL("u", raw)
		if strings.Contains(got, "tok") || got != maskURL(raw) || !slices.Equal(cut, []string{"u"}) {
			t.Errorf("cutURL(%s) = %s %v, want only the host", raw, got, cut)
		}
	}
}

// A file from a read-only key has only hosts, so its monitors wait for their URL. A part that
// someone wrote back into the file is no longer missing.
func TestImportURLParts(t *testing.T) {
	c := loggedIn(t)
	item := func(name, url string, secrets ...string) tree {
		return tree{"name": name, "type": "http", "http": tree{"url": url}, "secrets": secrets}
	}
	r := c.importFile("", tree{"noct": tree{"format": 1}, "notifications": []tree{}, "monitors": []tree{
		item("host only", "http://127.0.0.1:1", "http.url"),
		item("url entered", "http://127.0.0.1:1/health", "http.url"),
		item("one part entered", "http://127.0.0.1:1/health?k=1", "http.url.query", "http.url.userinfo"),
		item("all parts entered", "http://u:p@127.0.0.1:1/health?k=1#x", "http.url.query", "http.url.userinfo", "http.url.fragment"),
	}})
	var got []string
	for _, f := range r.Failed {
		got = append(got, fmt.Sprint(f.Name, " ", f.Reason, " ", f.Errors))
	}
	if want := []string{"host only needs_secrets [{http.url not in the file}]", "one part entered needs_secrets [{http.url.userinfo not in the file}]"}; r.Created.Monitors != 2 || !slices.Equal(got, want) {
		t.Errorf("import = %+v, want %v", r, want)
	}
}

// An empty body or header has nothing to enter again.
func TestExportEmptyValues(t *testing.T) {
	a, b := loggedIn(t), loggedIn(t)
	a.do("POST", "/monitors", tree{"name": "web", "type": "http", "http": tree{"url": "http://127.0.0.1:1/x", "method": "POST", "body": "", "headers": tree{"X-Empty": ""}}}, nil)
	f := a.export("")
	if len(f.Monitors) != 1 || len(*f.Monitors[0].Secrets) != 0 {
		t.Fatalf("export = %+v", f)
	}
	if r := b.importFile("", f); r.Created.Monitors != 1 || len(r.Failed) != 0 {
		t.Errorf("import = %+v", r)
	}
	sameSettings(t, a.settings(), b.settings())
}

// Go reads a field name in any case, so the schema must also hold for what was read.
func TestImportFieldNameCase(t *testing.T) {
	c := loggedIn(t)
	push := `{"name":"a","type":"push","push":{}}`
	for name, body := range map[string]string{
		"weak push token": `{"noct":{"format":1},"notifications":[],"monitors":[{"name":"a","type":"push","push":{},"pushtoken":"a"}]}`,
		"1500 monitors":   `{"noct":{"format":1},"notifications":[],"monitors":[],"MONITORS":[` + strings.Repeat(push+",", 1499) + push + `]}`,
		"format 2":        `{"noct":{"format":1,"FORMAT":2},"notifications":[],"monitors":[]}`,
		"short interval":  `{"noct":{"format":1},"notifications":[],"monitors":[{"name":"a","type":"push","push":{},"intervalseconds":1}]}`,
		"21 tags":         `{"noct":{"format":1},"notifications":[],"monitors":[{"name":"a","type":"push","push":{},"Tags":["a"` + strings.Repeat(`,"a"`, 20) + `]}]}`,
	} {
		var p Problem
		if res := c.do("POST", "/import", json.RawMessage(body), &p); res.StatusCode != 422 {
			t.Errorf("%s = %d %+v, want 422", name, res.StatusCode, p)
		}
	}
	if got := c.config(); got != "" {
		t.Errorf("a refused file wrote %s", got)
	}
	ok := `{"noct":{"format":1},"notifications":[],"monitors":[{"name":"a","type":"push","push":{},"pushToken":"` + strings.Repeat("a", 32) + `"}]}`
	if r := c.importFile("", json.RawMessage(ok)); r.Created.Monitors != 1 {
		t.Errorf("import = %+v", r)
	}
}

// Another site can make a browser open a URL with the cookie, but not send the header.
func TestExportSecretsNeedsHeader(t *testing.T) {
	c := loggedIn(t)
	key := newKey(t, c, map[string]any{"name": "full"}).Token
	get := func(q, header string) int {
		req, _ := http.NewRequest("GET", c.srv.URL+"/api/v1/export"+q, nil)
		if header != "" {
			req.Header.Set("X-Requested-With", header)
		}
		res, err := c.c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		return res.StatusCode
	}
	for _, tc := range []struct {
		query, header string
		want          int
	}{
		{"?secrets=true", "", 403}, {"?secrets=true", "XMLHttpRequest", 403}, {"?secrets=1", "", 403}, {"?secrets=T", "", 403}, {"?secrets=false&secrets=true", "", 403},
		{"?secrets=true", "fetch", 200}, {"?secrets=false", "", 200}, {"", "", 200},
	} {
		if got := get(tc.query, tc.header); got != tc.want {
			t.Errorf("export%s with header %q = %d, want %d", tc.query, tc.header, got, tc.want)
		}
	}
	if got, _ := withKey(t, c, "GET", "/api/v1/export?secrets=true", key); got != 200 {
		t.Errorf("with an API key = %d, want 200", got)
	}
}

// Broken and hostile files are refused as a whole, in bounded time, and change nothing.
func TestImportHostileFiles(t *testing.T) {
	alone(t) // each answer has a time limit
	c := loggedIn(t)
	file := func(monitors string) string {
		return `{"noct":{"format":1},"notifications":[],"monitors":[` + monitors + `]}`
	}
	repeat := func(s string, n int) string { return strings.TrimSuffix(strings.Repeat(s+",", n), ",") }
	for name, tc := range map[string]struct {
		body string
		want int
	}{
		"not JSON":         {`hello`, 400},
		"empty object":     {`{}`, 422},
		"null":             {`null`, 422},
		"list":             {`[]`, 422},
		"null lists":       {`{"noct":{"format":1},"notifications":null,"monitors":null}`, 422},
		"null item":        {file(`null`), 422},
		"format 2":         {`{"noct":{"format":2},"notifications":[],"monitors":[]}`, 422},
		"format as text":   {`{"noct":{"format":"1"},"notifications":[],"monitors":[]}`, 422},
		"wrong types":      {file(`{"name":1,"type":"tcp","tcp":{"host":[],"port":"x"},"secrets":{}}`), 422},
		"unknown type":     {file(`{"name":"a","type":"nope"}`), 422},
		"weak push token":  {file(`{"name":"a","type":"push","push":{},"pushToken":"a"}`), 422},
		"nested lists":     {file(strings.Repeat("[", 400_000) + strings.Repeat("]", 400_000)), 400},
		"nested objects":   {file(strings.Repeat(`{"http":`, 9_000) + "1" + strings.Repeat("}", 9_000)), 422},
		"huge name":        {file(`{"name":"` + strings.Repeat("a", 900_000) + `","type":"push","push":{}}`), 422},
		"over the limit":   {file(`{"name":"` + strings.Repeat("a", maxBodyBytes) + `"}`), 413},
		"10,000 monitors":  {file(repeat(`{"name":"a","type":"push","push":{}}`, 10_000)), 422},
		"10,000 mistakes":  {file(repeat(`{"name":1,"type":2,"http":3,"tags":4}`, 10_000)), 422},
		"500,000 numbers":  {file(repeat(`1`, 500_000)), 422},
		"500,000 tags":     {file(`{"name":"a","type":"push","push":{},"tags":[` + repeat(`1`, 500_000) + `]}`), 422},
		"190,000 mistakes": {file(repeat(`{"name":"a","type":"push","push":{},"tags":[`+repeat(`1`, 180)+`]}`, 1000)), 422},
		"200,000 mistakes": {file(repeat(`{"name":"a","type":"push","push":{},"tags":[`+repeat(`1`, 200)+`]}`, 1000)), 422},
		"100,000 numbers":  {file(repeat(`1`, 100_000)), 422},
		"too many secrets": {file(`{"name":"a","type":"push","push":{},"secrets":[` + repeat(`"a"`, 100_000) + `]}`), 422},
	} {
		start := time.Now()
		req, _ := http.NewRequest("POST", c.srv.URL+"/api/v1/import", strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Requested-With", "fetch")
		res, err := c.c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var b bytes.Buffer
		_, _ = b.ReadFrom(res.Body)
		_ = res.Body.Close()
		if res.StatusCode != tc.want {
			t.Errorf("%s = %d %.300s, want %d", name, res.StatusCode, b.String(), tc.want)
		}
		took := time.Since(start)
		t.Logf("%s: %v, answer %d bytes: %.200s", name, took, b.Len(), b.String())
		if took > 20*time.Second {
			t.Errorf("%s took %v", name, took)
		}
	}
	if got := c.config(); got != "" {
		t.Errorf("a refused file wrote %s", got)
	}
}

// The largest file that is accepted.
func TestImportManyMonitors(t *testing.T) {
	c := loggedIn(t)
	var monitors []tree
	for i := range 1000 {
		monitors = append(monitors, tree{"name": fmt.Sprint("m", i), "type": "push", "push": tree{}})
	}
	start := time.Now()
	if r := c.importFile("", tree{"noct": tree{"format": 1}, "notifications": []tree{}, "monitors": monitors}); r.Created.Monitors != 1000 {
		t.Errorf("created %+v", r.Created)
	}
	t.Logf("1000 monitors in %v", time.Since(start))
	if f := c.export("?secrets=true"); len(f.Monitors) != 1000 {
		t.Errorf("exported %d monitors", len(f.Monitors))
	}
	t.Logf("and exported after %v", time.Since(start))
	if n, err := c.store().ListMonitors(context.Background()); err != nil || len(n) != 1000 {
		t.Errorf("%d monitors, %v", len(n), err)
	}
}
