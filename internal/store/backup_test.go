package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"
)

// dbAt creates a database at an older schema version with one monitor.
func dbAt(t *testing.T, path string, version int64) {
	t.Helper()
	db, err := open(path, "_txlock=immediate", "auto_vacuum(incremental)", "foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	sub, _ := fs.Sub(migrations, "migrations")
	p, err := goose.NewProvider(goose.DialectSQLite3, db, sub)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.UpTo(context.Background(), version); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO monitors (name, type, interval_s, timeout_s, retries, resend_every, upside_down, status, tags, config, created_at, updated_at)
		VALUES ('a', 'http', 60, 10, 0, 0, 0, 'up', '[]', '{}', 1, 1)`); err != nil {
		t.Fatal(err)
	}
}

// inspect opens a database without migrating it.
func inspect(t *testing.T, path string) (version, monitors int, integrity string) {
	t.Helper()
	db, err := open(path, "mode=rw")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if err := db.QueryRow(`SELECT (SELECT max(version_id) FROM goose_db_version), (SELECT count(*) FROM monitors WHERE name = 'a')`).Scan(&version, &monitors); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("PRAGMA integrity_check").Scan(&integrity); err != nil {
		t.Fatal(err)
	}
	return version, monitors, integrity
}

func hashDir(t *testing.T, dir string) map[string][32]byte {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	m := map[string][32]byte{}
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		m[e.Name()] = sha256.Sum256(b)
	}
	return m
}

func backups(t *testing.T, dir string) (names []string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), "before-upgrade") {
			names = append(names, e.Name())
		}
	}
	return names
}

func TestOpenRefusesNewerDatabase(t *testing.T) {
	ctx := context.Background()
	src := filepath.Join(t.TempDir(), "m.db")
	st, err := Open(ctx, src)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	// The newer version is only in -wal, as after a crash.
	for _, q := range []string{"PRAGMA wal_checkpoint(TRUNCATE)", "INSERT INTO goose_db_version (version_id, is_applied) VALUES (999, 1)"} {
		if _, err := st.W.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	latest, err := latestVersion()
	if err != nil {
		t.Fatal(err)
	}
	copyTo := func(dir string, suffixes ...string) string {
		for _, s := range suffixes {
			b, err := os.ReadFile(src + s)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "m.db"+s), b, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return filepath.Join(dir, "m.db")
	}
	crashed := copyTo(t.TempDir(), "", "-wal")
	crashedShm := copyTo(t.TempDir(), "", "-wal", "-shm")
	if v, _, _ := inspect(t, copyTo(t.TempDir(), "")); v == 999 {
		t.Fatal("the version is not only in -wal, so the test proves nothing")
	}
	_ = st.Close()
	stopped := copyTo(t.TempDir(), "")

	for name, path := range map[string]string{"stopped cleanly": stopped, "crashed": crashed, "crashed with shm": crashedShm} {
		t.Run(name, func(t *testing.T) {
			before := hashDir(t, filepath.Dir(path))
			_, err := Open(ctx, path)
			want := fmt.Sprintf("database %s was written by a newer Noct version: its schema version is 999, but this version supports only up to %d; run the newer Noct version, or restore a backup made by this version", path, latest)
			if err == nil || err.Error() != want {
				t.Errorf("error = %v\nwant    %s", err, want)
			}
			if after := hashDir(t, filepath.Dir(path)); !maps.Equal(before, after) {
				t.Errorf("files changed: before %d files, after %d files", len(before), len(after))
			}
		})
	}
}

func TestBackupBeforeMigration(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "m.db")
	dbAt(t, path, 7)
	// Left by an earlier upgrade, and by a start that was killed during its backup.
	for _, n := range []string{"m-before-upgrade-schema-5.db", "m-before-upgrade-schema-7.db.tmp"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	st, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	_ = st.Close()

	if got := backups(t, dir); len(got) != 1 || got[0] != "m-before-upgrade-schema-7.db" {
		t.Fatalf("backups = %v, want only m-before-upgrade-schema-7.db", got)
	}
	backup := filepath.Join(dir, "m-before-upgrade-schema-7.db")
	if fi, err := os.Stat(backup); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("backup mode = %v %v, want 0600", fi.Mode(), err)
	}
	if v, n, ok := inspect(t, backup); v != 7 || n != 1 || ok != "ok" {
		t.Errorf("backup: version %d, monitors %d, integrity %q; want 7, 1, ok", v, n, ok)
	}
	latest, _ := latestVersion()
	if v, n, ok := inspect(t, path); int64(v) != latest || n != 1 || ok != "ok" {
		t.Errorf("live: version %d, monitors %d, integrity %q; want %d, 1, ok", v, n, ok, latest)
	}
}

func TestFailedBackupStopsMigration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "m.db")
	dbAt(t, path, 7)
	// A directory in the way makes the backup path unwritable, for root too.
	if err := os.Mkdir(filepath.Join(dir, "m-before-upgrade-schema-7.db"), 0o700); err != nil {
		t.Fatal(err)
	}
	st, err := Open(context.Background(), path)
	if err == nil {
		_ = st.Close()
		t.Fatal("Open succeeded without a backup")
	}
	if !strings.Contains(err.Error(), "back up the database") {
		t.Errorf("error = %v, want one about the backup", err)
	}
	if v, n, _ := inspect(t, path); v != 7 || n != 1 {
		t.Errorf("version %d, monitors %d; want 7, 1", v, n)
	}
}

// If a later migration fails, the backup that the previous version can open must survive the retries.
func TestFailedMigrationKeepsOlderBackup(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "m.db")
	dbAt(t, path, 7)
	older := filepath.Join(dir, "m-before-upgrade-schema-6.db")
	if err := os.WriteFile(older, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("ALTER TABLE monitors ADD COLUMN auto_containers TEXT"); err != nil { // 00008 now fails
		t.Fatal(err)
	}
	_ = db.Close()
	if st, err := Open(context.Background(), path); err == nil {
		_ = st.Close()
		t.Fatal("the migration did not fail, so the test proves nothing")
	}
	if got := backups(t, dir); len(got) != 2 {
		t.Errorf("backups = %v, want both", got)
	}
}

func TestNoBackupWithoutUpgrade(t *testing.T) {
	dir := t.TempDir()
	for _, when := range []string{"new database", "current database"} {
		st, err := Open(context.Background(), filepath.Join(dir, "m.db"))
		if err != nil {
			t.Fatal(err)
		}
		_ = st.Close()
		if got := backups(t, dir); len(got) != 0 {
			t.Errorf("%s: backups = %v, want none", when, got)
		}
	}
}
