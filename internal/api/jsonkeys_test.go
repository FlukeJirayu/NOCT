package api

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
)

// raw sends body as it is: a map cannot hold a duplicate key.
func (c *client) raw(method, path, body string) (int, Problem) {
	c.t.Helper()
	req, _ := http.NewRequest(method, c.srv.URL+"/api/v1"+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Requested-With", "fetch")
	res, err := c.c.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		c.t.Fatal(err)
	}
	var p Problem
	if res.StatusCode >= 400 {
		if err := json.Unmarshal(b, &p); err != nil {
			c.t.Fatalf("%s %s: %v", method, path, err)
		}
	}
	return res.StatusCode, p
}

var monitorBodies = []string{
	`{"name":"m","type":"http","intervalSeconds":60,"retryIntervalSeconds":60,"timeoutSeconds":10,"retries":1,"resendEveryChecks":0,"upsideDown":false,"tags":["a"],"notificationIds":[1],` +
		`"http":{"url":"http://127.0.0.1:1","method":"POST","body":"x","headers":{"X-A":"1"},"acceptedStatusCodes":["200"],"maxRedirects":1,"keyword":"k","invertKeyword":false,"ignoreTls":false,"certExpiryAlert":true,"domainExpiryAlert":false}}`,
	`{"name":"m","type":"tcp","tcp":{"host":"127.0.0.1","port":1}}`,
	`{"name":"m","type":"ping","ping":{"host":"127.0.0.1","packets":1}}`,
	`{"name":"m","type":"dns","dns":{"host":"localhost","recordType":"A","resolver":"127.0.0.1:1","expectedValue":"127.0.0.1"}}`,
	`{"name":"m","type":"push","push":{}}`,
	`{"name":"m","type":"docker","docker":{"containers":["web"]}}`,
	`{"name":"m","type":"memory","memory":{"containers":["web"],"threshold":90,"unit":"percent"}}`,
	`{"name":"m","type":"metric","metric":{"url":"http://127.0.0.1:1/metrics","metric":"up","labels":{"gpu":"0"},"aggregate":"max","op":"gt","threshold":1}}`,
	`{"name":"m","type":"disk","disk":{"path":"/","threshold":90}}`,
}

var channelBodies = []string{
	`{"name":"c","type":"discord","isDefault":false,"discord":{"webhookUrl":"https://discord.com/api/webhooks/1/x"}}`,
	`{"name":"c","type":"telegram","telegram":{"botToken":"1:x","chatId":"1"}}`,
	`{"name":"c","type":"email","email":{"smtpHost":"127.0.0.1","smtpPort":25,"security":"none","username":"u","password":"p","from":"a@example.com","to":["b@example.com"]}}`,
	`{"name":"c","type":"webhook","webhook":{"url":"http://127.0.0.1:1","secret":"s"}}`,
	`{"name":"c","type":"ntfy","ntfy":{"serverUrl":"http://127.0.0.1:1","topic":"t","auth":"token","token":"tk_x","priority":4}}`,
	`{"name":"c","type":"ntfy","ntfy":{"serverUrl":"http://127.0.0.1:1","topic":"t","auth":"basic","username":"u","password":"p"}}`,
}

var maintenanceBodies = []string{
	`{"name":"w","note":"n","target":{"type":"monitors","monitorIds":[1]},"schedule":{"type":"once","startsAt":"2990-01-01T00:00:00Z","endsAt":"2990-01-01T01:00:00Z"}}`,
	`{"name":"w","target":{"type":"tag","tag":"a"},"schedule":{"type":"weekly","days":["sun"],"startTime":"02:00","durationMinutes":60,"timeZone":"Asia/Bangkok","endDate":"2990-12-31"}}`,
}

// validBodies has bodies that each operation with a request body accepts.
var validBodies = map[string][]string{
	"Setup":              {`{"username":"admin","password":"correct horse","setupToken":"` + testSetupToken + `"}`},
	"Login":              {`{"username":"admin","password":"correct horse"}`},
	"ChangePassword":     {`{"currentPassword":"correct horse","newPassword":"correct horse"}`},
	"CreateMonitor":      monitorBodies,
	"UpdateMonitor":      monitorBodies,
	"BulkMonitors":       {`{"action":"attach","ids":[1],"notificationIds":[1]}`},
	"CreateNotification": channelBodies,
	"UpdateNotification": channelBodies,
	"ImportConfiguration": {importBody(
		slices.Concat(monitorBodies, []string{`{"name":"p","type":"push","push":{},"paused":true,"channels":[{"type":"webhook","name":"c"}],"pushToken":"` + strings.Repeat("a", 32) + `","secrets":[]}`}),
		slices.Concat(channelBodies, []string{`{"name":"s","type":"webhook","webhook":{"url":"http://127.0.0.1:1"},"secrets":["webhook.secret"]}`}))},
	"CreateMaintenance": maintenanceBodies,
	"UpdateMaintenance": maintenanceBodies,
	"StartMaintenance":  {`{"monitorIds":[1],"minutes":15,"name":"w","note":"n"}`},
	"CreateApiKey":      {`{"name":"k","expiresAt":"2999-01-01T00:00:00Z","scope":"read"}`},
	"UpdateStatusPage":  {`{"enabled":true,"title":"t","description":"d","searchable":false,"entries":[{"monitorId":1,"displayName":"d","group":"g"}]}`},
	"UpdateSettings":    {`{"alertLanguage":"th","dockerAutoMonitor":"off"}`},
}

