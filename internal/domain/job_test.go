package domain

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/notify"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

type env struct {
	*testing.T
	st      *store.Store
	job     *Job
	log     *bytes.Buffer
	now     time.Time
	res     map[string]Result // the registry's answers
	lookups []string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.SetAlertLanguage(t.Context(), notify.Thai); err != nil {
		t.Fatal(err)
	}
	e := &env{T: t, st: st, log: &bytes.Buffer{}, now: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), res: map[string]Result{}}
	e.job = NewJob(st, &Client{}, slog.New(slog.NewTextHandler(e.log, nil)))
	e.job.lookup = func(_ context.Context, name string) Result { e.lookups = append(e.lookups, name); return e.res[name] }
	e.job.now = func() time.Time { return e.now }
	e.job.jitter = func(time.Duration) time.Duration { return 0 }
	e.job.pause = 0
	return e
}

func (e *env) monitor(name, url string, channels ...int64) int64 {
	e.Helper()
	config := fmt.Sprintf(`{"url":%q,"domainExpiryAlert":true}`, url)
	m, err := e.st.CreateMonitor(e.Context(), store.CreateMonitorParams{Name: name, Type: "http", IntervalS: 60, TimeoutS: 10, Status: "up", Tags: "[]", Config: config})
	if err != nil {
		e.Fatal(err)
	}
	for _, c := range channels {
		e.link(m.ID, c)
	}
	return m.ID
}

func (e *env) link(monitor, channel int64) {
	e.Helper()
	if err := e.st.AddMonitorNotification(e.Context(), store.AddMonitorNotificationParams{MonitorID: monitor, NotificationID: channel}); err != nil {
		e.Fatal(err)
	}
}

func (e *env) channel() int64 {
	e.Helper()
	n, err := e.st.CreateNotification(e.Context(), store.CreateNotificationParams{Name: "c", Type: "discord", Config: "{}"})
	if err != nil {
		e.Fatal(err)
	}
	return n.ID
}

func (e *env) pass(after time.Duration) {
	e.Helper()
	e.now = e.now.Add(after)
	if err := e.job.Pass(e.Context()); err != nil {
		e.Fatal(err)
	}
}

func (e *env) alerts() (out []notify.Event) {
	e.Helper()
	rows, err := e.st.R.QueryContext(e.Context(), "SELECT payload FROM notify_jobs ORDER BY id")
	if err != nil {
		e.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var p string
		var ev notify.Event
		if err := rows.Scan(&p); err != nil {
			e.Fatal(err)
		}
		if err := json.Unmarshal([]byte(p), &ev); err != nil {
			e.Fatal(err)
		}
		out = append(out, ev)
	}
	return out
}

func (e *env) row(name string) store.Domain {
	e.Helper()
	rows, err := e.st.ListDomains(e.Context())
	if err != nil {
		e.Fatal(err)
	}
	for _, d := range rows {
		if d.Name == name {
			return d
		}
	}
	e.Fatalf("no row for %s", name)
	return store.Domain{}
}

const day = 24 * time.Hour

