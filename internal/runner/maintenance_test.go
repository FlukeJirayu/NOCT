package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/check"
	"github.com/FlukeJirayu/NOCT/internal/notify"
	"github.com/FlukeJirayu/NOCT/internal/stats"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

// bench is one runner with one monitor in a synctest bubble.
type bench struct {
	*testing.T
	path  string
	st    *store.Store
	r     *Runner
	w     *stats.Writer
	stop  func()
	id    int64
	begin time.Time
	ok    atomic.Bool  // what the target answers
	slow  atomic.Int64 // how long it takes, in ns
	runs  atomic.Int32
}

func (b *bench) probe(ctx context.Context, _ check.Config, _ time.Duration) check.Result {
	b.runs.Add(1)
	res := check.Result{OK: b.ok.Load(), Message: "said so"}
	select {
	case <-time.After(time.Duration(b.slow.Load())):
	case <-ctx.Done():
	}
	return res
}

func (b *bench) must(err error) {
	b.Helper()
	if err != nil {
		b.Fatal(err)
	}
}

func inBubble(t *testing.T, m store.CreateMonitorParams, f func(b *bench)) {
	parallel(t)
	path := filepath.Join(t.TempDir(), "t.db")
	synctest.Test(t, func(t *testing.T) {
		b := &bench{T: t, path: path, begin: time.Now()}
		b.ok.Store(true)
		b.boot()
		ctx := context.Background()
		channel, err := b.st.CreateNotification(ctx, store.CreateNotificationParams{Name: "d", Type: "discord", Config: "{}"})
		b.must(err)
		m.Name, m.IntervalS, m.TimeoutS, m.Status, m.Tags = "m", 60, 10, "pending", "[]"
		row, err := b.st.CreateMonitor(ctx, m)
		b.must(err)
		b.must(b.st.AddMonitorNotification(ctx, store.AddMonitorNotificationParams{MonitorID: row.ID, NotificationID: channel.ID}))
		b.id = row.ID
		b.must(b.r.Added(row))
		f(b)
		b.stop()
	})
}

func (b *bench) boot() { b.st, b.r, b.w, b.stop = bootWith(b.T, b.path, b.probe) }

// until sleeps up to a time after the start of the test.
func (b *bench) until(d time.Duration) {
	time.Sleep(time.Until(b.begin.Add(d)))
	synctest.Wait()
	b.must(b.w.Sync())
}

// window plans one for every monitor, in time after the start of the test.
func (b *bench) window(from, to time.Duration) int64 {
	b.Helper()
	row, err := b.st.CreateMaintenanceWindow(context.Background(), store.CreateMaintenanceWindowParams{Name: "w", Target: "all", Kind: "once",
		StartsAt: new(b.begin.Add(from).UnixMilli()), EndsAt: new(b.begin.Add(to).UnixMilli())})
	b.must(err)
	b.must(b.r.ReloadMaintenance(context.Background()))
	return row.ID
}

func (b *bench) status() string {
	return query(b.T, b.st, "SELECT status FROM monitors WHERE id = ?", b.id)[0]
}

// alerts lists what was queued: the event and when it happened after the start of the test.
func (b *bench) alerts() []string {
	var out []string
	for _, p := range query(b.T, b.st, `SELECT payload FROM notify_jobs WHERE json_extract(payload, '$.monitor.id') = ? ORDER BY id`, b.id) {
		var e notify.Event
		b.must(json.Unmarshal([]byte(p), &e))
		out = append(out, e.Event+" "+e.Time.Sub(b.begin.Truncate(time.Millisecond)).String())
	}
	return out
}

func (b *bench) expect(status string, alerts ...string) {
	b.Helper()
	if got := b.status(); got != status {
		b.Errorf("status at %v = %s, want %s", time.Since(b.begin), got, status)
	}
	if got := b.alerts(); !slices.Equal(got, alerts) {
		b.Errorf("alerts at %v = %v, want %v", time.Since(b.begin), got, alerts)
	}
}

var tcp = store.CreateMonitorParams{Type: "tcp", Config: `{"host":"h","port":1}`}

const m = time.Minute

var slogDiscard = slog.New(slog.DiscardHandler)

// M1, M2, M4: a failure in the window is quiet and does not count; the down alert comes from the
// first check after it, which is at the end and not an interval later.
func TestMaintenanceHidesPlannedWork(t *testing.T) {
	inBubble(t, tcp, func(b *bench) {
		b.window(90*time.Second, 5*m+30*time.Second)
		b.until(100 * time.Second)
		b.ok.Store(false)
		b.until(4*m + 10*time.Second)
		b.expect("maintenance")
		if beats := query(b.T, b.st, "SELECT status || ' ' || message FROM heartbeats_raw WHERE monitor_id = ? ORDER BY time DESC LIMIT 1", b.id); beats[0] != "maintenance said so" {
			b.Errorf("the check in the window = %v, want its real message", beats)
		}
		b.until(5*m + 31*time.Second)
		b.expect("down", "monitor.down 5m30s")
		if got := query(b.T, b.st, "SELECT sum(up) || ' ' || sum(down) || ' ' || sum(maintenance) FROM heartbeats_10m WHERE monitor_id = ?", b.id)[0]; got != "2 1 4" {
			b.Errorf("up, down, maintenance = %s, want 2 1 4", got)
		}
	})
}