// refusedBodies has the properties that no valid body can have, by operation: a read-only one and
// a channel type that the handler does not support yet.
var refusedBodies = map[string][]string{
	"CreateMonitor":       {refusedMonitor},
	"UpdateMonitor":       {refusedMonitor},
	"CreateNotification":  {refusedChannel},
	"UpdateNotification":  {refusedChannel},
	"ImportConfiguration": {importBody([]string{refusedMonitor}, []string{refusedChannel})},
}

func importBody(monitors, notifications []string) string {
	return `{"noct":{"format":1,"version":"v0","exportedAt":"2026-01-01T00:00:00Z"},"monitors":[` + strings.Join(monitors, ",") + `],"notifications":[` + strings.Join(notifications, ",") + `]}`
}

const (
	refusedMonitor = `{"name":"m","type":"push","push":{"token":"x","url":"http://127.0.0.1:1"}}`
	refusedChannel = `{"name":"c","type":"line","line":{"channelAccessToken":"t","to":"u"}}`
)

// Every key of every request body: the real spelling is validated, so any other must not
// reach the decoder, which would take it for the real one.
func TestOtherCaseAndDuplicateKeysAreRefused(t *testing.T) {
	spec, err := GetSwagger()
	if err != nil {
		t.Fatal(err)
	}
	covered := 0
	for path, item := range spec.Paths.Map() {
		for method, op := range item.Operations() {
			if op.RequestBody == nil {
				continue
			}
			covered++
			t.Run(op.OperationID, func(t *testing.T) {
				if op.RequestBody.Value.Content["application/json"] == nil {
					t.Fatal("the request body is not application/json, so contract cannot check its keys")
				}
				bodies := validBodies[op.OperationID]
				if len(bodies) == 0 {
					t.Fatal("add a valid body for this operation to validBodies")
				}
				c := newClient(t, newTestServerDocker(t, "", false, fakeDocker(t)))
				if op.OperationID != "Setup" {
					c.do("POST", "/auth/setup", admin, nil)
					c.webhook("one")
					c.pushMonitor("one")
				}
				missing := map[string]bool{}
				addProperties(missing, appendSchema(nil, op.RequestBody.Value.Content["application/json"].Schema), "")
				for i, body := range slices.Concat(bodies, refusedBodies[op.OperationID]) {
					valid := i < len(bodies)
					var v any
					if err := json.Unmarshal([]byte(body), &v); err != nil {
						t.Fatal(err)
					}
					url := pathParam.ReplaceAllString(path, "1")
					if collection, _, ok := strings.Cut(path, "/{"); ok && valid { // update what this body creates
						var created struct{ ID int64 }
						if res := c.do("POST", collection, json.RawMessage(body), &created); res.StatusCode != 201 {
							t.Fatalf("create = %d: %s", res.StatusCode, body)
						}
						url = fmt.Sprintf("%s/%d", collection, created.ID)
					}
					refused := func(field, body string) {
						t.Helper()
						if code, p := c.raw(method, url, body); code != 422 || p.Errors == nil || (*p.Errors)[0].Field != field {
							t.Errorf("%d %+v, want a 422 for %s: %s", code, p.Errors, field, body)
						}
					}
					for _, at := range keyPaths(v, "") {
						delete(missing, listIndex.ReplaceAllString(at, ""))
						key := at[strings.LastIndex(at, ".")+1:]
						for _, other := range []string{strings.ToUpper(key), strings.ToUpper(key[:1]) + key[1:], strings.ToLower(key)} {
							if other == key {
								continue
							}
							field := strings.TrimSuffix(at, key) + other
							refused(field, render(v, "", at, `"`+other+`":%[2]s`))
							refused(field, render(v, "", at, `"`+other+`":null,%[1]s:%[2]s`)) // beside the real key
						}
						refused(at, render(v, "", at, `%[1]s:null,%[1]s:%[2]s`))
					}
					// Last, because it completes the setup. It shows that the 422s are about the keys.
					if code, p := c.raw(method, url, body); valid != (code < 300) {
						t.Errorf("body with the real keys = %d %+v: %s", code, p.Errors, body)
					}
				}
				for _, at := range slices.Sorted(maps.Keys(missing)) {
					t.Errorf("no example body has the property %s", at)
				}
			})
		}
	}
	if covered != len(validBodies) {
		t.Errorf("%d operations have a request body, validBodies has %d", covered, len(validBodies))
	}
}