// Many monitors on one domain: one lookup, and one alert for each channel.
func TestOneLookupAndAlertPerDomain(t *testing.T) {
	e := newEnv(t)
	a, b := e.channel(), e.channel()
	first := e.monitor("site", "https://www.example.com/", a)
	for i := range 6 {
		e.monitor(fmt.Sprintf("api %d", i), "https://api.example.com/", a, b)
	}
	e.monitor("lan", "http://192.0.2.1/", a)
	paused := e.monitor("paused", "https://example.co.th/", a)
	if err := e.st.SetMonitorStatus(t.Context(), store.SetMonitorStatusParams{Status: "paused", ID: paused}); err != nil {
		t.Fatal(err)
	}
	e.res["example.com"] = Result{State: OK, ExpiresAt: e.now.Add(10*day + time.Hour), Registrar: "R"}
	for range 5 {
		e.pass(time.Minute)
	}
	if !slices.Equal(e.lookups, []string{"example.com"}) {
		t.Errorf("lookups = %v", e.lookups)
	}
	got := e.alerts()
	if len(got) != 2 {
		t.Fatalf("%d alerts, want 1 for each of 2 channels: %+v", len(got), got)
	}
	want := "โดเมน example.com จะหมดอายุในอีก 10 วัน (2027-01-11)\nmonitor ที่ใช้: site, api 0, api 1, api 2, api 3 และอีก 2 ตัว"
	if ev := got[0]; ev.Event != "domain.expiring" || ev.Domain != "example.com" || ev.DomainState != "expiring" || ev.Message != want || ev.Monitor.ID != first || ev.Monitor.Target != "https://www.example.com/" {
		t.Errorf("event = %+v", ev)
	}
	var incidents int
	if err := e.st.R.QueryRowContext(t.Context(), "SELECT count(*) FROM incidents").Scan(&incidents); err != nil || incidents != 0 {
		t.Errorf("%d incidents, %v", incidents, err)
	}
}

// The language is read when the alert fires.
func TestAlertInEnglish(t *testing.T) {
	e := newEnv(t)
	e.monitor("site", "https://example.com/", e.channel())
	if err := e.st.SetAlertLanguage(t.Context(), notify.English); err != nil {
		t.Fatal(err)
	}
	e.res["example.com"] = Result{State: OK, ExpiresAt: e.now.Add(10*day + time.Hour)}
	e.pass(time.Minute)
	if got := e.alerts(); len(got) != 1 || got[0].Language != "en" || got[0].Message != "The domain example.com expires in 10 days (11 Jan 2027)\nUsed by: site" {
		t.Errorf("alerts = %+v", got)
	}
}

func TestThresholds(t *testing.T) {
	e := newEnv(t)
	e.monitor("site", "https://example.com/", e.channel())
	expires := e.now.Add(40 * day)
	e.res["example.com"] = Result{State: OK, ExpiresAt: expires}
	for range 45 * 4 { // every 6 hours, past the expiry
		e.pass(6 * time.Hour)
	}
	want := []string{"อีก 30 วัน", "อีก 14 วัน", "อีก 7 วัน", "อีก 1 วัน", "หมดอายุแล้ว (2027-02-10)"}
	check := func() {
		t.Helper()
		got := e.alerts()
		if len(got) != len(want) {
			t.Fatalf("%d alerts, want %d: %+v", len(got), len(want), got)
		}
		for i, w := range want {
			if !strings.Contains(got[i].Message, w) {
				t.Errorf("alert %d = %q, want %q", i, got[i].Message, w)
			}
		}
	}
	check()
	if n := len(e.lookups); n > 46 {
		t.Errorf("%d lookups in 45 days, want one a day", n)
	}

	// Renewed: nothing until the new date comes near, then it starts over.
	expires = expires.Add(365 * day)
	e.res["example.com"] = Result{State: OK, ExpiresAt: expires}
	e.pass(day)
	check()
	e.now = expires.Add(-14 * day)
	e.pass(0)
	want = append(want, "อีก 14 วัน")
	check()
	// The same registration, with a date that moved by hours: no second message.
	e.res["example.com"] = Result{State: OK, ExpiresAt: expires.Add(5 * time.Hour)}
	e.pass(day)
	check()
}

