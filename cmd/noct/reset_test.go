package main

import (
	"bytes"
	"context"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/FlukeJirayu/NOCT/internal/auth"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

func TestResetPassword(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(dir, "monitor.db"))
	if err != nil {
		t.Fatal(err)
	}
	h, _ := auth.HashPassword("old password")
	u, err := st.CreateUser(ctx, store.CreateUserParams{Username: "admin", PasswordHash: h, CreatedAt: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CreateSession(ctx, store.CreateSessionParams{TokenHash: []byte("x"), UserID: u.ID, ExpiresAt: 1 << 60}); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()

	var out bytes.Buffer
	if err := resetPassword([]string{"-data", dir, "admin"}, &out); err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`New password for admin: (\S+)`).FindStringSubmatch(out.String())
	if m == nil || len(m[1]) < 20 {
		t.Fatalf("output %q", out.String())
	}

	st, err = store.Open(ctx, filepath.Join(dir, "monitor.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	got, _ := st.GetUser(ctx, u.ID)
	if !auth.CheckPassword(got.PasswordHash, m[1]) || auth.CheckPassword(got.PasswordHash, "old password") {
		t.Error("stored hash does not match the printed password")
	}
	var n int
	_ = st.R.QueryRow("SELECT count(*) FROM sessions").Scan(&n)
	if n != 0 {
		t.Errorf("%d sessions left, want 0", n)
	}

	if err := resetPassword([]string{"-data", dir, "nobody"}, &out); err == nil {
		t.Error("unknown user: want an error")
	}
	if err := resetPassword([]string{"-data", dir}, &out); err == nil {
		t.Error("no username: want a usage error")
	}
}
