package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/FlukeJirayu/NOCT/internal/store"
)

// backup implements `noct backup [-data DIR] <file>`: it writes a consistent copy of the
// database to a new file. It runs beside a live server.
func backup(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("backup", flag.ContinueOnError)
	dataDir := fs.String("data", envOr("DATA_DIR", "data"), "directory for the database (env DATA_DIR)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: noct backup [-data DIR] <file>")
	}
	dest := fs.Arg(0)

	// Ctrl-C cancels the copy so that the partial file is removed.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := store.Backup(ctx, filepath.Join(*dataDir, "monitor.db"), dest); err != nil {
		return err
	}
	_, err := fmt.Fprintf(stdout, "Backup written to %s\n", dest)
	return err
}