func TestAlertRules(t *testing.T) {
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	marks := func(n int64) *int64 { return &n }
	for name, tc := range map[string]struct {
		left    time.Duration
		state   string
		found   time.Duration // after now
		alerted *int64
		mark    int64
		due     bool
	}{
		"far":                               {31 * day, OK, 0, nil, 0, false},
		"30":                                {30*day + time.Hour, OK, 0, nil, 30, true},
		"30 again":                          {20 * day, OK, 0, marks(30), 0, false},
		"first seen at 5":                   {5 * day, OK, 0, nil, 7, true},
		"hours left":                        {5 * time.Hour, OK, 0, marks(7), 1, true},
		"expired":                           {-time.Hour, OK, 0, marks(1), expired, true},
		"expired again":                     {-day, OK, 0, marks(expired), 0, false},
		"expired since the lookup":          {-time.Hour, OK, -2 * time.Hour, marks(1), 0, false},
		"expired, last lookup failed":       {-time.Hour, Failed, -2 * time.Hour, marks(1), 0, false},
		"known expired, last lookup failed": {-time.Hour, Failed, 0, marks(1), expired, true},
		"near, last lookup failed":          {6 * day, Failed, 0, marks(14), 7, true},
		"no longer known":                   {6 * day, NotFound, 0, nil, 0, false},
		"no longer published":               {6 * day, NoRDAP, 0, nil, 0, false},
	} {
		at := now.Add(tc.left).UnixMilli()
		d := store.Domain{State: tc.state, ExpiresAt: &at, FoundAt: marks(now.Add(tc.found).UnixMilli()), AlertedDays: tc.alerted}
		mark, due := dueMark(d, now)
		if due != tc.due || due && mark != tc.mark {
			t.Errorf("%s: %d %v, want %d %v", name, mark, due, tc.mark, tc.due)
		}
	}
	if _, due := dueMark(store.Domain{State: OK}, now); due {
		t.Error("alert without a date")
	}
}

// With no channel linked nothing is marked, so linking one later still alerts.
func TestAlertWaitsForChannel(t *testing.T) {
	e := newEnv(t)
	m := e.monitor("site", "https://example.com/")
	e.res["example.com"] = Result{State: OK, ExpiresAt: e.now.Add(5 * day)}
	e.pass(0)
	e.link(m, e.channel())
	e.pass(time.Minute)
	e.pass(time.Minute)
	if n := len(e.alerts()); n != 1 {
		t.Errorf("%d alerts, want 1 once a channel is linked", n)
	}
}

func TestBackoff(t *testing.T) {
	e := newEnv(t)
	e.monitor("site", "https://example.com/", e.channel())
	expires := e.now.Add(200 * day)
	e.res["example.com"] = Result{State: OK, ExpiresAt: expires, Registrar: "R"}
	e.pass(0)
	next := func(want time.Duration) {
		t.Helper()
		if got := time.UnixMilli(e.row("example.com").NextCheckAt).Sub(e.now); got != want {
			t.Errorf("next lookup in %s, want %s", got, want)
		}
	}
	next(day)
	e.res["example.com"] = Result{State: Failed, Error: "timeout"}
	for _, wait := range []time.Duration{time.Hour, 6 * time.Hour, day, day} {
		e.now = time.UnixMilli(e.row("example.com").NextCheckAt)
		n := len(e.lookups)
		e.pass(-time.Second)
		if len(e.lookups) != n {
			t.Error("looked up too early")
		}
		e.pass(time.Second)
		next(wait)
	}
	d := e.row("example.com")
	if d.State != Failed || *d.Error != "timeout" || *d.ExpiresAt != expires.UnixMilli() || *d.Registrar != "R" || d.Failures != 4 {
		t.Errorf("row = %+v, want the last known date kept", d)
	}
	// The server's wish wins when it is longer.
	e.res["example.com"] = Result{State: Failed, Error: "429", RetryAfter: 3 * day}
	e.pass(day)
	next(3 * day)
	e.res["example.com"] = Result{State: OK, ExpiresAt: expires}
	e.pass(3 * day)
	next(day)
	if d := e.row("example.com"); d.Failures != 0 || d.Error != nil {
		t.Errorf("row = %+v, want the failures cleared", d)
	}
	// Jitter only ever adds: never two lookups within a day.
	e.job.jitter = func(limit time.Duration) time.Duration { return limit - 1 }
	e.pass(day)
	next(26*time.Hour - time.Millisecond)
}

