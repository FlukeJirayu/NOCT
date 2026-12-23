package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"modernc.org/sqlite/vfs"
)

// Backup writes a consistent copy of the database at path to dest, which must not exist.
// It works beside a live server and never migrates.
func Backup(ctx context.Context, path, dest string) error {
	db, err := open(path, "mode=rw") // rw, not rwc: a wrong path must not create a database
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	defer func() { _ = db.Close() }()
	return vacuumInto(ctx, db, dest)
}

func vacuumInto(ctx context.Context, db *sql.DB, dest string) (err error) {
	// Created here rather than by SQLite: O_EXCL refuses an existing file, and the copy
	// holds the same plaintext secrets as the database, so it needs mode 0600.
	f, err := os.OpenFile(dest, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		err = errors.Join(err, f.Close())
		if err != nil {
			_ = os.Remove(dest)
		}
	}()
	if _, err := db.ExecContext(ctx, "VACUUM INTO ?", dest); err != nil {
		return fmt.Errorf("write %s: %w", dest, err)
	}
	return f.Sync()
}

// preMigrationPrefix and preMigrationSuffix surround the schema version in the file name.
func preMigrationPrefix(path string) string {
	return strings.TrimSuffix(path, filepath.Ext(path)) + "-before-upgrade-schema-"
}

const preMigrationSuffix = ".db"

func backupBeforeMigrate(ctx context.Context, db *sql.DB, path string, version int64) (string, error) {
	dest := fmt.Sprintf("%s%d%s", preMigrationPrefix(path), version, preMigrationSuffix)
	// The final name appears only once the copy is complete. A killed start can leave the temporary one.
	tmp := dest + ".tmp"
	if err := os.Remove(tmp); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if err := vacuumInto(ctx, db, tmp); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, dest); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	return dest, nil
}

// removeOldBackups deletes every pre-migration backup of path except keep. A failure only
// costs disk space, so it does not stop the start.
func removeOldBackups(path, keep string) {
	dir := filepath.Dir(path)
	entries, err := os.ReadDir(dir)
	if err != nil {
		slog.Warn("list old database backups", "err", err)
		return
	}
	prefix := filepath.Base(preMigrationPrefix(path))
	for _, e := range entries {
		n := e.Name()
		if n == filepath.Base(keep) || !strings.HasPrefix(n, prefix) || !strings.HasSuffix(n, preMigrationSuffix) {
			continue
		}
		if err := os.Remove(filepath.Join(dir, n)); err != nil {
			slog.Warn("remove old database backup", "err", err)
		}
	}
}

func checkNotNewer(path string, version, supported int64) error {
	if version <= supported {
		return nil
	}
	return fmt.Errorf("database %s was written by a newer Noct version: its schema version is %d, but this version supports only up to %d; run the newer Noct version, or restore a backup made by this version", path, version, supported)
}

// fileVersion reads the schema version without changing any file in the directory. A normal
// open would: it creates or updates -shm, and closing it checkpoints -wal into the database.
func fileVersion(ctx context.Context, path string) (version int64, err error) {
	dsn := "file:" + path + "?mode=ro&immutable=1"
	// immutable ignores -wal, where the newest version may still be after a crash. The
	// read-only VFS reads it, and exclusive locking keeps the WAL index in memory, not in -shm.
	if fi, err := os.Stat(path + "-wal"); err == nil && fi.Size() > 0 {
		name, ro, err := vfs.New(os.DirFS(filepath.Dir(path)))
		if err != nil {
			return 0, err
		}
		defer func() { _ = ro.Close() }()
		dsn = "file:" + filepath.Base(path) + "?vfs=" + name + "&_pragma=locking_mode(EXCLUSIVE)"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return 0, err
	}
	defer func() { _ = db.Close() }()
	err = db.QueryRowContext(ctx, "SELECT max(version_id) FROM goose_db_version").Scan(&version)
	return version, err
}
