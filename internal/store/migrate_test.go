package store

import (
	"context"
	"database/sql"
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"
)

// The rebuilds of monitors in 00002, 00007, 00009 and 00011 must keep rows, links, cert alerts and the id counter.
func TestDockerTypeMigrationKeepsData(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "m.db")

	// A database at version 1 with a deleted monitor (id 2) and a live one with links.
	db, err := open(path, "_txlock=immediate", "auto_vacuum(incremental)", "foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	sub, _ := fs.Sub(migrations, "migrations")
	p, err := goose.NewProvider(goose.DialectSQLite3, db, sub)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.UpTo(ctx, 1); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO monitors (name, type, interval_s, timeout_s, retries, resend_every, upside_down, status, tags, config, push_token, created_at, updated_at)
			VALUES ('a', 'http', 60, 10, 0, 0, 0, 'up', '[]', '{}', NULL, 1, 1), ('b', 'push', 60, 10, 0, 0, 0, 'up', '[]', '{}', 'tok', 1, 1)`,
		`DELETE FROM monitors WHERE id = 2`,
		`INSERT INTO notifications (name, type, is_default, config, created_at) VALUES ('n', 'discord', 0, '{}', 1)`,
		`INSERT INTO monitor_notifications VALUES (1, 1)`,
		`INSERT INTO cert_alerts_sent VALUES (1, 21, 'fp')`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	_ = db.Close()

	st, err := Open(ctx, path) // runs 00002 and later
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	count := func(q string) (n int) {
		if err := st.W.QueryRowContext(ctx, q).Scan(&n); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return n
	}
	if n := count("SELECT count(*) FROM monitors WHERE id = 1 AND name = 'a'"); n != 1 {
		t.Error("monitor row lost")
	}
	if n := count("SELECT count(*) FROM monitor_notifications"); n != 1 {
		t.Error("monitor_notifications link lost (cascade during the rebuild?)")
	}
	if n := count("SELECT count(*) FROM cert_alerts_sent"); n != 1 {
		t.Error("cert_alerts_sent row lost")
	}
	if n := count("SELECT seq FROM sqlite_sequence WHERE name = 'monitors'"); n != 2 {
		t.Errorf("monitors seq = %d, want 2 (deleted id must not be reused)", n)
	}
	if n := count("PRAGMA foreign_keys"); n != 1 {
		t.Errorf("foreign_keys = %d, want 1 after the migration", n)
	}
	if n := count("SELECT count(*) FROM pragma_foreign_key_check"); n != 0 {
		t.Errorf("%d foreign key violations", n)
	}
	res, err := st.W.ExecContext(ctx, `INSERT INTO monitors (name, type, interval_s, timeout_s, retries, resend_every, upside_down, status, tags, config, created_at, updated_at)
		VALUES ('d', 'docker', 60, 10, 0, 0, 0, 'pending', '[]', '{"container":"web"}', 1, 1)`)
	if err != nil {
		t.Fatalf("docker type rejected after migration: %v", err)
	}
	if id, _ := res.LastInsertId(); id != 3 {
		t.Errorf("new id = %d, want 3", id)
	}
	if _, err := st.W.ExecContext(ctx, "UPDATE monitors SET type = 'memory' WHERE id = 3"); err != nil {
		t.Errorf("memory type rejected after migration: %v", err)
	}
	if _, err := st.W.ExecContext(ctx, "DELETE FROM monitors WHERE id = 1"); err != nil {
		t.Fatal(err)
	}
	if n := count("SELECT count(*) FROM monitor_notifications"); n != 0 {
		t.Error("ON DELETE CASCADE no longer works after the rebuild")
	}
}

// With every monitor deleted there are no rows to copy; the counter must still carry over.
func TestDockerTypeMigrationEmptyTable(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "m.db")
	db, err := open(path, "_txlock=immediate", "auto_vacuum(incremental)", "foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	sub, _ := fs.Sub(migrations, "migrations")
	p, _ := goose.NewProvider(goose.DialectSQLite3, db, sub)
	if _, err := p.UpTo(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO monitors (name, type, interval_s, timeout_s, retries, resend_every, upside_down, status, tags, config, created_at, updated_at)
		VALUES ('a', 'http', 60, 10, 0, 0, 0, 'up', '[]', '{}', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM monitors`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	st, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	res, err := st.W.ExecContext(ctx, `INSERT INTO monitors (name, type, interval_s, timeout_s, retries, resend_every, upside_down, status, tags, config, created_at, updated_at)
		VALUES ('b', 'http', 60, 10, 0, 0, 0, 'up', '[]', '{}', 1, 1)`)
	if err != nil {
		t.Fatal(err)
	}
	if id, _ := res.LastInsertId(); id != 2 {
		t.Errorf("new id = %d, want 2", id)
	}
}

