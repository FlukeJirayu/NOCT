package api

import (
	"context"
	"net/http"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/store"
)

const (
	probeTimeout = 10 * time.Second
	// writeMaxAge catches a probe that hangs in the file system and never returns an error.
	writeMaxAge = 2 * time.Minute
)

// WatchHealth writes to the database every interval until ctx ends, so GetHealth can tell
// whether writes work without writing on each request.
func (s *Server) WatchHealth(ctx context.Context, interval time.Duration) {
	now := time.Now()
	s.lastWrite.Store(&now) // the store has just been opened and migrated
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		s.probeWrite(ctx)
		if s.Runner.Stalled() {
			s.Log.Error("health: monitors are due but no check completes")
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// probeWrite commits one page without changing or growing the data: Noct does not use
// user_version, and SQLite writes the header page even when the value stays the same.
func (s *Server) probeWrite(ctx context.Context) {
	probe, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	_, err := s.Store.W.ExecContext(probe, "PRAGMA user_version = 0")
	if ctx.Err() != nil {
		return // shutting down
	}
	var at time.Time // zero: not writable
	if err != nil {
		s.Log.Error("health: database write failed", "err", err)
	} else {
		at = time.Now()
	}
	s.lastWrite.Store(&at)
}

// databaseWritable is true until WatchHealth has found otherwise.
func (s *Server) databaseWritable() bool {
	at := s.lastWrite.Load()
	return at == nil || time.Since(*at) <= writeMaxAge
}

func (s *Server) GetHealth(ctx context.Context, _ GetHealthRequestObject) (GetHealthResponseObject, error) {
	if !s.databaseWritable() {
		return unhealthy("database"), nil
	}
	if s.Runner.Stalled() {
		return unhealthy("checks"), nil
	}
	n, err := store.New(s.Store.R).CountUsers(ctx)
	if err != nil {
		return nil, err
	}
	return GetHealth200JSONResponse{Status: "ok", Version: s.Version, SetupRequired: n == 0}, nil
}

func unhealthy(reason string) GetHealth503ApplicationProblemPlusJSONResponse {
	return GetHealth503ApplicationProblemPlusJSONResponse{Title: "Unhealthy", Status: http.StatusServiceUnavailable, Detail: &reason}
}
