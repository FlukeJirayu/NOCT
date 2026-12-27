package runner

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/FlukeJirayu/NOCT/internal/store"
)

// beside is how many tests of this package run at the same time, if -parallel asks for more.
// Their time goes to SQLite, whose memory allocator has one lock for the whole process: with
// more than a few tests at once they wait for each other, and the package takes longer.
const beside = 4

func TestMain(m *testing.M) {
	flag.Parse()
	if f := flag.Lookup("test.parallel"); f != nil {
		if n, err := strconv.Atoi(f.Value.String()); err == nil && n > beside {
			_ = f.Value.Set(strconv.Itoa(beside))
		}
	}
	if err := makeEmptyDB(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(m.Run())
}

// emptyDB is a database file with every migration applied and nothing in it. The tests with a
// fake Docker open a few thousand databases, and running the migrations took a tenth of their
// time. Such a test starts from a copy of this file instead: store.Open still runs, finds every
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
