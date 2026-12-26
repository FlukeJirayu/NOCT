package stats

import (
	"context"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/store"
)

// A clock set back during an outage must not give a negative length.
func TestDockerDowntimeNotNegative(t *testing.T) {
	ctx := context.Background()
	st := open(t, filepath.Join(t.TempDir(), "t.db"))
	defer func() { _ = st.Close() }()
	m, err := st.CreateMonitor(ctx, store.CreateMonitorParams{Name: "web", Type: "docker", IntervalS: 60, TimeoutS: 10, Status: "up", Tags: "[]", Config: "{}"})
	if err != nil {
		t.Fatal(err)
	}
	n, err := st.CreateNotification(ctx, store.CreateNotificationParams{Name: "c", Type: "webhook", Config: "{}"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AddMonitorNotification(ctx, store.AddMonitorNotificationParams{MonitorID: m.ID, NotificationID: n.ID}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	run(st,
		Beat{Time: now, DockerDownSince: now, DockerMonitors: []int64{m.ID}},
		Beat{Time: now.Add(time.Second), DockerUpSince: now.Add(-5 * time.Second)})
	var jobs, down int
	if err := st.R.QueryRowContext(ctx, "SELECT count(*), max(json_extract(payload, '$.downtimeSeconds')) FROM notify_jobs").Scan(&jobs, &down); err != nil {
		t.Fatal(err)
	}
	if jobs != 2 || down != 0 {
		t.Errorf("%d alerts, downtime %d s; want 2 and 0", jobs, down)
	}
}

// While the database fails, beats are dropped to save memory, but not the news that Docker is
// back: nobody repeats it.
func TestTrimKeepsDockerBack(t *testing.T) {
	now := time.Now()
	w := NewWriter(nil, slog.New(slog.DiscardHandler), nil)
	kept := w.trim([]Beat{{DockerUpSince: now}, {DockerDownSince: now}, {MonitorID: 1}, {MonitorID: 2}}, 2)
	if len(kept) != 2 || kept[0].DockerUpSince.IsZero() || kept[1].MonitorID != 2 {
		t.Errorf("kept %+v, want that Docker is back and the last beat", kept)
	}
}
