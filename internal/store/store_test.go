package store

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func openTest(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.db")
	s, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, path
}

func TestOpen(t *testing.T) {
	s, path := openTest(t)
	ctx := context.Background()

	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("db file mode = %v, want 0600", fi.Mode().Perm())
	}

	for pragma, want := range map[string]string{"journal_mode": "wal", "auto_vacuum": "2", "foreign_keys": "1"} {
		var got string
		if err := s.W.QueryRowContext(ctx, "PRAGMA "+pragma).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("PRAGMA %s = %q, want %q", pragma, got, want)
		}
	}

	if _, err := s.R.ExecContext(ctx, "DELETE FROM users"); err == nil {
		t.Error("reader pool accepted a write")
	}

	// Reopening runs migrations again as a no-op.
	_ = s.Close()
	s2, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	_ = s2.Close()
}

func TestMonitorIDNotReused(t *testing.T) {
	s, _ := openTest(t)
	ctx := context.Background()
	create := func() int64 {
		m, err := s.CreateMonitor(ctx, CreateMonitorParams{
			Name: "x", Type: "http", IntervalS: 60, TimeoutS: 10, Retries: 1,
			Status: "pending", Tags: "[]", Config: `{"url":"https://example.com"}`,
		})
		if err != nil {
			t.Fatal(err)
		}
		return m.ID
	}
	first := create()
	if n, err := s.DeleteMonitor(ctx, first); err != nil || n != 1 {
		t.Fatalf("delete: n=%d err=%v", n, err)
	}
	if second := create(); second == first {
		t.Errorf("id %d reused after delete; orphaned history would attach to the new monitor", first)
	}
}

func TestMonitorNotificationsCascade(t *testing.T) {
	s, _ := openTest(t)
	ctx := context.Background()
	m, err := s.CreateMonitor(ctx, CreateMonitorParams{Name: "x", Type: "tcp", IntervalS: 60, TimeoutS: 10, Status: "pending", Tags: "[]", Config: "{}"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.W.ExecContext(ctx, `INSERT INTO notifications (name, type, is_default, config, created_at) VALUES ('n', 'discord', 0, '{}', 0)`); err != nil {
		t.Fatal(err)
	}
	if err := s.AddMonitorNotification(ctx, AddMonitorNotificationParams{MonitorID: m.ID, NotificationID: 1}); err != nil {
		t.Fatal(err)
	}
	if err := s.AddMonitorNotification(ctx, AddMonitorNotificationParams{MonitorID: m.ID, NotificationID: 99}); err == nil {
		t.Error("foreign key not enforced for unknown notification")
	}
	if _, err := s.DeleteMonitor(ctx, m.ID); err != nil {
		t.Fatal(err)
	}
	ids, err := s.ListMonitorNotificationIDs(ctx, m.ID)
	if err != nil || len(ids) != 0 {
		t.Errorf("links after delete = %v, err %v", ids, err)
	}
}

func TestRollupUpsert(t *testing.T) {
	s, _ := openTest(t)
	ctx := context.Background()
	ms := func(v float64) *float64 { return &v }

	// up 100ms, down, up 300ms, maintenance, up 200ms
	beats := []UpsertRollup10mParams{
		{Up: 1, Ms: ms(100)},
		{Down: 1},
		{Up: 1, Ms: ms(300)},
		{Maintenance: 1},
		{Up: 1, Ms: ms(200)},
	}
	for _, b := range beats {
		b.MonitorID, b.Bucket = 1, 600_000
		if err := s.UpsertRollup10m(ctx, b); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := s.ListRollup10m(ctx, ListRollup10mParams{MonitorID: 1, Bucket: 0, Bucket_2: 1 << 50, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
	r := rows[0]
	if r.Up != 3 || r.Down != 1 || r.Maintenance != 1 {
		t.Errorf("counts up=%d down=%d maint=%d, want 3/1/1", r.Up, r.Down, r.Maintenance)
	}
	if r.AvgMs == nil || *r.AvgMs != 200 || r.MinMs == nil || *r.MinMs != 100 || r.MaxMs == nil || *r.MaxMs != 300 {
		t.Errorf("avg/min/max = %v/%v/%v, want 200/100/300", deref(r.AvgMs), deref(r.MinMs), deref(r.MaxMs))
	}

	// A bucket with only down beats keeps null response stats.
	if err := s.UpsertRollup10m(ctx, UpsertRollup10mParams{MonitorID: 2, Bucket: 0, Down: 1}); err != nil {
		t.Fatal(err)
	}
	rows, _ = s.ListRollup10m(ctx, ListRollup10mParams{MonitorID: 2, Bucket: 0, Bucket_2: 1, Limit: 1})
	if len(rows) != 1 || rows[0].AvgMs != nil || rows[0].MinMs != nil {
		t.Errorf("down-only bucket = %+v, want null stats", rows)
	}
}

func TestLatestQueriesEmpty(t *testing.T) {
	s, _ := openTest(t)
	if _, err := s.LatestHeartbeat(context.Background(), 1); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("LatestHeartbeat on empty = %v, want sql.ErrNoRows", err)
	}
}

func deref[T any](p *T) any {
	if p == nil {
		return nil
	}
	return *p
}