// Response times come only from checks that count, so the average stays that of the up checks.
func TestMaintenanceLeavesResponseTime(t *testing.T) {
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	w := stats.NewWriter(st, slogDiscard, nil)
	go w.Run()
	at := time.Now().Truncate(time.Hour)
	for i, ms := range []int{10, 900, 30} { // the second is in a window
		w.Add(stats.Beat{MonitorID: 1, Time: at.Add(time.Duration(i) * time.Second), Status: "up", ResponseMs: &ms, Maintenance: i == 1})
	}
	w.Close()
	for _, table := range []string{"heartbeats_10m", "heartbeats_1h"} {
		if got := query(t, st, "SELECT up || ' ' || down || ' ' || maintenance || ' ' || avg_ms || ' ' || min_ms || ' ' || max_ms FROM "+table+" WHERE monitor_id = ?", 1)[0]; got != "2 0 1 20.0 10 30" {
			t.Errorf("%s = %s, want 2 0 1 20.0 10 30", table, got)
		}
	}
}

// M3, M9: a down alert from just before the window stays queued, the outage goes on without a
// reminder, and its end inside the window is announced.
func TestMaintenanceDuringAnOutage(t *testing.T) {
	p := tcp
	p.ResendEvery = 1
	inBubble(t, p, func(b *bench) {
		b.window(m+time.Second, 5*m)
		b.until(30 * time.Second)
		b.ok.Store(false)
		b.until(m + 2*time.Second) // the check at 1m failed one second before the window
		b.expect("maintenance", "monitor.down 1m0s")
		b.until(3*m + 30*time.Second)
		b.expect("maintenance", "monitor.down 1m0s")
		b.ok.Store(true)
		b.until(4*m + 30*time.Second)
		b.expect("up", "monitor.down 1m0s", "monitor.up 4m0s")
		if got := query(b.T, b.st, "SELECT end_reason || ' ' || (ended_at - started_at) FROM incidents WHERE monitor_id = ?", b.id); !slices.Equal(got, []string{"recovered 180000"}) {
			b.Errorf("incidents = %v", got)
		}
	})
}

// The same, but still failing at the end: one incident, no second down alert, reminders again.
func TestMaintenanceEndsDuringAnOutage(t *testing.T) {
	p := tcp
	p.ResendEvery = 2
	inBubble(t, p, func(b *bench) {
		b.ok.Store(false)
		b.window(m+time.Second, 4*m+30*time.Second)
		b.until(4*m + 31*time.Second)
		b.expect("down", "monitor.down 0s")
		b.until(5*m + 31*time.Second)
		b.expect("down", "monitor.down 0s", "monitor.still_down 5m30s")
		if got := query(b.T, b.st, "SELECT coalesce(end_reason, 'open') FROM incidents WHERE monitor_id = ?", b.id); !slices.Equal(got, []string{"open"}) {
			b.Errorf("incidents = %v", got)
		}
	})
}

// A check that is running when the window starts belongs to it; one that is running when it ends
// is made again. Without retries either would be a false alert.
func TestMaintenanceEdgeDuringACheck(t *testing.T) {
	inBubble(t, tcp, func(b *bench) {
		b.slow.Store(int64(4 * time.Second))
		b.window(m+2*time.Second, 4*m+2*time.Second)
		b.until(30 * time.Second)
		b.ok.Store(false)
		b.until(4*m + time.Second)
		b.expect("maintenance")
		b.ok.Store(true) // too late for the check that started at 4m
		b.until(5 * m)
		b.expect("up")
	})
}

// M5: a restart in the window, and one that misses the end of it.
func TestMaintenanceRestart(t *testing.T) {
	p := tcp
	p.Retries = 1
	inBubble(t, p, func(b *bench) {
		b.window(90*time.Second, 10*m)
		b.until(100 * time.Second)
		b.ok.Store(false)
		b.until(4 * m)
		b.stop()
		b.boot()
		b.until(8 * m)
		b.expect("maintenance")
		b.stop()
		time.Sleep(4 * m)
		b.boot()
		b.until(12*m + 30*time.Second) // back at 12m: one failure of the two it needs
		b.expect("pending")
		b.until(13*m + time.Second)
		b.expect("down", "monitor.down 13m0s")
	})
}

// Failures from before a window do not count after it, also when Noct was stopped for all of it.
func TestMaintenanceWhileStopped(t *testing.T) {
	p := tcp
	p.Retries = 1
	inBubble(t, p, func(b *bench) {
		b.window(2*m, 3*m)
		b.until(30 * time.Second)
		b.ok.Store(false)
		b.until(90 * time.Second)
		b.expect("pending") // one failure of the two it needs
		b.stop()
		time.Sleep(time.Until(b.begin.Add(4 * m)))
		b.boot()
		b.until(4*m + 30*time.Second)
		b.expect("pending")
		b.until(5*m + time.Second)
		b.expect("down", "monitor.down 5m0s")
	})
}

