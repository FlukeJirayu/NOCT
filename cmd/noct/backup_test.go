package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/FlukeJirayu/NOCT/internal/store"
)

func TestBackup(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(dir, "monitor.db")) // stays open, like a live server
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	if _, err := st.CreateUser(ctx, store.CreateUserParams{Username: "admin", PasswordHash: "h", CreatedAt: 1}); err != nil {
		t.Fatal(err)
	}

	restored := t.TempDir()
	dest := filepath.Join(restored, "monitor.db")
	var out bytes.Buffer
	if err := backup([]string{"-data", dir, dest}, &out); err != nil {
		t.Fatal(err)
	}
	if want := "Backup written to " + dest + "\n"; out.String() != want {
		t.Errorf("output %q, want %q", out.String(), want)
	}
	before, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if err := backup([]string{"-data", dir, dest}, &out); err == nil {
		t.Error("existing target: want an error")
	}
	if after, _ := os.ReadFile(dest); !bytes.Equal(before, after) {
		t.Error("existing target was changed")
	}

	st2, err := store.Open(ctx, dest)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st2.Close() }()
	if _, err := st2.GetUserByUsername(ctx, "admin"); err != nil {
		t.Errorf("user missing from the backup: %v", err)
	}

	empty := t.TempDir()
	if err := backup([]string{"-data", empty, filepath.Join(empty, "b.db")}, &out); err == nil {
		t.Error("no database: want an error")
	}
	if files, _ := os.ReadDir(empty); len(files) != 0 {
		t.Errorf("no database: files were created: %v", files)
	}
	if err := backup([]string{"-data", dir}, &out); err == nil {
		t.Error("no target: want a usage error")
	}
}
