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

// An edit that only turns the cert option on keeps a down monitor down, without a second
// down alert, and the next beat already carries the option. An edit that resets starts over.
func TestCertOptionKeepsOutage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		st, err := store.Open(ctx, filepath.Join(t.TempDir(), "t.db"))
		if err != nil {
			t.Fatal(err)
		}
		log := slog.New(slog.NewTextHandler(io.Discard, nil))
		w := stats.NewWriter(st, log, nil)
		go w.Run()
		r := New(ctx, st, w, func(context.Context, check.Config, time.Duration) check.Result {
			return check.Result{Cert: &check.Cert{ExpiresAt: time.Now().Add(5 * 24 * time.Hour), Fingerprint: "aa"}}
		}, log)
		if err := r.Start(); err != nil {
			t.Fatal(err)
		}
		defer func() { cancel(); r.Wait(); w.Close(); _ = st.Close() }()
		row, err := st.CreateMonitor(ctx, store.CreateMonitorParams{Name: "x", Type: "http", IntervalS: 60, TimeoutS: 10, Retries: 2, Status: "pending", Tags: "[]", Config: `{"url":"https://x"}`})
		if err != nil {
			t.Fatal(err)
		}
		n, _ := st.CreateNotification(ctx, store.CreateNotificationParams{Name: "d", Type: "discord", Config: "{}"})
		_ = st.AddMonitorNotification(ctx, store.AddMonitorNotificationParams{MonitorID: row.ID, NotificationID: n.ID})
		if err := r.Added(row); err != nil {
			t.Fatal(err)
		}
		expect := func(what, status string, down, cert, changes int) {
			t.Helper()
			synctest.Wait()
			if err := w.Sync(); err != nil {
				t.Fatal(err)
			}
			var got [3]int
			if err := st.R.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM notify_jobs WHERE payload LIKE '%monitor.down%'),
				(SELECT count(*) FROM notify_jobs WHERE payload LIKE '%cert.expiring%'), (SELECT count(*) FROM status_changes)`).Scan(&got[0], &got[1], &got[2]); err != nil {
				t.Fatal(err)
			}
			if m, err := st.GetMonitor(ctx, row.ID); err != nil || m.Status != status || got != [3]int{down, cert, changes} {
				t.Errorf("%s: status %q, down/cert/changes %v, err %v; want %q %v", what, m.Status, got, err, status, [3]int{down, cert, changes})
			}
		}
		time.Sleep(3 * time.Minute)
		expect("three failures", "down", 1, 0, 1)

		row.Config = `{"url":"https://x","certExpiryAlert":true}`
		if err := r.Updated(ctx, row, false); err != nil {
			t.Fatal(err)
		}
		expect("option on", "down", 1, 0, 1)
		time.Sleep(3 * time.Minute)
		expect("option on, later", "down", 1, 1, 1)

		row.Config = `{"url":"https://y","certExpiryAlert":true}`
		if err := r.Updated(ctx, row, true); err != nil {
			t.Fatal(err)
		}
		expect("new target", "pending", 1, 1, 2)
		time.Sleep(3 * time.Minute)
		expect("new target, later", "down", 2, 1, 3)
	})
}