// 00004 turns the single container of each docker monitor into a one-item list.
func TestDockerContainersMigration(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "m.db")
	db, err := open(path, "_txlock=immediate", "auto_vacuum(incremental)", "foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	sub, _ := fs.Sub(migrations, "migrations")
	p, _ := goose.NewProvider(goose.DialectSQLite3, db, sub)
	if _, err := p.UpTo(ctx, 3); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO monitors (name, type, interval_s, timeout_s, retries, resend_every, upside_down, status, tags, config, created_at, updated_at)
		VALUES ('d', 'docker', 60, 10, 0, 0, 0, 'up', '[]', '{"container":"web"}', 1, 1), ('t', 'tcp', 60, 10, 0, 0, 0, 'up', '[]', '{"host":"a","port":1}', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	st, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	for name, want := range map[string]string{"d": `{"containers":["web"]}`, "t": `{"host":"a","port":1}`} {
		var got string
		if err := st.R.QueryRowContext(ctx, "SELECT config FROM monitors WHERE name = ?", name).Scan(&got); err != nil || got != want {
			t.Errorf("%s config = %s %v, want %s", name, got, err, want)
		}
	}
}

// 00005 only adds tables and 00006 an index: monitors, heartbeats and changes stay.
func TestMemoryMigrationKeepsData(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "m.db")
	db, err := open(path, "_txlock=immediate", "auto_vacuum(incremental)", "foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	sub, _ := fs.Sub(migrations, "migrations")
	p, _ := goose.NewProvider(goose.DialectSQLite3, db, sub)
	if _, err := p.UpTo(ctx, 4); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO monitors (name, type, interval_s, timeout_s, retries, resend_every, upside_down, status, tags, config, created_at, updated_at)
			VALUES ('a', 'http', 60, 10, 0, 0, 0, 'up', '[]', '{}', 1, 1)`,
		`INSERT INTO heartbeats_raw VALUES (1, 1, 'up', 1, NULL, 0, 0)`,
		`INSERT INTO status_changes VALUES (1, 1, 'up', NULL, NULL)`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	_ = db.Close()
	st, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	var monitors, beats, changes, memory int
	if err := st.R.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM monitors), (SELECT count(*) FROM heartbeats_raw), (SELECT count(*) FROM status_changes), (SELECT count(*) FROM memory_raw)`).Scan(&monitors, &beats, &changes, &memory); err != nil || monitors != 1 || beats != 1 || changes != 1 || memory != 0 {
		t.Errorf("monitors %d, heartbeats %d, changes %d, memory %d (%v); want 1, 1, 1, 0", monitors, beats, changes, memory, err)
	}
}

