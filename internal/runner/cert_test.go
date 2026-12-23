package runner

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/check"
	"github.com/FlukeJirayu/NOCT/internal/stats"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

// The certExpiryAlert flag in the stored config reaches the writer: on, a cert 5 days
// from expiry queues one alert; off, none.
func TestCertAlertFromConfig(t *testing.T) {
	for _, tc := range []struct {
		config string
		want   int
	}{
		{`{"url":"https://x","certExpiryAlert":true}`, 1},
		{`{"url":"https://x"}`, 0},
	} {
		ctx, cancel := context.WithCancel(context.Background())
		st, err := store.Open(ctx, filepath.Join(t.TempDir(), "t.db"))
		if err != nil {
			t.Fatal(err)
		}
		log := slog.New(slog.NewTextHandler(io.Discard, nil))
		w := stats.NewWriter(st, log, nil)
		go w.Run()
		fake := func(context.Context, check.Config, time.Duration) check.Result {
			ms := 5
			return check.Result{OK: true, ResponseMs: &ms, Cert: &check.Cert{ExpiresAt: time.Now().Add(5 * 24 * time.Hour), Fingerprint: "aa"}}
		}
		r := New(ctx, st, w, fake, log)
		if err := r.Start(); err != nil {
			t.Fatal(err)
		}
		row, err := st.CreateMonitor(ctx, store.CreateMonitorParams{Name: "x", Type: "http", IntervalS: 60, TimeoutS: 10, Status: "pending", Tags: "[]", Config: tc.config})
		if err != nil {
			t.Fatal(err)
		}
		n, _ := st.CreateNotification(ctx, store.CreateNotificationParams{Name: "d", Type: "discord", Config: "{}"})
		_ = st.AddMonitorNotification(ctx, store.AddMonitorNotificationParams{MonitorID: row.ID, NotificationID: n.ID})
		if err := r.Added(row); err != nil {
			t.Fatal(err)
		}
		// The beat and its cert alert commit in one transaction, so once the beat is there
		// the alert is too, or never comes.
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			if err := w.Sync(); err != nil {
				t.Fatal(err)
			}
			if _, err := store.New(st.R).LatestHeartbeat(ctx, row.ID); err == nil {
				break
			} else if time.Now().After(deadline) {
				t.Fatalf("no heartbeat: %v", err)
			}
		}
		var got int
		_ = st.R.QueryRowContext(ctx, "SELECT count(*) FROM notify_jobs WHERE payload LIKE '%cert.expiring%'").Scan(&got)
		if got != tc.want {
			t.Errorf("%s: %d cert jobs, want %d", tc.config, got, tc.want)
		}
		cancel()
		r.Wait()
		w.Close()
		_ = st.Close()
	}
}