// A window that starts just after another one ended, before the next check: the monitor failed in
// the first, so it is in maintenance in the second. Without a confirmed status too, and also when
// Noct restarts in between.
func TestMaintenanceBackToBack(t *testing.T) {
	for _, passed := range []bool{true, false} {
		for _, restart := range []bool{true, false} {
			t.Run(fmt.Sprintf("passed=%v restart=%v", passed, restart), func(t *testing.T) {
				inBubble(t, store.CreateMonitorParams{Type: "push", Config: "{}"}, func(b *bench) {
					b.until(time.Second)
					if passed {
						b.must(b.r.Push(b.id, true, "", nil))
					}
					b.window(10*time.Second, 5*m)
					b.window(5*m+time.Second, 10*m)
					b.until(4 * m)
					b.expect("maintenance") // nothing came
					b.until(5*m + 500*time.Millisecond)
					b.expect("pending")
					if restart {
						b.stop()
						b.boot()
					}
					b.until(5*m + 30*time.Second)
					b.expect("maintenance")
					b.until(9*m + 59*time.Second)
					b.expect("maintenance")
				})
			})
		}
	}
}

// A missed signal and a reported failure are both quiet in the window. After it the monitor has
// one interval, and the second of grace, to report.
func TestMaintenancePush(t *testing.T) {
	inBubble(t, store.CreateMonitorParams{Type: "push", Config: "{}"}, func(b *bench) {
		b.until(time.Second)
		b.must(b.r.Push(b.id, true, "", nil))
		id := b.window(10*time.Second, time.Hour)
		b.until(5 * m)
		b.expect("maintenance") // nothing came
		b.must(b.r.Push(b.id, true, "", nil))
		b.must(b.w.Sync())
		b.expect("up")
		b.must(b.r.Push(b.id, false, "disk full", nil))
		b.must(b.w.Sync())
		b.expect("maintenance")

		b.until(5*m + 30*time.Second)
		b.must(b.st.EndMaintenanceWindow(context.Background(), store.EndMaintenanceWindowParams{At: time.Now().UnixMilli(), ID: id}))
		b.must(b.r.ReloadMaintenance(context.Background()))
		b.expect("pending")
		b.until(6*m + 30*time.Second)
		b.expect("pending")
		b.until(6*m + 32*time.Second)
		b.expect("down", "monitor.down 6m31.001s")
	})
}

// M6: the alert of a memory monitor is quiet too, as it is a down alert like any other.
func TestMaintenanceMemory(t *testing.T) {
	inBubble(t, store.CreateMonitorParams{Type: "memory", Config: `{"containers":[],"threshold":90,"unit":"percent"}`}, func(b *bench) {
		b.window(30*time.Second, 2*m+30*time.Second)
		b.until(40 * time.Second)
		b.ok.Store(false)
		b.until(2 * m)
		b.expect("maintenance")
		b.until(2*m + 31*time.Second)
		b.expect("down", "monitor.down 2m30s")
	})
}

// M7: a paused monitor is left alone by both edges of a window.
func TestMaintenancePaused(t *testing.T) {
	inBubble(t, tcp, func(b *bench) {
		ctx := context.Background()
		b.window(2*m, 4*m)
		b.until(m + time.Second)
		b.must(b.r.Pause(ctx, b.id))
		b.ok.Store(false)
		before := b.runs.Load()
		b.until(10 * m)
		b.expect("paused")
		if n := b.runs.Load() - before; n != 0 {
			b.Errorf("%d checks while paused", n)
		}
	})
}

// The page hears of both edges, also for a monitor whose status stays the same.
func TestOnMaintenance(t *testing.T) {
	inBubble(t, tcp, func(b *bench) {
		heard := make(chan time.Duration, 10)
		b.stop()
		b.st, b.r, b.w, b.stop = bootWith(b.T, b.path, b.probe)
		b.r.OnMaintenance = func(ids []int64) {
			if slices.Equal(ids, []int64{b.id}) {
				heard <- time.Since(b.begin)
			}
		}
		b.window(m, 2*m)
		b.until(3 * m)
		close(heard)
		var at []time.Duration
		for d := range heard {
			at = append(at, d)
		}
		if !slices.Equal(at, []time.Duration{m, 2 * m}) {
			b.Errorf("heard at %v, want 1m and 2m", at)
		}
		b.expect("up")
	})
}

// A monitor that was deleted while a check of it ran is gone for the windows too: the check that
// ends after a window began does not report it.
func TestOnMaintenanceNotForDeleted(t *testing.T) {
	inBubble(t, tcp, func(b *bench) {
		heard := make(chan []int64, 10)
		b.r.OnMaintenance = func(ids []int64) { heard <- ids }
		b.slow.Store(int64(4 * time.Second))
		b.window(m+2*time.Second, 3*m)
		b.until(m + time.Second) // the check that began at 1m is running
		b.r.Remove(b.id)
		b.until(m + 10*time.Second)
		close(heard)
		for ids := range heard {
			b.Errorf("heard of %v after the monitor was deleted", ids)
		}
	})
}