// 00008 marks the monitors the auto-monitor made before the column existed, and only those.
func TestAutoContainersMigration(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "m.db")
	db, err := open(path, "_txlock=immediate", "auto_vacuum(incremental)", "foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	sub, _ := fs.Sub(migrations, "migrations")
	p, _ := goose.NewProvider(goose.DialectSQLite3, db, sub)
	if _, err := p.UpTo(ctx, 7); err != nil {
		t.Fatal(err)
	}
	const auto = `["docker","auto"]`
	for _, m := range []struct {
		name, typ, tags, config string
		updated                 int
	}{
		{"ci-job-1", "docker", auto, `{"containers":["ci-job-1"]}`, 1}, // the only auto-created one
		{"edited", "docker", auto, `{"containers":["edited"]}`, 2},
		{"by-hand", "docker", `[]`, `{"containers":["by-hand"]}`, 1},
		{"unseen", "docker", auto, `{"containers":["unseen"]}`, 1},
		{"renamed", "docker", auto, `{"containers":["ci-job-1"]}`, 1},
		{"group", "docker", auto, `{"containers":["group","by-hand"]}`, 1},
		{"site", "http", auto, `{"url":"http://site"}`, 1},
	} {
		if _, err := db.ExecContext(ctx, `INSERT INTO monitors (name, type, interval_s, timeout_s, retries, resend_every, upside_down, status, tags, config, created_at, updated_at)
			VALUES (?, ?, 60, 10, 1, 0, 0, 'down', ?, ?, 1, ?)`, m.name, m.typ, m.tags, m.config, m.updated); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{
		`INSERT INTO docker_seen VALUES ('', 1), ('ci-job-1', 1), ('edited', 1), ('by-hand', 1), ('renamed', 1), ('group', 1), ('site', 1)`,
		`INSERT INTO notifications (name, type, is_default, config, created_at) VALUES ('n', 'discord', 0, '{}', 1)`,
		`INSERT INTO monitor_notifications VALUES (1, 1)`,
		`INSERT INTO heartbeats_raw VALUES (1, 1, 'down', 1, NULL, 0, 0)`,
		`INSERT INTO status_changes VALUES (1, 1, 'down', NULL, NULL)`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	_ = db.Close()

	st, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	rows, err := st.ListMonitors(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var marked []string
	for _, m := range rows {
		if m.AutoContainers != nil {
			marked = append(marked, m.Name)
		}
	}
	if len(rows) != 7 || !slices.Equal(marked, []string{"ci-job-1"}) {
		t.Errorf("%d monitors, auto-created %v; want 7, [ci-job-1]", len(rows), marked)
	}
	if m := rows[0]; m.Status != "down" || m.Config != `{"containers":["ci-job-1"]}` || m.Tags != auto || m.UpdatedAt != 1 || m.AutoContainers == nil || *m.AutoContainers != `["ci-job-1"]` {
		t.Errorf("monitor changed by the migration: %+v", m)
	}
	var links, beats, changes, seen int
	if err := st.R.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM monitor_notifications), (SELECT count(*) FROM heartbeats_raw), (SELECT count(*) FROM status_changes), (SELECT count(*) FROM docker_seen)`).Scan(&links, &beats, &changes, &seen); err != nil || links != 1 || beats != 1 || changes != 1 || seen != 7 {
		t.Errorf("links %d, heartbeats %d, changes %d, seen %d (%v); want 1, 1, 1, 7", links, beats, changes, seen, err)
	}
}

// 00012 makes incidents from the changes so far, and leaves those changes as they were.
func TestIncidentsMigrationBackfill(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "m.db")
	db, err := open(path, "_txlock=immediate", "auto_vacuum(incremental)", "foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	sub, _ := fs.Sub(migrations, "migrations")
	p, _ := goose.NewProvider(goose.DialectSQLite3, db, sub)
	if _, err := p.UpTo(ctx, 11); err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	for _, name := range []string{"ongoing", "flapping", "deleted", "purged", "stopped", "healthy", "same time"} {
		exec(`INSERT INTO monitors (name, type, interval_s, timeout_s, retries, resend_every, upside_down, status, tags, config, created_at, updated_at)
			VALUES (?, 'http', 60, 10, 0, 0, 0, 'up', '[]', '{}', 1, 1)`, name)
	}
	exec(`INSERT INTO notifications (name, type, is_default, config, created_at) VALUES ('n', 'webhook', 0, '{}', 1)`)
	exec(`INSERT INTO notify_jobs (notification_id, payload, attempts, next_attempt_at, created_at) VALUES (1, '{}', 0, 1, 1)`)
	for _, c := range []struct {
		monitor, time int
		status        string
	}{
		{1, 10, "up"}, {1, 50, "down"}, // a restart adds no change
		{2, 11, "down"}, {2, 12, "up"}, {2, 13, "down"}, {2, 14, "up"},
		{3, 15, "down"}, {3, 16, "up"},
		{4, 17, "up"}, {4, 18, "down"}, {4, 19, "up"}, // the down before 17 is gone
		{5, 20, "down"}, {5, 21, "paused"}, {5, 22, "pending"}, {5, 23, "down"}, {5, 24, "down"}, {5, 25, "pending"}, {5, 26, "some new status"},
		{6, 27, "up"},
		{7, 30, "down"}, {7, 30, "up"}, {7, 30, "down"},
	} {
		exec(`INSERT INTO status_changes VALUES (?, ?, ?, NULL, ?)`, c.monitor, c.time, c.status, c.status+" message")
	}
	exec(`DELETE FROM monitors WHERE id = 3`)
	_ = db.Close()

	st, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	for q, want := range map[string]string{
		`SELECT group_concat(monitor_id || ':' || started_at || '-' || coalesce(ended_at, ''), ' ' ORDER BY monitor_id, id) FROM incidents`: "1:50- 2:11-12 2:13-14 4:18-19 5:20-21 5:23-25 7:30-30 7:30-",
		`SELECT count(*) FROM incidents WHERE cause != 'down message' OR alerts_recorded != 0 OR end_reason IS NOT NULL`:                    "0",
		`SELECT count(*) FROM (SELECT started_at, lag(started_at) OVER (ORDER BY id) AS prior FROM incidents) WHERE prior > started_at`:     "0", // ids follow time
		`SELECT count(*) FROM status_changes`: "22",
		`SELECT (SELECT count(*) FROM monitors) || ' ' || (SELECT count(*) FROM notifications) || ' ' || (SELECT count(*) FROM notify_jobs)`: "6 1 1",
	} {
		var got string
		if err := st.W.QueryRowContext(ctx, q).Scan(&got); err != nil || got != want {
			t.Errorf("%s\n got %s (%v)\nwant %s", q, got, err, want)
		}
	}
}

// 00013 rebuilds notifications: channels, their links, queued alerts and the id counter must survive.
func TestNtfyTypeMigrationKeepsData(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "m.db")
	db, err := open(path, "_txlock=immediate", "auto_vacuum(incremental)", "foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	sub, _ := fs.Sub(migrations, "migrations")
	p, _ := goose.NewProvider(goose.DialectSQLite3, db, sub)
	if _, err := p.UpTo(ctx, 12); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO monitors (name, type, interval_s, timeout_s, retries, resend_every, upside_down, status, tags, config, created_at, updated_at)
			VALUES ('m', 'http', 60, 10, 0, 0, 0, 'up', '[]', '{}', 1, 1)`,
		`INSERT INTO notifications (name, type, is_default, config, created_at, last_error, last_error_at)
			VALUES ('team', 'webhook', 1, '{"url":"http://127.0.0.1"}', 1001, 'timeout', 1002), ('gone', 'discord', 0, '{}', 1, NULL, NULL)`,
		`DELETE FROM notifications WHERE id = 2`,
		`INSERT INTO monitor_notifications VALUES (1, 1)`,
		`INSERT INTO notify_jobs (notification_id, payload, attempts, next_attempt_at, created_at) VALUES (1, '{"event":"test"}', 2, 3, 4)`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	_ = db.Close()

	st, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	check := func(q, want string) {
		t.Helper()
		var got string
		if err := st.W.QueryRowContext(ctx, q).Scan(&got); err != nil || got != want {
			t.Errorf("%s = %s (%v), want %s", q, got, err, want)
		}
	}
	check(`SELECT json_group_array(json_array(id, name, type, is_default, config, created_at, last_error, last_error_at)) FROM notifications`,
		`[[1,"team","webhook",1,"{\"url\":\"http://127.0.0.1\"}",1001,"timeout",1002]]`)
	check(`SELECT json_group_array(json_array(monitor_id, notification_id)) FROM monitor_notifications`, `[[1,1]]`)
	check(`SELECT json_group_array(json_array(id, notification_id, payload, attempts, next_attempt_at, created_at)) FROM notify_jobs`, `[[1,1,"{\"event\":\"test\"}",2,3,4]]`)
	check(`SELECT seq FROM sqlite_sequence WHERE name = 'notifications'`, "2") // a deleted id is not reused
	check(`PRAGMA foreign_keys`, "1")
	check(`SELECT count(*) FROM pragma_foreign_key_check`, "0")

	insert := `INSERT INTO notifications (name, type, is_default, config, created_at) VALUES ('n', ?, 0, '{}', 1)`
	if _, err := st.W.ExecContext(ctx, insert, "ntfy"); err != nil {
		t.Errorf("ntfy rejected after the migration: %v", err)
	}
	if _, err := st.W.ExecContext(ctx, insert, "nope"); err == nil {
		t.Error("unknown type accepted after the migration")
	}
	if _, err := st.W.ExecContext(ctx, "DELETE FROM notifications WHERE id = 1"); err != nil {
		t.Fatal(err)
	}
	check(`SELECT (SELECT count(*) FROM monitor_notifications) || ' ' || (SELECT count(*) FROM notify_jobs)`, "0 0") // still cascades
}

var (
	sqlNoise  = regexp.MustCompile(`--[^\n]*|[\s"]+`)
	typeCheck = regexp.MustCompile(`CHECK\(typeIN\([^)]*\)\)`)
)

// monitorsSchema is the SQL of the monitors table, its indexes and triggers, without
// comments, spaces and the list of allowed types.
func monitorsSchema(t *testing.T, db *sql.DB) string {
	t.Helper()
	var s string
	if err := db.QueryRowContext(t.Context(), "SELECT group_concat(sql, char(10)) FROM (SELECT sql FROM sqlite_master WHERE tbl_name = 'monitors' ORDER BY name)").Scan(&s); err != nil {
		t.Fatal(err)
	}
	return typeCheck.ReplaceAllString(sqlNoise.ReplaceAllString(s, ""), "")
}

// 00009 and 00011 rebuild monitors again: every column, link and history row must survive.
func TestTypeMigrationsKeepData(t *testing.T) {
	t.Run("metric", func(t *testing.T) { testTypeMigration(t, 8, "metric") })
	t.Run("disk", func(t *testing.T) { testTypeMigration(t, 9, "disk") })
}

// testTypeMigration upgrades a filled database from version from; typ is the type that adds.
func testTypeMigration(t *testing.T, from int64, typ string) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "m.db")
	db, err := open(path, "_txlock=immediate", "auto_vacuum(incremental)", "foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	sub, _ := fs.Sub(migrations, "migrations")
	p, _ := goose.NewProvider(goose.DialectSQLite3, db, sub)
	if _, err := p.UpTo(ctx, from); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		// Every column has its own value, so a shifted copy shows.
		`INSERT INTO monitors (name, type, interval_s, retry_interval_s, timeout_s, retries, resend_every, upside_down, status, tags, config, push_token, cert_expires_at, cert_issuer, created_at, updated_at, auto_containers)
			VALUES ('web', 'docker', 61, 31, 11, 2, 3, 1, 'down', '["t"]', '{"containers":["web"]}', 'tok', 1001, 'ca', 1002, 1003, '["web"]')`,
		`INSERT INTO monitors (name, type, interval_s, timeout_s, retries, resend_every, upside_down, status, tags, config, created_at, updated_at)
			VALUES ('gone', 'http', 60, 10, 0, 0, 0, 'up', '[]', '{}', 1, 1)`,
		`DELETE FROM monitors WHERE id = 2`,
		`INSERT INTO notifications (name, type, is_default, config, created_at) VALUES ('n', 'discord', 0, '{}', 1)`,
		`INSERT INTO monitor_notifications VALUES (1, 1)`,
		`INSERT INTO cert_alerts_sent VALUES (1, 21, 'fp')`,
		`INSERT INTO heartbeats_raw VALUES (1, 1, 'down', 1, NULL, 0, 0)`,
		`INSERT INTO status_changes VALUES (1, 1, 'down', NULL, NULL)`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	const all = `SELECT json_array(id, name, type, interval_s, retry_interval_s, timeout_s, retries, resend_every, upside_down, status, tags, config, push_token, cert_expires_at, cert_issuer, created_at, updated_at, auto_containers) FROM monitors`
	var before, after string
	if err := db.QueryRowContext(ctx, all).Scan(&before); err != nil {
		t.Fatal(err)
	}
	schema := strings.TrimSuffix(monitorsSchema(t, db), ")") + ",pinnedINTEGERNOTNULLDEFAULT0)" // 00015
	_ = db.Close()

	st, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	if err := st.W.QueryRowContext(ctx, all).Scan(&after); err != nil || after != before {
		t.Errorf("monitor after the migration = %s (%v), want %s", after, err, before)
	}
	if got := monitorsSchema(t, st.W); got != schema {
		t.Errorf("schema after the migration =\n%s\nwant\n%s", got, schema)
	}
	const linked = `SELECT (SELECT count(*) FROM monitor_notifications) || ' ' || (SELECT count(*) FROM cert_alerts_sent) || ' ' || (SELECT count(*) FROM heartbeats_raw) || ' ' || (SELECT count(*) FROM status_changes)`
	for q, want := range map[string]string{
		linked: "1 1 1 1",
		"SELECT seq FROM sqlite_sequence WHERE name = 'monitors'": "2", // a deleted id is not reused
		"PRAGMA foreign_keys":                           "1",
		"SELECT count(*) FROM pragma_foreign_key_check": "0",
	} {
		var got string
		if err := st.W.QueryRowContext(ctx, q).Scan(&got); err != nil || got != want {
			t.Errorf("%s = %s (%v), want %s", q, got, err, want)
		}
	}
	insert := `INSERT INTO monitors (name, type, interval_s, timeout_s, retries, resend_every, upside_down, status, tags, config, created_at, updated_at)
		VALUES ('m', ?, 60, 10, 0, 0, 0, 'pending', '[]', '{}', 1, 1)`
	if _, err := st.W.ExecContext(ctx, insert, typ); err != nil {
		t.Errorf("%s type rejected after migration: %v", typ, err)
	}
	if _, err := st.W.ExecContext(ctx, insert, "nope"); err == nil {
		t.Error("unknown type accepted after migration")
	}
	if _, err := st.W.ExecContext(ctx, "DELETE FROM monitors WHERE id = 1"); err != nil {
		t.Fatal(err)
	}
	var links int
	if err := st.W.QueryRowContext(ctx, "SELECT count(*) FROM monitor_notifications").Scan(&links); err != nil || links != 0 {
		t.Errorf("%d links left (%v): ON DELETE CASCADE no longer works after the rebuild", links, err)
	}
}

// 00018 adds docker_outage; the data of an existing install stays, and a deleted channel takes
// its row along.
func TestDockerOutageMigration(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "m.db")
	db, err := open(path, "_txlock=immediate", "auto_vacuum(incremental)", "foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	sub, _ := fs.Sub(migrations, "migrations")
	p, _ := goose.NewProvider(goose.DialectSQLite3, db, sub)
	if _, err := p.UpTo(ctx, 17); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO monitors (name, type, interval_s, timeout_s, retries, resend_every, upside_down, status, tags, config, created_at, updated_at)
			VALUES ('web', 'docker', 60, 10, 1, 0, 0, 'up', '[]', '{"containers":["web"]}', 1, 1)`,
		`INSERT INTO notifications (name, type, is_default, config, created_at) VALUES ('n', 'discord', 0, '{}', 1)`,
		`INSERT INTO monitor_notifications VALUES (1, 1)`,
		`INSERT INTO notify_jobs (notification_id, payload, attempts, next_attempt_at, created_at) VALUES (1, '{}', 0, 1, 1)`,
		`INSERT INTO heartbeats_raw VALUES (1, 1, 'up', 1, NULL, 0, 0)`,
		`INSERT INTO status_changes VALUES (1, 1, 'up', NULL, NULL)`,
		`INSERT INTO heartbeats_10m VALUES (1, 600000, 5, 2, 1, 12.5, 10, 20)`,
		`INSERT INTO heartbeats_1h VALUES (1, 3600000, 6, 3, 1, 13.5, 11, 21)`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	_ = db.Close()

	st, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	expect := func(query, want string) {
		t.Helper()
		var got string
		if err := st.W.QueryRowContext(ctx, query).Scan(&got); err != nil || got != want {
			t.Errorf("%s = %s (%v), want %s", query, got, err, want)
		}
	}
	for _, table := range []string{"monitors", "notifications", "monitor_notifications", "notify_jobs", "heartbeats_raw", "status_changes"} {
		expect("SELECT count(*) FROM "+table, "1")
	}
	const rollup = "SELECT json_array(monitor_id, bucket, up, down, maintenance, avg_ms, min_ms, max_ms, unknown) FROM "
	expect(rollup+"heartbeats_10m", "[1,600000,5,2,1,12.5,10,20,0]")
	expect(rollup+"heartbeats_1h", "[1,3600000,6,3,1,13.5,11,21,0]")
	expect("SELECT count(*) FROM docker_outage", "0")
	const minute = 60_000
	tell := func(what string, since, now int64, want int) {
		t.Helper()
		if told, err := st.AddDockerOutage(ctx, AddDockerOutageParams{Since: since, Now: now, MonitorIds: "[1]"}); err != nil || len(told) != want {
			t.Errorf("%s: told %v, %v; want %d channels", what, told, err, want)
		}
	}
	end := func(what string, want ...EndDockerOutageRow) {
		t.Helper()
		if told, err := st.EndDockerOutage(ctx); err != nil || !slices.Equal(told, want) {
			t.Errorf("%s: %v, %v; want %v", what, told, err, want)
		}
	}
	tell("first outage", 5, 100*minute, 1)
	if told, err := st.AddDockerOutage(ctx, AddDockerOutageParams{Since: 9, Now: 300 * minute, MonitorIds: "[2]"}); err != nil || len(told) != 0 {
		t.Errorf("about another monitor: told %v, %v; want nobody", told, err)
	}
	tell("the same one", 5, 200*minute, 0)
	end("over", EndDockerOutageRow{NotificationID: 1, Since: 5})
	end("over again")
	tell("second outage, 9 minutes after the alert", 7, 109*minute, 0)
	end("over, but nobody was told")
	tell("10 minutes after the alert", 7, 110*minute, 1)
	tell("another one, and the end of the last was never written", 9, 130*minute, 1)
	end("over", EndDockerOutageRow{NotificationID: 1, Since: 9})
	tell("after the clock was set back", 11, 50*minute, 1)
	if _, err := st.DeleteNotification(ctx, 1); err != nil {
		t.Fatal(err)
	}
	expect("SELECT count(*) FROM docker_outage", "0")
}

// 00010: keys from before scopes existed keep every column, and their full access.
func TestAPIKeyScopeMigrationKeepsKeys(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "m.db")
	db, err := open(path, "_txlock=immediate", "auto_vacuum(incremental)", "foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	sub, _ := fs.Sub(migrations, "migrations")
	p, _ := goose.NewProvider(goose.DialectSQLite3, db, sub)
	if _, err := p.UpTo(ctx, 9); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO api_keys (id, name, prefix, token_hash, created_at, expires_at, last_used_at)
		VALUES (3, 'ci', 'noct_abc', x'0102', 11, 12, 13), (5, 'never used', 'noct_def', x'0304', 21, NULL, NULL)`); err != nil {
		t.Fatal(err)
	}
	const all = `SELECT json_group_array(json_array(id, name, prefix, hex(token_hash), created_at, expires_at, last_used_at)) FROM api_keys`
	var before, after, scopes string
	if err := db.QueryRowContext(ctx, all).Scan(&before); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	st, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	if err := st.R.QueryRowContext(ctx, all).Scan(&after); err != nil || after != before {
		t.Errorf("keys after the migration = %s (%v), want %s", after, err, before)
	}
	if err := st.R.QueryRowContext(ctx, "SELECT group_concat(scope) FROM api_keys").Scan(&scopes); err != nil || scopes != "write,write" {
		t.Errorf("scopes = %s (%v), want write,write", scopes, err)
	}
	if _, err := st.W.ExecContext(ctx, "UPDATE api_keys SET scope = 'admin'"); err == nil {
		t.Error("unknown scope accepted")
	}
}