var listIndex = regexp.MustCompile(`\.\d+\b`)

// addProperties adds the path of every property of the schemas, without list indexes.
func addProperties(paths map[string]bool, schemas []*openapi3.Schema, prefix string) {
	for _, s := range schemas {
		addProperties(paths, appendSchema(nil, s.Items), prefix)
		for name, p := range s.Properties {
			paths[prefix+name] = true
			addProperties(paths, appendSchema(nil, p), prefix+name+".")
		}
	}
}

// keyPaths lists the path of every key in v, without the keys of free-form maps.
func keyPaths(v any, prefix string) []string {
	var paths []string
	switch v := v.(type) {
	case map[string]any:
		for k, v := range v {
			paths = append(paths, prefix+k)
			if k != "headers" && k != "labels" {
				paths = append(paths, keyPaths(v, prefix+k+".")...)
			}
		}
	case []any:
		for i, v := range v {
			paths = append(paths, keyPaths(v, fmt.Sprintf("%s%d.", prefix, i))...)
		}
	}
	return paths
}

// render is v as JSON, with the member at the path written as format, which gets key and value.
func render(v any, prefix, at, format string) string {
	var parts []string
	switch v := v.(type) {
	case map[string]any:
		for _, k := range slices.Sorted(maps.Keys(v)) {
			f := "%s:%s"
			if prefix+k == at {
				f = format
			}
			parts = append(parts, fmt.Sprintf(f, strconv.Quote(k), render(v[k], prefix+k+".", at, format)))
		}
		return "{" + strings.Join(parts, ",") + "}"
	case []any:
		for i, v := range v {
			parts = append(parts, render(v, fmt.Sprintf("%s%d.", prefix, i), at, format))
		}
		return "[" + strings.Join(parts, ",") + "]"
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func TestRequestKeys(t *testing.T) {
	c := newClient(t, newTestServer(t, "", false))
	c.do("POST", "/auth/setup", admin, nil)
	monitor := func(rest string) string { return `{"name":"m","type":"http",` + rest + `}` }
	const http = `"http":{"url":"http://127.0.0.1:1"}`
	for _, tt := range []struct {
		name, body, field string // no field: accepted
	}{
		{"interval below the minimum", monitor(`"intervalseconds":2,"timeoutSeconds":1,` + http), "intervalseconds"},
		{"letter that folds to s", monitor(`"interval\u017feconds":2,"timeoutSeconds":1,` + http), "intervalſeconds"},
		{"after a number too large for a float64", monitor(`"x":1e999,"Retries":99,` + http), "Retries"},
		{"escaped duplicate", monitor(`"retries":1,"\u0072etries":99,` + http), "retries"},
		{"config twice", monitor(`"http":{"url":"http://127.0.0.1:1","maxRedirects":999},` + http), "http"},
		{"config in another case", monitor(`"HTTP":{"maxRedirects":999},` + http), "HTTP"},
		{"nested", monitor(`"http":{"url":"http://127.0.0.1:1","maxredirects":999}`), "http.maxredirects"},
		{"header twice", monitor(`"http":{"url":"http://127.0.0.1:1","headers":{"A":"1","A":"2"}}`), "http.headers.A"},
		{"unknown key", monitor(`"comment":{"Name":1},` + http), ""},
		{"header names are data", monitor(`"http":{"url":"http://127.0.0.1:1","headers":{"URL":"1","url":"2","Method":"3"}}`), ""},
		{"label names are data", `{"name":"m","type":"metric","metric":{"url":"http://127.0.0.1:1","metric":"up","op":"gt","threshold":1,"labels":{"GPU":"0","gpu":"0"}}}`, ""},
	} {
		code, p := c.raw("POST", "/monitors", tt.body)
		if tt.field == "" && code != 201 || tt.field != "" && (code != 422 || p.Errors == nil || (*p.Errors)[0].Field != tt.field) {
			t.Errorf("%s = %d %+v, want field %q", tt.name, code, p.Errors, tt.field)
		}
	}

	deep := strings.Repeat("[", maxBodyBytes-100)
	for _, body := range []string{`{"name":`, `{"name" 1}`, deep, `{"name":"m","type":"push","push":{},"x":` + deep[:maxJSONDepth+1] + strings.Repeat("]", maxJSONDepth+1) + `}`} {
		if code, _ := c.raw("POST", "/monitors", body); code != 400 {
			t.Errorf("malformed body %.50s = %d, want 400", body, code)
		}
	}
	// An operation without a request body ignores one.
	if code, _ := c.raw("POST", "/auth/logout", `{"Name":1,"Name":2}`); code != 204 {
		t.Errorf("logout with a body = %d, want 204", code)
	}
}

// The answer names the key, so a huge one must not come back whole, and login needs no account.
func TestHugeKeyGetsShortAnswer(t *testing.T) {
	c := newClient(t, newTestServer(t, "", false))
	huge := strings.Repeat("<", maxBodyBytes/2-100)
	for name, body := range map[string]string{
		"twice":            `{"` + huge + `":1,"` + huge + `":2}`,
		"below a huge one": `{"` + huge + `":{"a":1,"a":2}}`,
	} {
		req, _ := http.NewRequest("POST", c.srv.URL+"/api/v1/auth/login", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Requested-With", "fetch")
		res, err := c.c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(res.Body)
		_ = res.Body.Close()
		if err != nil || res.StatusCode != 422 || len(b) > 1024 || !strings.Contains(string(b), "…") {
			t.Errorf("%s: %d with %d bytes (%v), want a cut 422 of at most 1 KiB", name, res.StatusCode, len(b), err)
		}
	}
}

func TestCheckKeysSchemas(t *testing.T) {
	item := openapi3.NewObjectSchema().WithProperty("real", openapi3.NewIntegerSchema())
	refs := openapi3.SchemaRefs{openapi3.NewObjectSchema().NewRef(), item.NewRef()}
	for _, tt := range []struct {
		name   string
		schema *openapi3.Schema
		body   string
		field  string
	}{
		{"items", openapi3.NewArraySchema().WithItems(item), `[{"real":1},{"Real":1}]`, "1.Real"},
		{"allOf", &openapi3.Schema{AllOf: refs}, `{"Real":1}`, "Real"},
		{"oneOf", &openapi3.Schema{OneOf: refs}, `{"Real":1}`, "Real"},
		{"anyOf", &openapi3.Schema{AnyOf: refs}, `{"Real":1}`, "Real"},
		{"additionalProperties", openapi3.NewObjectSchema().WithAdditionalProperties(item), `{"x":{"real":1},"X":{"Real":1}}`, "X.Real"},
		{"other case below a long key", openapi3.NewObjectSchema().WithAdditionalProperties(item), `{"` + strings.Repeat("x", 200) + `":{"Real":1}}`, strings.Repeat("x", maxFieldLen) + "…"},
		{"cut between characters", openapi3.NewArraySchema(), `[{"` + strings.Repeat("ก", 200) + `":1,"` + strings.Repeat("ก", 200) + `":1}]`, "0." + strings.Repeat("ก", maxFieldLen-2) + "…"},
	} {
		e, err := checkKeys(json.NewDecoder(strings.NewReader(tt.body)), appendSchema(nil, tt.schema.NewRef()), nil)
		if err != nil || val(e).Field != tt.field {
			t.Errorf("%s: %+v, %v, want field %q", tt.name, e, err, tt.field)
		}
	}
}

// The limit is encoding/json's own, except with GOEXPERIMENT=nojsonv2.
func TestCheckKeysDepth(t *testing.T) {
	for depth, ok := range map[int]bool{maxJSONDepth: true, maxJSONDepth + 1: false} {
		body := strings.Repeat("[", depth) + "1" + strings.Repeat("]", depth)
		if _, err := checkKeys(json.NewDecoder(strings.NewReader(body)), nil, nil); (err == nil) != ok {
			t.Errorf("%d levels: %v", depth, err)
		}
	}
}

// Dense bodies are the slow case: one key for each few bytes.
func BenchmarkCheckKeys(b *testing.B) {
	spec, err := GetSwagger()
	if err != nil {
		b.Fatal(err)
	}
	schemas := appendSchema(nil, spec.Components.Schemas["MonitorInput"])
	var headers, unknown strings.Builder
	for i := 0; headers.Len() < maxBodyBytes-200; i++ {
		fmt.Fprintf(&headers, `"%x":"",`, i)
		fmt.Fprintf(&unknown, `"%x":0,`, i)
	}
	const config = `"name":"m","type":"http","http":{"url":"http://127.0.0.1:1"`
	for name, body := range map[string]string{
		"small":        `{` + config + `}}`,
		"1MiB-string":  `{` + config + `,"body":"` + strings.Repeat("a", maxBodyBytes-200) + `"}}`,
		"1MiB-headers": `{` + config + `,"headers":{` + headers.String() + `"z":""}}}`,
		"1MiB-unknown": `{` + unknown.String() + config + `}}`,
		"1MiB-array":   `{"tags":[` + strings.Repeat("0,", maxBodyBytes/2-200) + `0]}`,
	} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if e, err := checkKeys(json.NewDecoder(strings.NewReader(body)), schemas, nil); e != nil || err != nil {
					b.Fatal(e, err)
				}
			}
		})
	}
}
