package api

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/FlukeJirayu/NOCT/internal/store"
)

func TestMain(m *testing.M) {
	if err := makeEmptyDB(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(m.Run())
}

// emptyDB is a database file with every migration applied and nothing in it. Every test server opens a database of its own, and
// running the migrations for each takes time. A test server starts from a copy of this file instead: store.Open still runs, finds every
// migration applied, and the test is the same from there on. The migrations themselves have
// their tests in internal/store.
var emptyDB []byte

func makeEmptyDB() error {
	dir, err := os.MkdirTemp("", "noct-empty")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	path := filepath.Join(dir, "t.db")
	st, err := store.Open(context.Background(), path)
	if err != nil {
		return err
	}
	if err := st.Close(); err != nil {
		return err
	}
	emptyDB, err = os.ReadFile(path)
	return err
}

// seedDB puts the empty database at path, unless a test left one there before a restart.
func seedDB(t testing.TB, path string) {
	t.Helper()
	if _, err := os.Stat(path); err == nil {
		return
	}
	if err := os.WriteFile(path, emptyDB, 0o600); err != nil {
		t.Fatal(err)
	}
}
