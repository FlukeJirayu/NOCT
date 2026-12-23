package api

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/auth"
	"github.com/FlukeJirayu/NOCT/internal/check"
	"github.com/FlukeJirayu/NOCT/internal/runner"
	"github.com/FlukeJirayu/NOCT/internal/stats"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

// healthServer is a server with its health watcher, inside a synctest bubble, so it has no
// listener: get calls the handler directly.
type healthServer struct {
	*Server
	t *testing.T
	h http.Handler
}

func newHealthServer(t *testing.T, probe runner.Probe) *healthServer {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	w := stats.NewWriter(st, log, nil)
	go w.Run()
	s := &Server{Version: "test", Store: st, Sessions: &auth.Sessions{Store: st}, Runner: runner.New(ctx, st, w, probe, log), Log: log}
	if err := s.Runner.Start(); err != nil {
		t.Fatal(err)
	}
	go s.WatchHealth(ctx, 30*time.Second)
	t.Cleanup(func() { cancel(); s.Runner.Wait(); w.Close(); synctest.Wait(); _ = st.Close() })
	h, err := NewHandler(s)
	if err != nil {
		t.Fatal(err)
	}
	return &healthServer{s, t, h}
}

func (s *healthServer) add(intervalS int64) int64 {
	s.t.Helper()
	row, err := s.Store.CreateMonitor(context.Background(), store.CreateMonitorParams{Name: "x", Type: "http", IntervalS: intervalS, TimeoutS: 10, Status: "pending", Tags: "[]", Config: `{"url":"http://x"}`})
	if err != nil {
		s.t.Fatal(err)
	}
	if err := s.Runner.Added(row); err != nil {
		s.t.Fatal(err)
	}
	return row.ID
}

const (
	healthy    = `{"setupRequired":true,"status":"ok","version":"test"}` + "\n"
	noDatabase = `{"detail":"database","status":503,"title":"Unhealthy"}` + "\n"
	noChecks   = `{"detail":"checks","status":503,"title":"Unhealthy"}` + "\n"
)

// expect asks after d has passed.
func (s *healthServer) expect(what string, d time.Duration, code int, body string) {
	s.t.Helper()
	time.Sleep(d)
	synctest.Wait()
	rec := httptest.NewRecorder()
	s.h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/healthz", nil))
	if rec.Code != code || rec.Body.String() != body {
		s.t.Errorf("%s: %d %s want %d %s", what, rec.Code, rec.Body, code, body)
	}
}

func passes(context.Context, check.Config, time.Duration) check.Result { return check.Result{OK: true} }

func TestHealthy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newHealthServer(t, passes)
		s.expect("just started", 0, 200, healthy)
		s.expect("no monitors", time.Hour, 200, healthy)
		slow := s.add(86400)
		s.expect("between two daily checks", 23*time.Hour, 200, healthy)
		fast := s.add(20)
		s.expect("frequent checks", time.Hour, 200, healthy)
		for _, id := range []int64{slow, fast} {
			if err := s.Runner.Pause(context.Background(), id); err != nil {
				t.Fatal(err)
			}
		}
		s.expect("all paused", 48*time.Hour, 200, healthy)
		if err := s.Runner.Resume(context.Background(), slow); err != nil {
			t.Fatal(err)
		}
		s.expect("just resumed", 0, 200, healthy)
	})
}

func TestUnhealthyWhenDatabaseRefusesWrites(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newHealthServer(t, passes)
		s.expect("before", time.Minute, 200, healthy)
		// SQLite itself now fails every write on the writer's connection with SQLITE_READONLY.
		if _, err := s.Store.W.Exec("PRAGMA query_only = 1"); err != nil {
			t.Fatal(err)
		}
		s.expect("read-only", 31*time.Second, 503, noDatabase)
		if _, err := s.Store.W.Exec("PRAGMA query_only = 0"); err != nil {
			t.Fatal(err)
		}
		s.expect("writable again", 31*time.Second, 200, healthy)
	})
}

// A writer that hangs returns no error to look at.
func TestUnhealthyWhenDatabaseHangs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newHealthServer(t, passes)
		s.expect("before", time.Minute, 200, healthy)
		conn, err := s.Store.W.Conn(context.Background()) // the only write connection
		if err != nil {
			t.Fatal(err)
		}
		s.expect("write connection stuck", 45*time.Second, 503, noDatabase)
		_ = conn.Close()
	})
}

func TestUnhealthyWhenChecksStall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		s := newHealthServer(t, func(context.Context, check.Config, time.Duration) check.Result {
			<-release // ignores its timeout
			return check.Result{OK: true}
		})
		s.add(20)
		s.expect("first check running", time.Minute, 200, healthy)
		s.expect("no check completes", 3*time.Minute, 503, noChecks)
		close(release)
		s.expect("checks run again", time.Second, 200, healthy)
	})
}
