package runner

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/check"
	"github.com/FlukeJirayu/NOCT/internal/stats"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

// The push window is checked by calling job directly with a backdated last signal,
// instead of waiting a real interval.
func TestPushWindow(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	w := stats.NewWriter(st, log, nil)
	go w.Run()
	never := func(context.Context, check.Config, time.Duration) check.Result {
		t.Error("push monitors are never probed")
		return check.Result{}
	}
	r := New(ctx, st, w, never, log)
	if err := r.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); r.Wait(); w.Close(); _ = st.Close() }()

	tok := "tok"
	row, err := st.CreateMonitor(ctx, store.CreateMonitorParams{Name: "p", Type: "push", IntervalS: 60, TimeoutS: 10, Status: "pending", Tags: "[]", Config: "{}", PushToken: &tok})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Added(row); err != nil {
		t.Fatal(err)
	}
	status := func() string {
		if err := w.Sync(); err != nil {
			t.Fatal(err)
		}
		m, err := st.GetMonitor(ctx, row.ID)
		if err != nil {
			t.Fatal(err)
		}
		return m.Status
	}

	if err := r.Push(row.ID, true, "OK", nil); err != nil {
		t.Fatal(err)
	}
	if s := status(); s != "up" {
		t.Fatalf("after push = %s", s)
	}
	if d := r.job(ctx, row.ID); d != time.Minute || status() != "up" {
		t.Errorf("in window: next %v, status %s; want 1m and nothing recorded", d, status())
	}

	l := r.get(row.ID)
	l.mu.Lock()
	l.lastPush = time.Now().Add(-61*time.Second - pushGrace)
	l.mu.Unlock()
	r.job(ctx, row.ID) // retries 0 by row default: the missed window confirms down
	if s := status(); s != "down" {
		t.Errorf("missed window = %s, want down", s)
	}

	if err := r.Pause(ctx, row.ID); err != nil {
		t.Fatal(err)
	}
	if err := r.Push(row.ID, true, "OK", nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("push while paused = %v, want ErrNotFound", err)
	}
}