// Right after the date, the registry is asked again: most domains renew on that day.
func TestLookupAtExpiry(t *testing.T) {
	e := newEnv(t)
	e.monitor("site", "https://example.com/", e.channel())
	expires := e.now.Add(3 * time.Hour)
	e.res["example.com"] = Result{State: OK, ExpiresAt: expires}
	e.job.jitter = func(limit time.Duration) time.Duration { return limit }
	e.pass(0)
	if got := time.UnixMilli(e.row("example.com").NextCheckAt); got != time.UnixMilli(expires.Add(10*time.Minute).UnixMilli()) {
		t.Errorf("next lookup at %s, want 10 minutes after %s", got, expires)
	}
	e.res["example.com"] = Result{State: OK, ExpiresAt: expires.Add(365 * day)}
	for range 5 * 60 {
		e.pass(time.Minute)
	}
	if n := len(e.alerts()); len(e.lookups) != 2 || n != 1 {
		t.Errorf("%d lookups and %d alerts, want 2 and only the one before the date", len(e.lookups), n)
	}
	// A server that asks for a longer pause gets it.
	e.res["example.com"] = Result{State: Failed, Error: "x", RetryAfter: 3 * day}
	e.now = expires.Add(365*day - time.Hour)
	e.pass(0)
	if got := time.UnixMilli(e.row("example.com").NextCheckAt).Sub(e.now); got != 3*day {
		t.Errorf("next lookup in %s, want 72h", got)
	}
}

// A domain that the registry stops listing alerts once, until it is listed again.
func TestNoLongerListed(t *testing.T) {
	e := newEnv(t)
	e.monitor("site", "https://example.com/", e.channel())
	e.monitor("typo", "https://example.net/", e.channel()) // never had a date
	expires := e.now.Add(200 * day)
	ok, missing := Result{State: OK, ExpiresAt: expires}, Result{State: NotFound}
	e.res["example.com"], e.res["example.net"] = ok, missing
	e.pass(0)
	for i, r := range []struct {
		res    Result
		alerts int
	}{{missing, 1}, {missing, 1}, {Result{State: Failed, Error: "x"}, 1}, {missing, 1}, {ok, 1}, {missing, 2}, {missing, 2}} {
		e.res["example.com"] = r.res
		e.pass(day)
		if d := e.row("example.com"); r.res.State == Failed && (d.State != NotFound || d.Error == nil) {
			t.Errorf("step %d: %+v, want still not found, with the error", i, d)
		}
		if n := len(e.alerts()); n != r.alerts {
			t.Errorf("step %d: %d alerts, want %d", i, n, r.alerts)
		}
	}
	ev := e.alerts()[0]
	if ev.Event != "domain.expiring" || ev.DomainState != "not_found" || !strings.HasPrefix(ev.Message, "ทะเบียนไม่มีโดเมน example.com แล้ว (วันหมดอายุที่ทราบล่าสุด 2027-07-20)") {
		t.Errorf("event = %+v", ev)
	}
	if d := e.row("example.com"); d.State != NotFound || *d.ExpiresAt != expires.UnixMilli() {
		t.Errorf("row = %+v, want the last known date", d)
	}
}

// A domain that was not asked about, as its server wants a pause, did not fail.
func TestHeldIsNoFailure(t *testing.T) {
	e := newEnv(t)
	e.monitor("a", "https://example.com/")
	e.monitor("b", "https://example.net/")
	e.res["example.com"] = Result{State: OK, ExpiresAt: e.now.Add(200 * day)}
	e.res["example.net"] = Result{Held: true, RetryAfter: 2 * time.Hour}
	e.pass(0)
	if rows, _ := e.st.ListDomains(t.Context()); len(rows) != 1 {
		t.Errorf("rows = %+v, want none for a domain that was never asked about", rows)
	}
	before := e.row("example.com")
	e.res["example.com"] = Result{Held: true, RetryAfter: time.Hour}
	e.pass(day)
	want := before
	want.NextCheckAt = e.now.Add(time.Hour).UnixMilli()
	if got := e.row("example.com"); toJSON(got) != toJSON(want) || e.log.Len() != 0 {
		t.Errorf("row = %s, want %s; log %s", toJSON(got), toJSON(want), e.log)
	}
	n := len(e.lookups)
	e.pass(59 * time.Minute)
	if len(e.lookups) != n {
		t.Error("looked up during the pause")
	}
	e.pass(time.Minute)
	if len(e.lookups) != n+1 {
		t.Error("not looked up after the pause")
	}
}

func toJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestPauseBetweenLookups(t *testing.T) {
	e := newEnv(t)
	e.job.pause = 40 * time.Millisecond
	var at []time.Time
	e.job.lookup = func(context.Context, string) Result {
		at = append(at, time.Now())
		return Result{State: NoRDAP}
	}
	for _, d := range []string{"com", "net", "org"} {
		e.monitor(d, "https://example."+d+"/")
	}
	e.pass(0)
	if len(at) != 3 || at[1].Sub(at[0]) < e.job.pause || at[2].Sub(at[1]) < e.job.pause {
		t.Errorf("lookups at %v, want %s between them", at, e.job.pause)
	}
}

// A lookup made while the clock was years ahead does not stop the later ones, in this process
// or after a restart.
func TestWrongClock(t *testing.T) {
	for _, restart := range []bool{false, true} {
		e := newEnv(t)
		e.monitor("site", "https://example.com/")
		e.res["example.com"] = Result{State: NoRDAP}
		e.pass(10 * 365 * day)
		if restart {
			e.job.notBefore = map[string]time.Time{}
		}
		e.pass(-10 * 365 * day)
		e.pass(time.Minute)
		if len(e.lookups) != 2 {
			t.Errorf("restart %v: %d lookups, want 2", restart, len(e.lookups))
		}
	}
}

// A registry without dates is a normal answer: no alert, no warning in the log, asked daily.
func TestNoRDAP(t *testing.T) {
	e := newEnv(t)
	e.monitor("a", "https://example.co.th/", e.channel())
	e.monitor("b", "https://example.com/", e.channel())
	e.res["example.co.th"] = Result{State: NoRDAP}
	e.res["example.com"] = Result{State: NotFound}
	e.pass(0)
	e.pass(time.Hour)
	if len(e.lookups) != 2 || len(e.alerts()) != 0 || e.log.Len() != 0 {
		t.Errorf("lookups %v, alerts %v, log %s", e.lookups, e.alerts(), e.log)
	}
	if d := e.row("example.co.th"); d.State != NoRDAP || d.Error != nil || d.Failures != 0 {
		t.Errorf("row = %+v", d)
	}
}

