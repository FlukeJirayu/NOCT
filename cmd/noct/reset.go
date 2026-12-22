package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"

	"github.com/FlukeJirayu/NOCT/internal/auth"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

// resetPassword implements `noct reset-password [-data DIR] <username>`: it sets
// a new random password, prints it once, and signs out every session of that user. It runs
// beside a live server, which sees the change on its next request. The password is generated
// rather than read because the image has no shell or TTY to type it into.
func resetPassword(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("reset-password", flag.ContinueOnError)
	dataDir := fs.String("data", envOr("DATA_DIR", "data"), "directory for the database (env DATA_DIR)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: noct reset-password [-data DIR] <username>")
	}
	username := fs.Arg(0)

	b := make([]byte, 18)
	if _, err := rand.Read(b); err != nil {
		return err
	}
	password := base64.RawURLEncoding.EncodeToString(b)
	hash, err := auth.HashPassword(password)
	if err != nil {
		return err
	}

	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(*dataDir, "monitor.db"))
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	err = st.Tx(ctx, func(q *store.Queries) error {
		u, err := q.GetUserByUsername(ctx, username)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("no user named %q", username)
		}
		if err != nil {
			return err
		}
		if err := q.UpdatePasswordHash(ctx, store.UpdatePasswordHashParams{PasswordHash: hash, ID: u.ID}); err != nil {
			return err
		}
		return q.DeleteUserSessions(ctx, u.ID)
	})
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "New password for %s: %s\nAll sessions of %s were signed out. Change this password in Settings after logging in.\n", username, password, username)
	return err
}
