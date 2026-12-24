package runner

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/check"
	"github.com/FlukeJirayu/NOCT/internal/docker"
	"github.com/FlukeJirayu/NOCT/internal/stats"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

// boot opens the database at path and starts a runner on it, wired and stopped in the same
// order as cmd/noct. There is no notify worker, so queued alerts stay countable.
func boot(t *testing.T, path string) (st *store.Store, r *Runner, w *stats.Writer, stop func()) {
	t.Helper()
	return bootDocker(t, path, nil, nil)
}

func bootDocker(t *testing.T, path string, dc *docker.Client, onCommit func([]stats.Beat)) (st *store.Store, r *Runner, w *stats.Writer, stop func()) {
	t.Helper()
	checker := check.NewChecker(dc, nil)
	var answers func(context.Context) bool
	if dc != nil {
		answers = checker.Docker.Answers
	}
	return bootAll(t, path, checker.Probe, answers, onCommit)
}

func bootWith(t *testing.T, path string, probe Probe) (st *store.Store, r *Runner, w *stats.Writer, stop func()) {
	t.Helper()
	return bootAll(t, path, probe, nil, nil)
}

func bootAll(t *testing.T, path string, probe Probe, dockerAnswers func(context.Context) bool, onCommit func([]stats.Beat)) (st *store.Store, r *Runner, w *stats.Writer, stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	st, err := store.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	w = stats.NewWriter(st, log, onCommit)
	go w.Run()
	r = New(ctx, st, w, probe, log)
	r.DockerAnswers = dockerAnswers
	if err := r.Start(); err != nil {
		t.Fatal(err)
	}
	stop = sync.OnceFunc(func() {
		cancel()
		r.Wait()
		w.Close()
		if err := st.Close(); err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(stop)
	return st, r, w, stop
}

// After a restart on the same database, active monitors are checked again, paused ones are
// not, and each keeps its status: the restart itself records no change and sends no alert.
func TestRestartResumesMonitors(t *testing.T) {
	var downCode, pausedHits atomic.Int32
	downCode.Store(503)
	// Outside the bubble: its idle accept loop would stop the fake clock.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/down":
			w.WriteHeader(int(downCode.Load()))
		case "/paused":
			pausedHits.Add(1)
		}
	}))
	defer srv.Close()
	host, port, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "t.db")

	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		st, r, w, stop := boot(t, path)
		channel, err := st.CreateNotification(ctx, store.CreateNotificationParams{Name: "d", Type: "discord", Config: "{}"})
		if err != nil {
			t.Fatal(err)
		}
		ids := map[string]int64{}
		for _, m := range []struct{ name, typ, config string }{
			{"http", "http", fmt.Sprintf(`{"url":"%s/up"}`, srv.URL)},
			{"tcp", "tcp", fmt.Sprintf(`{"host":%q,"port":%s}`, host, port)},
			{"down", "http", fmt.Sprintf(`{"url":"%s/down"}`, srv.URL)},
			{"paused", "http", fmt.Sprintf(`{"url":"%s/paused"}`, srv.URL)},
			{"push", "push", "{}"},
		} {
			row, err := st.CreateMonitor(ctx, store.CreateMonitorParams{Name: m.name, Type: m.typ, IntervalS: 60, TimeoutS: 10, Status: "pending", Tags: "[]", Config: m.config})
			if err != nil {
				t.Fatal(err)
			}
			if err := st.AddMonitorNotification(ctx, store.AddMonitorNotificationParams{MonitorID: row.ID, NotificationID: channel.ID}); err != nil {
				t.Fatal(err)
			}
			if err := r.Added(row); err != nil {
				t.Fatal(err)
			}
			ids[m.name] = row.ID
		}

		// perMonitor runs a "SELECT monitor id, value" query and keys it by monitor name.
		perMonitor := func(query string) map[string]string {
			t.Helper()
			synctest.Wait()
			_ = w.Sync() // an error shows up as a missing row below
			got := map[string]string{}
			for name, id := range ids {
				var v string
				if err := st.R.QueryRow(query, id).Scan(&v); err != nil {
					t.Fatal(err)
				}
				got[name] = v
			}
			return got
		}
		statuses := func() map[string]string { return perMonitor("SELECT status FROM monitors WHERE id = ?") }
		changes := func() map[string]string {
			return perMonitor("SELECT count(*) FROM status_changes WHERE monitor_id = ?")
		}
		beats := func() map[string]string {
			return perMonitor("SELECT count(*) FROM heartbeats_raw WHERE monitor_id = ?")
		}
		alerts := func() map[string]string {
			return perMonitor("SELECT count(*) FROM notify_jobs WHERE json_extract(payload, '$.monitor.id') = ?")
		}
		expect := func(what string, got, want map[string]string) {
			t.Helper()
			if !maps.Equal(got, want) {
				t.Errorf("%s = %v, want %v", what, got, want)
			}
		}

		time.Sleep(time.Second) // first checks run at once
		synctest.Wait()
		if err := r.Push(ids["push"], true, "OK", nil); err != nil {
			t.Fatal(err)
		}
		if err := r.Pause(ctx, ids["paused"]); err != nil {
			t.Fatal(err)
		}
		wantStatus := map[string]string{"http": "up", "tcp": "up", "down": "down", "paused": "paused", "push": "up"}
		wantAlerts := map[string]string{"http": "0", "tcp": "0", "down": "1", "paused": "0", "push": "0"}
		expect("status before restart", statuses(), wantStatus)
		expect("alerts before restart", alerts(), wantAlerts)
		expect("beats before restart", beats(), map[string]string{"http": "1", "tcp": "1", "down": "1", "paused": "1", "push": "1"})
		wantChanges := changes()
		hits := pausedHits.Load()
		stop()

		time.Sleep(10 * time.Minute) // longer than the push window: downtime must not count against it
		st, _, w, _ = boot(t, path)

		// Jitter puts each first check inside the first interval, and the second one after it.
		time.Sleep(time.Minute)
		expect("beats one interval after restart", beats(), map[string]string{"http": "2", "tcp": "2", "down": "2", "paused": "1", "push": "1"})
		expect("status after restart", statuses(), wantStatus)
		expect("status changes after restart", changes(), wantChanges)
		expect("alerts after restart", alerts(), wantAlerts)

		// Real changes are still noticed: the down target recovers, the push signal stays away.
		downCode.Store(200)
		time.Sleep(time.Minute + time.Second)
		wantStatus["down"], wantStatus["push"] = "up", "down"
		wantAlerts["down"], wantAlerts["push"] = "2", "1"
		expect("status after recovery", statuses(), wantStatus)
		expect("alerts after recovery", alerts(), wantAlerts)
		if n := pausedHits.Load(); n != hits {
			t.Errorf("paused target was checked %d times after the restart", n-hits)
		}
	})
}