// Turning the option off and on again neither asks nor alerts again; the row goes in the end.
func TestUnusedDomain(t *testing.T) {
	e := newEnv(t)
	c := e.channel()
	id := e.monitor("site", "https://example.com/", c)
	e.res["example.com"] = Result{State: OK, ExpiresAt: e.now.Add(5 * day)}
	e.pass(0)
	if _, err := e.st.DeleteMonitor(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	e.pass(time.Hour)
	e.monitor("site", "https://example.com/", c)
	e.pass(time.Hour)
	if len(e.lookups) != 1 || len(e.alerts()) != 1 {
		t.Errorf("%d lookups and %d alerts, want 1 and 1", len(e.lookups), len(e.alerts()))
	}
	if _, err := e.st.W.ExecContext(t.Context(), "DELETE FROM monitors"); err != nil {
		t.Fatal(err)
	}
	e.pass(31 * day)
	if rows, _ := e.st.ListDomains(t.Context()); len(rows) != 0 {
		t.Errorf("rows = %+v, want none", rows)
	}
}

// While the database refuses writes, the registry is not asked again every minute.
func TestNoRepeatWhenWritesFail(t *testing.T) {
	e := newEnv(t)
	e.monitor("site", "https://example.com/")
	e.res["example.com"] = Result{State: OK, ExpiresAt: e.now.Add(200 * day)}
	if _, err := e.st.W.ExecContext(t.Context(), "PRAGMA query_only = 1"); err != nil {
		t.Fatal(err)
	}
	if err := e.job.Pass(t.Context()); err == nil {
		t.Fatal("the write worked")
	}
	e.pass(time.Minute)
	if len(e.lookups) != 1 {
		t.Errorf("%d lookups, want 1", len(e.lookups))
	}
}

// End to end with a real client: what a server says is in neither the database nor the log.
func TestServerTextNotStored(t *testing.T) {
	replies := map[string]http.HandlerFunc{
		"/rdap/domain/example.com": func(w http.ResponseWriter, _ *http.Request) { http.Error(w, marker, 500) },
		"/rdap/domain/example.net": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", "https://"+marker+":x/")
			w.WriteHeader(302)
		},
		"/rdap/co.th/domain/example.co.th": func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, marker) },
		"/rdap/domain/example.in.th": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, withEvents(`{"eventAction":"expiration","eventDate":"`+marker+`"}`))
		},
		"/rdap/domain/example.ac.th": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", "http://"+marker+"/")
			w.WriteHeader(302)
		},
	}
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) { replies[r.URL.Path](w, r) })
	e := newEnv(t)
	e.job.lookup = newTestClient(t, f, t.TempDir()).Lookup
	for path := range replies {
		e.monitor(path, "https://"+filepath.Base(path)+"/", e.channel())
	}
	e.pass(0)
	rows, err := e.st.ListDomains(t.Context())
	if err != nil || len(rows) != len(replies) {
		t.Fatalf("%d rows, %v", len(rows), err)
	}
	for _, d := range rows {
		if d.State != Failed || d.Error == nil || *d.Error == "" {
			t.Errorf("row = %+v", d)
		}
	}
	all, _ := json.Marshal(rows)
	if s := string(all) + e.log.String(); strings.Contains(strings.ToLower(s), strings.ToLower(marker)) {
		t.Errorf("the server's text was kept: %s", s)
	}
	if strings.Count(e.log.String(), "domain lookup failed") != len(replies) {
		t.Errorf("log = %s", e.log)
	}
}

// A registry whose address Noct refuses is an error that the user sees, not a registry without
// dates. The log has it once a day, however many domains it has.
func TestRefusedRegistry(t *testing.T) {
	e := newEnv(t)
	c, err := NewClient(DefaultBootstrapURL, t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	c.now = e.job.now
	c.servers = c.parseList([]byte(`{"services":[[["com","net"],["https://` + strings.ToLower(marker) + `/"]],[["org"],["https://10.0.0.1/"]]]}`))
	e.job.lookup = c.Lookup
	for _, d := range []string{"example.com", "example.net", "example.org"} {
		e.monitor(d, "https://"+d+"/")
	}
	lines := func() int { return strings.Count(e.log.String(), "level=WARN") }
	c.loadedAt = e.now
	e.pass(0)
	if n := lines(); n != 2 {
		t.Errorf("%d lines, want 2: one per server", n)
	}
	for _, d := range []string{"example.com", "example.net", "example.org"} {
		if r := e.row(d); r.State != Failed || r.Error == nil || *r.Error != errRefused.Error() {
			t.Errorf("%s = %+v, want the error", d, r)
		}
	}
	for range 23 {
		c.loadedAt = e.now
		e.pass(time.Hour)
	}
	if n := lines(); n != 2 || e.row("example.com").Failures < 2 {
		t.Errorf("%d lines within a day after %d lookups, want 2", n, e.row("example.com").Failures)
	}
	for range 24 {
		c.loadedAt = e.now
		e.pass(time.Hour)
	}
	if n := lines(); n != 4 {
		t.Errorf("%d lines after the second day, want 4", n)
	}
	if strings.Contains(strings.ToLower(e.log.String()), strings.ToLower(marker)) {
		t.Errorf("the log has text from the list: %s", e.log)
	}
}
