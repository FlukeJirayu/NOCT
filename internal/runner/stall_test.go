package runner

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/check"
	"github.com/FlukeJirayu/NOCT/internal/stats"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

// Stalled must not fire while other checks complete, after a monitor's interval is shortened
// (the next check keeps its old time), or for a push monitor waiting for its signal.
func TestStalledFalseAlarms(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		st, err := store.Open(ctx, filepath.Join(t.TempDir(), "t.db"))
		if err != nil {
			t.Fatal(err)
		}
		log := slog.New(slog.NewTextHandler(io.Discard, nil))
		w := stats.NewWriter(st, log, nil)
		go w.Run()
		release := make(chan struct{})
		r := New(ctx, st, w, func(_ context.Context, cfg check.Config, _ time.Duration) check.Result {
			if cfg.HTTP.URL == "http://hangs" {
				<-release
			}
			return check.Result{OK: true}
		}, log)
		if err := r.Start(); err != nil {
			t.Fatal(err)
		}
		defer func() { cancel(); r.Wait(); w.Close(); _ = st.Close() }()
		add := func(typ string, intervalS int64, config string) store.Monitor {
			t.Helper()
			row, err := st.CreateMonitor(ctx, store.CreateMonitorParams{Name: "x", Type: typ, IntervalS: intervalS, TimeoutS: 10, Status: "pending", Tags: "[]", Config: config})
			if err != nil {
				t.Fatal(err)
			}
			if err := r.Added(row); err != nil {
				t.Fatal(err)
			}
			return row
		}
		expect := func(what string, after time.Duration, want bool) {
			t.Helper()
			time.Sleep(after)
			synctest.Wait()
			if got := r.Stalled(); got != want {
				t.Errorf("%s: stalled = %v, want %v", what, got, want)
			}
		}

		add("push", 7200, "{}")
		expect("push waits for its window", time.Hour, false)
		row := add("http", 86400, `{"url":"http://ok"}`)
		synctest.Wait()
		row.IntervalS = 20
		if err := r.Updated(ctx, row, false); err != nil {
			t.Fatal(err)
		}
		expect("interval shortened", 30*time.Minute, false)

		fast := add("http", 20, `{"url":"http://ok"}`)
		add("http", 20, `{"url":"http://hangs"}`)
		expect("one check hangs, others complete", time.Hour, false)
		r.Remove(fast.ID)
		expect("only the hanging check is left", 5*time.Minute, true)
		close(release)
	})
}