// 00014 only adds a table: monitors and what was alerted about their certificates stay, and the
// domain option of an existing monitor is not set, which means off.
func TestDomainsMigrationKeepsMonitors(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "m.db")
	db, err := open(path, "_txlock=immediate", "auto_vacuum(incremental)", "foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	sub, _ := fs.Sub(migrations, "migrations")
	p, _ := goose.NewProvider(goose.DialectSQLite3, db, sub)
	if _, err := p.UpTo(ctx, 13); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO monitors (name, type, interval_s, timeout_s, retries, resend_every, upside_down, status, tags, config, cert_expires_at, created_at, updated_at)
			VALUES ('web', 'http', 60, 10, 0, 0, 0, 'up', '[]', '{"certExpiryAlert":true,"url":"https://example.com"}', 5, 1, 1)`,
		`INSERT INTO cert_alerts_sent VALUES (1, 21, 'fp')`,
		`INSERT INTO notifications (name, type, is_default, config, created_at) VALUES ('n', 'ntfy', 0, '{}', 1)`,
		`INSERT INTO monitor_notifications VALUES (1, 1)`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	const all = `SELECT json_array((SELECT json_array(id, name, status, config, cert_expires_at) FROM monitors), (SELECT json_array(monitor_id, days, fingerprint) FROM cert_alerts_sent), (SELECT count(*) FROM monitor_notifications), (SELECT count(*) FROM notifications))`
	var before, after string
	if err := db.QueryRowContext(ctx, all).Scan(&before); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	st, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	if err := st.R.QueryRowContext(ctx, all).Scan(&after); err != nil || after != before {
		t.Errorf("after the migration = %s (%v), want %s", after, err, before)
	}
	if rows, err := st.ListDomains(ctx); err != nil || len(rows) != 0 {
		t.Errorf("domains = %+v (%v), want none", rows, err)
	}
}

// 00015: monitors from before pins keep every column, link and history row, and start unpinned.
func TestPinnedMigrationKeepsMonitors(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "m.db")
	db, err := open(path, "_txlock=immediate", "auto_vacuum(incremental)", "foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	sub, _ := fs.Sub(migrations, "migrations")
	p, _ := goose.NewProvider(goose.DialectSQLite3, db, sub)
	if _, err := p.UpTo(ctx, 14); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO monitors (id, name, type, interval_s, retry_interval_s, timeout_s, retries, resend_every, upside_down, status, tags, config, push_token, cert_expires_at, cert_issuer, created_at, updated_at, auto_containers)
			VALUES (3, 'web', 'docker', 61, 31, 11, 2, 3, 1, 'down', '["t"]', '{"containers":["web"]}', 'tok', 1001, 'ca', 1002, 1003, '["web"]'),
			(5, 'site', 'http', 60, NULL, 10, 0, 0, 0, 'up', '[]', '{}', NULL, NULL, NULL, 1, 1, NULL)`,
		`INSERT INTO notifications (name, type, is_default, config, created_at) VALUES ('n', 'discord', 0, '{}', 1)`,
		`INSERT INTO monitor_notifications VALUES (3, 1)`,
		`INSERT INTO cert_alerts_sent VALUES (3, 21, 'fp')`,
		`INSERT INTO heartbeats_raw VALUES (3, 1, 'down', 1, NULL, 0, 0)`,
		`INSERT INTO status_changes VALUES (3, 1, 'down', NULL, NULL)`,
		`INSERT INTO incidents (monitor_id, started_at, alerts_recorded) VALUES (3, 1, 1)`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	const all = `SELECT (SELECT json_group_array(json_array(id, name, type, interval_s, retry_interval_s, timeout_s, retries, resend_every, upside_down, status, tags, config, push_token, cert_expires_at, cert_issuer, created_at, updated_at, auto_containers)) FROM monitors)
		|| (SELECT count(*) FROM monitor_notifications) || (SELECT count(*) FROM cert_alerts_sent) || (SELECT count(*) FROM heartbeats_raw) || (SELECT count(*) FROM status_changes) || (SELECT count(*) FROM incidents WHERE ended_at IS NULL)`
	var before, after, pins string
	if err := db.QueryRowContext(ctx, all).Scan(&before); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	st, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	if err := st.R.QueryRowContext(ctx, all).Scan(&after); err != nil || after != before {
		t.Errorf("after the migration = %s (%v), want %s", after, err, before)
	}
	if err := st.R.QueryRowContext(ctx, "SELECT group_concat(pinned) FROM monitors").Scan(&pins); err != nil || pins != "0,0" {
		t.Errorf("pinned = %s (%v), want 0,0", pins, err)
	}
}

