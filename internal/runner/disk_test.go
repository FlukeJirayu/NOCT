package runner

import (
	"path/filepath"
	"runtime"
	"testing"
	"testing/synctest"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/store"
)

// With the default single retry, a disk over its threshold queues an alert on the second round.
func TestDiskAlertsOnSecondRound(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("disk monitors need Linux or macOS")
	}
	path := filepath.Join(t.TempDir(), "t.db")
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		st, r, w, _ := boot(t, path)
		channel, err := st.CreateNotification(ctx, store.CreateNotificationParams{Name: "d", Type: "discord", Config: "{}"})
		if err != nil {
			t.Fatal(err)
		}
		row, err := st.CreateMonitor(ctx, store.CreateMonitorParams{Name: "disk", Type: "disk", IntervalS: 60, TimeoutS: 10, Retries: 1, Status: "pending", Tags: "[]", Config: `{"path":"/","threshold":1}`})
		if err != nil {
			t.Fatal(err)
		}
		if err := st.AddMonitorNotification(ctx, store.AddMonitorNotificationParams{MonitorID: row.ID, NotificationID: channel.ID}); err != nil {
			t.Fatal(err)
		}
		if err := r.Added(row); err != nil {
			t.Fatal(err)
		}
		for round, want := range []struct {
			status string
			alerts int
		}{{"pending", 0}, {"down", 1}} {
			time.Sleep(time.Second + time.Duration(round)*time.Minute)
			synctest.Wait()
			if err := w.Sync(); err != nil {
				t.Fatal(err)
			}
			var status string
			var beats, alerts int
			if err := st.R.QueryRow("SELECT status, (SELECT count(*) FROM heartbeats_raw), (SELECT count(*) FROM notify_jobs) FROM monitors").Scan(&status, &beats, &alerts); err != nil {
				t.Fatal(err)
			}
			if status == "up" {
				t.Skip("/ is at most 1% full")
			}
			if status != want.status || beats != round+1 || alerts != want.alerts {
				t.Errorf("round %d: %s, %d beats, %d alerts; want %s, %d alerts", round+1, status, beats, alerts, want.status, want.alerts)
			}
		}
	})
}
