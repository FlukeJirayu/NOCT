// Package store owns the SQLite database: connections, migrations and generated queries.
package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"runtime"

	"github.com/pressly/goose/v3"
	_ "modernc.org/sqlite"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Store holds one writer connection and a read-only pool.
// SQLite allows a single writer, so all writes go through W and queue there
// instead of failing with SQLITE_BUSY.
type Store struct {
	W        *sql.DB
	R        *sql.DB
	*Queries // bound to W; use New(s.R) for reads off the writer
}

// Open creates the file with mode 0600 if needed (secrets are stored in
// plaintext), opens both pools and runs pending migrations, after a backup if there is
// data. It refuses a database that a newer version has migrated.
func Open(ctx context.Context, path string) (*Store, error) {
	latest, err := latestVersion()
	if err != nil {
		return nil, err
	}
	// An error here is not fatal: the file may be new, need a journal rollback, or be written
	// by a live server at this moment. migrate checks again under SQLite's own locking.
	if v, err := fileVersion(ctx, path); err == nil {
		if err := checkNotNewer(path, v, latest); err != nil {
			return nil, err
		}
	}

	f, err := os.OpenFile(path, os.O_RDONLY|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("create db file: %w", err)
	}
	_ = f.Close()

	// auto_vacuum only takes effect before the first table exists, so it is set
	// per connection here rather than in a migration (goose creates its own table first).
	w, err := open(path, "_txlock=immediate", "auto_vacuum(incremental)", "foreign_keys(1)")
	if err != nil {
		return nil, err
	}
	w.SetMaxOpenConns(1)

	r, err := open(path, "", "foreign_keys(1)", "query_only(1)")
	if err != nil {
		_ = w.Close()
		return nil, err
	}
	r.SetMaxOpenConns(max(4, runtime.NumCPU()))

	s := &Store{W: w, R: r, Queries: New(w)}
	if err := s.migrate(ctx, path); err != nil {
		_ = s.Close()
		return nil, err
	}
	return s, nil
}

func open(path, extra string, pragmas ...string) (*sql.DB, error) {
	q := url.Values{}
	for _, p := range append([]string{"journal_mode(WAL)", "synchronous(NORMAL)", "busy_timeout(5000)"}, pragmas...) {
		q.Add("_pragma", p)
	}
	dsn := "file:" + path + "?" + q.Encode()
	if extra != "" {
		dsn += "&" + extra
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open db: %w", err)
	}
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("open db: %w", err)
	}
	return db, nil
}

// latestVersion is the newest migration in this binary.
func latestVersion() (int64, error) {
	files, err := fs.ReadDir(migrations, "migrations") // sorted by name, so by version
	if err != nil {
		return 0, err
	}
	return goose.NumericComponent(files[len(files)-1].Name())
}

func (s *Store) migrate(ctx context.Context, path string) error {
	sub, err := fs.Sub(migrations, "migrations")
	if err != nil {
		return err
	}
	p, err := goose.NewProvider(goose.DialectSQLite3, s.W, sub)
	if err != nil {
		return fmt.Errorf("migrations: %w", err)
	}
	current, latest, err := p.GetVersions(ctx)
	if err != nil {
		return fmt.Errorf("migrations: %w", err)
	}
	if err := checkNotNewer(path, current, latest); err != nil {
		return err
	}
	var backup string
	if current > 0 && current < latest { // 0 is a new database
		if backup, err = backupBeforeMigrate(ctx, s.W, path, current); err != nil {
			return fmt.Errorf("back up the database before upgrading it (nothing was upgraded): %w", err)
		}
		slog.Info("database backed up before upgrade", "path", backup, "schema", current, "new_schema", latest)
	}
	if _, err := p.Up(ctx); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	// Only now: if an upgrade stops halfway, the next start backs up the halfway schema, and
	// the older backup is still the one the previous version can open.
	if backup != "" {
		removeOldBackups(path, backup)
	}
	return nil
}

// Tx runs fn in a write transaction, committing if fn returns nil.
func (s *Store) Tx(ctx context.Context, fn func(*Queries) error) error {
	tx, err := s.W.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(s.WithTx(tx)); err != nil {
		return errors.Join(err, tx.Rollback())
	}
	return tx.Commit()
}

func (s *Store) Close() error {
	return errors.Join(s.R.Close(), s.W.Close())
}