// 00016: an installation in use keeps its Thai alerts and its data; one that nobody has set up,
// like a new one, gets the default.
func TestSettingsMigrationLanguage(t *testing.T) {
	ctx := context.Background()
	const (
		user    = `INSERT INTO users (username, password_hash, created_at) VALUES ('admin', 'x', 1)`
		monitor = `INSERT INTO monitors (name, type, interval_s, timeout_s, retries, resend_every, upside_down, status, tags, config, created_at, updated_at)
			VALUES ('web', 'http', 60, 10, 0, 0, 0, 'up', '[]', '{"url":"https://example.com"}', 1, 1)`
		channel = `INSERT INTO notifications (name, type, is_default, config, created_at) VALUES ('n', 'ntfy', 1, '{"topic":"t"}', 1)`
		link    = `INSERT INTO monitor_notifications VALUES (1, 1)`
		job     = `INSERT INTO notify_jobs (notification_id, payload, attempts, next_attempt_at, created_at) VALUES (1, '{"event":"monitor.down"}', 2, 3, 4)`
		all     = `SELECT json_array((SELECT json_group_array(json_array(id, username, password_hash)) FROM users), (SELECT json_group_array(json_array(id, name, status, config, updated_at)) FROM monitors),
			(SELECT json_group_array(json_array(id, name, type, is_default, config)) FROM notifications), (SELECT count(*) FROM monitor_notifications), (SELECT json_group_array(json_array(payload, attempts, next_attempt_at)) FROM notify_jobs))`
	)
	for name, tc := range map[string]struct {
		rows []string
		want string
	}{
		"in use":         {[]string{user, monitor, channel, link, job}, "th"},
		"only a user":    {[]string{user}, "th"},
		"only a monitor": {[]string{monitor}, "th"},
		"never set up":   {nil, "en"},
	} {
		path := filepath.Join(t.TempDir(), "m.db")
		db, err := open(path, "_txlock=immediate", "auto_vacuum(incremental)", "foreign_keys(1)")
		if err != nil {
			t.Fatal(err)
		}
		sub, _ := fs.Sub(migrations, "migrations")
		p, _ := goose.NewProvider(goose.DialectSQLite3, db, sub)
		if _, err := p.UpTo(ctx, 15); err != nil {
			t.Fatal(err)
		}
		for _, q := range tc.rows {
			if _, err := db.ExecContext(ctx, q); err != nil {
				t.Fatalf("%s: %v", q, err)
			}
		}
		var before, after string
		if err := db.QueryRowContext(ctx, all).Scan(&before); err != nil {
			t.Fatal(err)
		}
		_ = db.Close()

		for range 2 { // the second start must not change it back
			st, err := Open(ctx, path)
			if err != nil {
				t.Fatal(err)
			}
			if err := st.R.QueryRowContext(ctx, all).Scan(&after); err != nil || after != before {
				t.Errorf("%s: after the migration = %s (%v), want %s", name, after, err, before)
			}
			if got, err := st.AlertLanguage(ctx); err != nil || got != tc.want {
				t.Errorf("%s: language = %q (%v), want %s", name, got, err, tc.want)
			}
			tc.want = "en"
			if err := st.SetAlertLanguage(ctx, "en"); err != nil {
				t.Fatal(err)
			}
			_ = st.Close()
		}
	}

	st, err := Open(ctx, filepath.Join(t.TempDir(), "new.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	if got, err := st.AlertLanguage(ctx); err != nil || got != "en" {
		t.Errorf("new database: %q (%v), want en", got, err)
	}
}

// 00017: monitors keep every column, link and history row, and no window exists. Then a window
// goes with its target rows, a deleted monitor only takes its own row, and the window stays.
func TestMaintenanceMigrationKeepsMonitors(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "m.db")
	db, err := open(path, "_txlock=immediate", "auto_vacuum(incremental)", "foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	sub, _ := fs.Sub(migrations, "migrations")
	p, _ := goose.NewProvider(goose.DialectSQLite3, db, sub)
	if _, err := p.UpTo(ctx, 16); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO monitors (id, name, type, interval_s, retry_interval_s, timeout_s, retries, resend_every, upside_down, status, tags, config, push_token, cert_expires_at, cert_issuer, created_at, updated_at, auto_containers, pinned)
			VALUES (3, 'web', 'docker', 61, 31, 11, 2, 3, 1, 'down', '["t"]', '{"containers":["web"]}', 'tok', 1001, 'ca', 1002, 1003, '["web"]', 1),
			(5, 'site', 'http', 60, NULL, 10, 0, 0, 0, 'up', '[]', '{}', NULL, NULL, NULL, 1, 1, NULL, 0)`,
		`INSERT INTO notifications (name, type, is_default, config, created_at) VALUES ('n', 'discord', 0, '{}', 1)`,
		`INSERT INTO monitor_notifications VALUES (3, 1)`,
		`INSERT INTO heartbeats_raw VALUES (3, 1, 'down', 1, NULL, 2, 1), (3, 2, 'down', 1, NULL, 3, 2)`,
		`INSERT INTO heartbeats_10m VALUES (3, 0, 4, 2, 0, 5, 1, 9)`,
		`INSERT INTO heartbeats_1h VALUES (3, 0, 4, 2, 0, 5, 1, 9)`,
		`INSERT INTO status_changes VALUES (3, 1, 'down', NULL, NULL)`,
		`INSERT INTO incidents (monitor_id, started_at, alerts_recorded) VALUES (3, 1, 1)`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	const all = `SELECT (SELECT json_group_array(json_array(id, name, type, interval_s, retry_interval_s, timeout_s, retries, resend_every, upside_down, status, tags, config, push_token, cert_expires_at, cert_issuer, created_at, updated_at, auto_containers, pinned)) FROM monitors)
		|| (SELECT count(*) FROM monitor_notifications) || (SELECT count(*) FROM status_changes) || (SELECT count(*) FROM incidents WHERE ended_at IS NULL)
		|| (SELECT json_group_array(json_array(time, status, retries, down_count)) FROM heartbeats_raw)
		|| (SELECT json_group_array(json_array(up, down, maintenance, avg_ms)) FROM (SELECT * FROM heartbeats_10m UNION ALL SELECT * FROM heartbeats_1h))`
	var before, after string
	if err := db.QueryRowContext(ctx, all).Scan(&before); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	st, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	if err := st.R.QueryRowContext(ctx, all).Scan(&after); err != nil || after != before {
		t.Errorf("after the migration = %s (%v), want %s", after, err, before)
	}
	if rows, err := st.ListMaintenanceWindows(ctx); err != nil || len(rows) != 0 {
		t.Errorf("windows = %+v (%v), want none", rows, err)
	}

	from, to := int64(1), int64(2)
	w, err := st.CreateMaintenanceWindow(ctx, CreateMaintenanceWindowParams{Name: "w", Target: "monitors", Kind: "once", StartsAt: &from, EndsAt: &to})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{3, 5} {
		if err := st.AddMaintenanceMonitor(ctx, AddMaintenanceMonitorParams{WindowID: w.ID, MonitorID: id}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.AddMaintenanceMonitor(ctx, AddMaintenanceMonitorParams{WindowID: w.ID, MonitorID: 99}); err == nil {
		t.Error("a target row for a monitor that does not exist was accepted")
	}
	targets := func() (n int) {
		rows, err := st.ListMaintenanceMonitors(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return len(rows)
	}
	for _, id := range []int64{3, 5} { // the second is the last target
		if _, err := st.DeleteMonitor(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := st.GetMaintenanceWindow(ctx, w.ID); err != nil || got.Target != "monitors" || targets() != 0 {
		t.Errorf("after both monitors went: %+v (%v), %d targets; want the empty window", got, err, targets())
	}
}

// 00019: monitors, their history and the maintenance windows stay, and the page starts off and
// empty. Then an entry goes with its monitor, and only that one.
func TestStatusPageMigrationKeepsData(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "m.db")
	db, err := open(path, "_txlock=immediate", "auto_vacuum(incremental)", "foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	sub, _ := fs.Sub(migrations, "migrations")
	p, _ := goose.NewProvider(goose.DialectSQLite3, db, sub)
	if _, err := p.UpTo(ctx, 17); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO monitors (id, name, type, interval_s, retry_interval_s, timeout_s, retries, resend_every, upside_down, status, tags, config, push_token, cert_expires_at, cert_issuer, created_at, updated_at, auto_containers, pinned)
			VALUES (3, 'web', 'docker', 61, 31, 11, 2, 3, 1, 'down', '["t"]', '{"containers":["web"]}', 'tok', 1001, 'ca', 1002, 1003, '["web"]', 1),
			(5, 'site', 'http', 60, NULL, 10, 0, 0, 0, 'up', '[]', '{}', NULL, NULL, NULL, 1, 1, NULL, 0)`,
		`INSERT INTO notifications (name, type, is_default, config, created_at) VALUES ('n', 'discord', 0, '{}', 1)`,
		`INSERT INTO monitor_notifications VALUES (3, 1)`,
		`INSERT INTO heartbeats_raw VALUES (3, 1, 'down', 1, NULL, 2, 1)`,
		`INSERT INTO heartbeats_1h VALUES (3, 0, 4, 2, 0, 5, 1, 9)`,
		`INSERT INTO status_changes VALUES (3, 1, 'down', NULL, NULL)`,
		`INSERT INTO incidents (monitor_id, started_at, alerts_recorded) VALUES (3, 1, 1)`,
		`INSERT INTO maintenance_windows (id, name, note, target, kind, starts_at, ends_at, created_at, updated_at) VALUES (7, 'w', 'n', 'monitors', 'once', 1, 2, 3, 4)`,
		`INSERT INTO maintenance_window_monitors VALUES (7, 3)`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	const all = `SELECT (SELECT json_group_array(json_array(id, name, type, interval_s, retry_interval_s, timeout_s, retries, resend_every, upside_down, status, tags, config, push_token, cert_expires_at, cert_issuer, created_at, updated_at, auto_containers, pinned)) FROM monitors)
		|| (SELECT count(*) FROM notifications) || (SELECT count(*) FROM monitor_notifications) || (SELECT count(*) FROM heartbeats_raw) || (SELECT count(*) FROM status_changes) || (SELECT count(*) FROM incidents WHERE ended_at IS NULL)
		|| (SELECT json_group_array(json_array(up, down, maintenance, avg_ms)) FROM heartbeats_1h)
		|| (SELECT json_group_array(json_array(id, name, note, target, kind, starts_at, ends_at)) FROM maintenance_windows) || (SELECT json_group_array(json_array(window_id, monitor_id)) FROM maintenance_window_monitors)`
	var before, after string
	if err := db.QueryRowContext(ctx, all).Scan(&before); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	st, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	if err := st.R.QueryRowContext(ctx, all).Scan(&after); err != nil || after != before {
		t.Errorf("after the migration = %s (%v), want %s", after, err, before)
	}
	if page, err := st.GetStatusPage(ctx); err != nil || page != (GetStatusPageRow{}) {
		t.Errorf("page = %+v (%v), want it off and empty", page, err)
	}

	for i, id := range []int64{5, 3} {
		if err := st.AddStatusPageEntry(ctx, AddStatusPageEntryParams{MonitorID: id, Position: int64(i), DisplayName: "d"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.AddStatusPageEntry(ctx, AddStatusPageEntryParams{MonitorID: 99, DisplayName: "d"}); err == nil {
		t.Error("an entry for a monitor that does not exist was accepted")
	}
	if _, err := st.DeleteMonitor(ctx, 5); err != nil {
		t.Fatal(err)
	}
	if rows, err := st.ListStatusPageEntries(ctx); err != nil || len(rows) != 1 || rows[0].MonitorID != 3 || rows[0].LastChange != "down" {
		t.Errorf("entries after a monitor went = %+v (%v), want only that of monitor 3", rows, err)
	}
}
