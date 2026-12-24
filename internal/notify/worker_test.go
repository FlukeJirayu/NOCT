package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/store"
)

// provider fakes Discord at the transport: fail(n) answers the n-th call (from 1).
type provider struct {
	mu     sync.Mutex
	calls  int
	bodies []string
	fail   func(n int) error
}

func (p *provider) RoundTrip(r *http.Request) (*http.Response, error) {
	b, _ := io.ReadAll(r.Body)
	p.mu.Lock()
	p.calls++
	n := p.calls
	p.bodies = append(p.bodies, string(b))
	fail := p.fail
	p.mu.Unlock()
	if err := fail(n); err != nil {
		return nil, err
	}
	return &http.Response{StatusCode: 204, Status: "204 No Content", Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
}

func (p *provider) sent() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.bodies...)
}

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func openStore(t *testing.T, path string) *store.Store {
	t.Helper()
	st, err := store.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// setup makes one monitor linked to one discord channel and returns their ids.
func setup(t *testing.T, st *store.Store) (monitorID, channelID int64) {
	t.Helper()
	ctx := context.Background()
	m, err := st.CreateMonitor(ctx, store.CreateMonitorParams{
		Name: "m", Type: "http", IntervalS: 60, TimeoutS: 5, Status: "pending", Tags: "[]", Config: "{}",
	})
	if err != nil {
		t.Fatal(err)
	}
	n, err := st.CreateNotification(ctx, store.CreateNotificationParams{
		Name: "d", Type: "discord", Config: `{"webhookUrl":"https://discord.com/api/webhooks/1/tok"}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AddMonitorNotification(ctx, store.AddMonitorNotificationParams{MonitorID: m.ID, NotificationID: n.ID}); err != nil {
		t.Fatal(err)
	}
	return m.ID, n.ID
}

func enqueue(t *testing.T, st *store.Store, monitorID int64, event string) {
	t.Helper()
	b, _ := json.Marshal(Event{Event: event, Monitor: Monitor{ID: monitorID, Name: "m"}, Time: time.Now()})
	if _, err := st.EnqueueMonitorNotify(context.Background(), store.EnqueueMonitorNotifyParams{
		Payload: string(b), Now: time.Now().UnixMilli(), MonitorID: monitorID,
	}); err != nil {
		t.Fatal(err)
	}
}

func fastBackoff(t *testing.T) {
	old := Backoff
	Backoff = []time.Duration{10 * time.Millisecond, 10 * time.Millisecond, 10 * time.Millisecond}
	t.Cleanup(func() { Backoff = old })
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

func jobs(t *testing.T, st *store.Store) (n, attempts int64) {
	t.Helper()
	if err := st.W.QueryRow("SELECT COUNT(*), COALESCE(MAX(attempts), 0) FROM notify_jobs").Scan(&n, &attempts); err != nil {
		t.Fatal(err)
	}
	return n, attempts
}

func start(st *store.Store, p *provider) (stop func()) {
	_, stop = startWorker(st, p)
	return stop
}

func startWorker(st *store.Store, p *provider) (w *Worker, stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	w = New(st, &http.Client{Transport: p}, quiet)
	done := make(chan struct{})
	go func() { w.Run(ctx); close(done) }()
	return w, func() { cancel(); <-done }
}

// A job that failed before a restart is sent after it.
func TestRestartDelivers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "db")
	st := openStore(t, path)
	mid, _ := setup(t, st)
	enqueue(t, st, mid, "monitor.down")

	// Before the restart: the provider is down; the job survives with one attempt counted.
	down := &provider{fail: func(int) error { return errors.New("connection refused") }}
	stop := start(st, down)
	waitFor(t, "first attempt", func() bool { _, a := jobs(t, st); return a == 1 })
	stop()
	_ = st.Close()

	st = openStore(t, path)
	defer func() { _ = st.Close() }()
	if err := st.RetryNotifyJob(context.Background(), store.RetryNotifyJobParams{Attempts: 1, NextAttemptAt: 0, ID: 1}); err != nil {
		t.Fatal(err) // skip the 5s backoff
	}
	up := &provider{fail: func(int) error { return nil }}
	stop = start(st, up)
	defer stop()
	waitFor(t, "delivery after restart", func() bool { n, _ := jobs(t, st); return n == 0 })
	if got := up.sent(); len(got) != 1 || !strings.Contains(got[0], "[🔴 Down] m") {
		t.Errorf("sent after restart = %v", got)
	}
}

// A queued alert keeps the language it fired in. One from before languages has none: it is Thai.
func TestQueuedAlertKeepsLanguage(t *testing.T) {
	st := openStore(t, filepath.Join(t.TempDir(), "db"))
	defer func() { _ = st.Close() }()
	mid, _ := setup(t, st)
	for _, payload := range []string{
		`{"event":"monitor.down","monitor":{"name":"m"}}`,
		`{"event":"monitor.down","monitor":{"name":"m"},"language":"th"}`,
		`{"event":"monitor.down","monitor":{"name":"m"},"language":"en"}`,
	} {
		if _, err := st.EnqueueMonitorNotify(t.Context(), store.EnqueueMonitorNotifyParams{Payload: payload, Now: 1, MonitorID: mid}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.SetAlertLanguage(t.Context(), English); err != nil {
		t.Fatal(err)
	}
	p := &provider{fail: func(int) error { return nil }}
	stop := start(st, p)
	defer stop()
	waitFor(t, "all sent", func() bool { n, _ := jobs(t, st); return n == 0 })
	got := p.sent()
	if len(got) != 3 || !strings.Contains(got[0], "เวลา (") || !strings.Contains(got[1], "เวลา (") || !strings.Contains(got[2], "Time (") {
		t.Errorf("sent %q, want Thai, Thai, English", got)
	}
}

// A webhook always says which language the message is in.
func TestWebhookLanguageOfOldJob(t *testing.T) {
	rt := &roundTrip{}
	w := New(nil, &http.Client{Transport: rt}, quiet)
	for _, language := range []string{"", "xx"} {
		e := testEvent
		e.Language = language
		if err := w.Send(t.Context(), "webhook", `{"url":"http://hook.test"}`, e); err != nil || !strings.Contains(string(rt.body), `"language":"th"`) {
			t.Errorf("%q: %s %v", language, rt.body, err)
		}
	}
}

// Up must not pass a down that is waiting for its retry.
func TestOrderKeptAcrossRetry(t *testing.T) {
	fastBackoff(t)
	st := openStore(t, filepath.Join(t.TempDir(), "db"))
	defer func() { _ = st.Close() }()
	mid, _ := setup(t, st)
	enqueue(t, st, mid, "monitor.down")
	enqueue(t, st, mid, "monitor.up")
	p := &provider{fail: func(n int) error {
		if n == 1 {
			return errors.New("flaky")
		}
		return nil
	}}
	stop := start(st, p)
	defer stop()
	waitFor(t, "both sent", func() bool { n, _ := jobs(t, st); return n == 0 })
	got := p.sent()
	if len(got) != 3 || !strings.Contains(got[0], "Down") || !strings.Contains(got[1], "Down") || !strings.Contains(got[2], "Up") {
		t.Errorf("order = %v, want down, down (retry), up", got)
	}
}

// After 1 try + 3 retries the job is dropped and lastError is set, without the webhook token.
func TestGiveUpRecordsError(t *testing.T) {
	fastBackoff(t)
	st := openStore(t, filepath.Join(t.TempDir(), "db"))
	defer func() { _ = st.Close() }()
	mid, nid := setup(t, st)
	enqueue(t, st, mid, "monitor.down")
	p := &provider{fail: func(int) error { return &net.OpError{Op: "dial", Err: errors.New("no route to host")} }}
	w, stop := startWorker(st, p)
	defer stop()
	waitFor(t, "give up", func() bool { n, _ := jobs(t, st); return n == 0 })
	if sent, failed := w.Totals(); sent != 0 || failed != 1 {
		t.Errorf("totals after giving up = %d sent, %d failed; want 0, 1", sent, failed)
	}
	if len(p.sent()) != 1+len(Backoff) {
		t.Errorf("attempts = %d, want %d", len(p.sent()), 1+len(Backoff))
	}
	n, err := st.GetNotification(context.Background(), nid)
	if err != nil {
		t.Fatal(err)
	}
	if n.LastError == nil || *n.LastError != "dial: no route to host" || n.LastErrorAt == nil {
		t.Errorf("lastError = %v at %v", n.LastError, n.LastErrorAt)
	}

	// The next success clears it.
	p.mu.Lock()
	p.fail = func(int) error { return nil }
	p.mu.Unlock()
	enqueue(t, st, mid, "monitor.up")
	waitFor(t, "cleared", func() bool {
		n, _ := st.GetNotification(context.Background(), nid)
		return n.LastError == nil
	})
	if sent, failed := w.Totals(); sent != 1 || failed != 1 {
		t.Errorf("totals after a success = %d sent, %d failed; want 1, 1", sent, failed)
	}
}

// A stored job that cannot be read is dropped, and counted as failed.
func TestUnreadableJobCountsAsFailed(t *testing.T) {
	st := openStore(t, filepath.Join(t.TempDir(), "db"))
	defer func() { _ = st.Close() }()
	mid, _ := setup(t, st)
	enqueue(t, st, mid, "monitor.down")
	if _, err := st.W.Exec("UPDATE notify_jobs SET payload = 'not json'"); err != nil {
		t.Fatal(err)
	}
	p := &provider{fail: func(int) error { return nil }}
	w, stop := startWorker(st, p)
	defer stop()
	waitFor(t, "job dropped", func() bool { n, _ := jobs(t, st); return n == 0 })
	if sent, failed := w.Totals(); sent != 0 || failed != 1 || len(p.sent()) != 0 {
		t.Errorf("totals = %d sent, %d failed, %d calls; want 0, 1, 0", sent, failed, len(p.sent()))
	}
}

// readOnly makes every write to st fail, or work again. Reads keep working.
func readOnly(t *testing.T, st *store.Store, on bool) {
	t.Helper()
	// The writer pool has one connection, so the pragma covers all writes.
	if _, err := st.W.Exec(fmt.Sprintf("PRAGMA query_only = %t", on)); err != nil {
		t.Fatal(err)
	}
}

// A sent alert is not sent again while its job cannot be deleted; the job goes, and the
// channel's next alert is sent, once the database accepts writes again.
func TestSentOnceWhenWritesFail(t *testing.T) {
	st := openStore(t, filepath.Join(t.TempDir(), "db"))
	defer func() { _ = st.Close() }()
	mid, _ := setup(t, st)
	enqueue(t, st, mid, "monitor.down")
	enqueue(t, st, mid, "monitor.up")
	readOnly(t, st, true)
	p := &provider{fail: func(int) error { return nil }}
	stop := start(st, p)
	defer stop()
	time.Sleep(2500 * time.Millisecond) // more than two polls
	if n := len(p.sent()); n != 1 {
		t.Fatalf("sent %d times while writes fail, want 1", n)
	}

	readOnly(t, st, false)
	waitFor(t, "queue drained", func() bool { n, _ := jobs(t, st); return n == 0 })
	if got := p.sent(); len(got) != 2 || !strings.Contains(got[0], "Down") || !strings.Contains(got[1], "Up") {
		t.Errorf("sent = %v, want down, up", got)
	}
}

// Retries stop after the usual number of attempts while they cannot be stored, and the
// error is recorded once the database accepts writes again.
func TestGiveUpWhenWritesFail(t *testing.T) {
	fastBackoff(t)
	st := openStore(t, filepath.Join(t.TempDir(), "db"))
	defer func() { _ = st.Close() }()
	mid, nid := setup(t, st)
	enqueue(t, st, mid, "monitor.down")
	readOnly(t, st, true)
	p := &provider{fail: func(int) error { return &net.OpError{Op: "dial", Err: errors.New("no route to host")} }}
	stop := start(st, p)
	defer stop()
	want := 1 + len(Backoff)
	waitFor(t, "all attempts", func() bool { return len(p.sent()) >= want })
	time.Sleep(2500 * time.Millisecond) // more than two polls
	if n := len(p.sent()); n != want {
		t.Fatalf("sent %d times while writes fail, want %d", n, want)
	}

	readOnly(t, st, false)
	waitFor(t, "job dropped", func() bool { n, _ := jobs(t, st); return n == 0 })
	n, err := st.GetNotification(context.Background(), nid)
	if err != nil {
		t.Fatal(err)
	}
	if n.LastError == nil || *n.LastError != "dial: no route to host" {
		t.Errorf("lastError = %v", n.LastError)
	}
	if n := len(p.sent()); n != want {
		t.Errorf("sent %d times after recovery, want %d", n, want)
	}
}

// The backoff holds while the new attempt time cannot be stored, and is stored later.
func TestBackoffHoldsWhenWritesFail(t *testing.T) {
	old := Backoff
	Backoff = []time.Duration{time.Hour}
	t.Cleanup(func() { Backoff = old })
	st := openStore(t, filepath.Join(t.TempDir(), "db"))
	defer func() { _ = st.Close() }()
	mid, _ := setup(t, st)
	enqueue(t, st, mid, "monitor.down")
	readOnly(t, st, true)
	p := &provider{fail: func(int) error { return errors.New("flaky") }}
	stop := start(st, p)
	defer stop()
	time.Sleep(2500 * time.Millisecond) // more than two polls
	if n := len(p.sent()); n != 1 {
		t.Fatalf("sent %d times within the backoff, want 1", n)
	}

	readOnly(t, st, false)
	waitFor(t, "attempt stored", func() bool { _, a := jobs(t, st); return a == 1 })
	if n := len(p.sent()); n != 1 {
		t.Errorf("sent %d times after recovery, want 1", n)
	}
}

func TestDiscordURL(t *testing.T) {
	for url, ok := range map[string]bool{
		"https://discord.com/api/webhooks/1/x":    true,
		"https://discordapp.com/api/webhooks/1/x": true,
		"http://discord.com/api/webhooks/1/x":     false,
		"https://discord.com.evil/api/webhooks/1": false,
		"https://discord.com/api/other":           false,
		"https://u:p@discord.com/api/webhooks/1":  false,
		"https://127.0.0.1/api/webhooks/1/x":      false,
	} {
		if ValidDiscordURL(url) != ok {
			t.Errorf("ValidDiscordURL(%q) = %v", url, !ok)
		}
	}
}

func TestText(t *testing.T) {
	d := int64(12 * 60)
	got := Text(Event{Event: "monitor.up", Monitor: Monitor{Name: "เว็บหลัก", Target: "https://x"}, Message: "200 OK", DowntimeSeconds: &d, Time: time.Now()})
	for _, want := range []string{"[✅ Up] เว็บหลัก", "200 OK", "ล่มไป 12 นาที", "https://x", "เวลา ("} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %q", want, got)
		}
	}
}

func TestTextDocker(t *testing.T) {
	d := int64(300)
	docker := Monitor{Name: "Docker", Type: "docker"}
	for head, e := range map[string]Event{
		"[🔴 Down] Docker\nm\nเวลา (":             {Event: "docker.unreachable", Monitor: docker, Message: "m"},
		"[✅ Up] Docker\nm\nล่มไป 5 นาที\nเวลา (": {Event: "docker.reachable", Monitor: docker, Message: "m", DowntimeSeconds: &d},
	} {
		if got := Text(e); !strings.HasPrefix(got, head) {
			t.Errorf("%s: %q, want prefix %q", e.Event, got, head)
		}
	}
}
