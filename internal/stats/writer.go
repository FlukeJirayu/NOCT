// Package stats stores check results: raw heartbeats and the 10m / 1h rollups.
package stats

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"sync/atomic"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/check"
	"github.com/FlukeJirayu/NOCT/internal/monitor"
	"github.com/FlukeJirayu/NOCT/internal/notify"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

const (
	bucket10m = 10 * time.Minute
	bucket1h  = time.Hour

	flushEvery = time.Second
	flushSize  = 100
	maxPending = 10_000 // beats kept for retry while the database fails
)

// Beat is one check result plus the status writes it caused. Writing them in one
// transaction keeps heartbeats, monitors.status and status_changes consistent.
type Beat struct {
	MonitorID  int64
	Time       time.Time
	Status     monitor.Status
	ResponseMs *int
	Message    string
	Retries    int
	DownCount  int
	// StatusChanged updates monitors.status; Change inserts a status_changes row.
	StatusChanged bool
	Change        *monitor.Change
	// Alert, if set, queues one notify job per linked channel in the same transaction,
	// so a committed status change always has its alert queued (and survives a restart).
	Alert   monitor.Alert
	Subject notify.Monitor // name and target at check time, for the message
	// Cert is the TLS certificate the check saw; it updates monitors.cert_* and, with
	// CertAlert, may queue a cert.expiring alert.
	Cert      *check.Cert
	CertAlert bool
	// Maintenance: a maintenance window covers the check, so it counts as neither up nor down,
	// whatever its result. Each check counts by itself, so a bucket that is partly in a window
	// has the uptime of its checks outside the window.
	Maintenance bool
	// Probe: no check, but a question of the Docker watch about the containers of the monitor,
	// at Time. Nothing is stored. It takes this way so that it is seen in order with the beats
	// around it.
	Probe bool
	// StatusOnly: no check, only the new Status of a monitor whose maintenance window started
	// or ended. It takes this way so that it lands in order with the beats around it.
	StatusOnly bool
	// DockerDownSince, if set, says that the Docker API has been unreachable since then, and
	// DockerUpSince that it has been back since then. Such a beat is about Docker alone: it has
	// no MonitorID and is no heartbeat.
	DockerDownSince, DockerUpSince time.Time
	DockerListed                   bool    // with DockerDownSince: it still answers the container list
	DockerMonitors                 []int64 // with DockerDownSince: the monitors whose channels to tell
}

// ErrPending: the database is failing and beats are still waiting to be written.
var ErrPending = errors.New("heartbeats not written yet")

// Writer batches beats: one transaction per second or per 100 beats. Beats whose
// transaction failed are kept, in order, and retried on the next tick.
type Writer struct {
	st       *store.Store
	log      *slog.Logger
	onCommit func([]Beat)
	in       chan Beat
	sync     chan chan error
	done     chan struct{}
	failures atomic.Int64
}

// NewWriter makes a writer. onCommit, if set, runs after each committed batch (for SSE);
// it must not keep the slice.
func NewWriter(st *store.Store, log *slog.Logger, onCommit func([]Beat)) *Writer {
	return &Writer{st: st, log: log, onCommit: onCommit, in: make(chan Beat, 4*flushSize), sync: make(chan chan error), done: make(chan struct{})}
}

// Sync tries to commit every beat added before the call, and returns ErrPending if some are
// still waiting. Pause, resume, reset and delete call it so a queued beat cannot land after
// their own write.
func (w *Writer) Sync() error {
	ack := make(chan error)
	w.sync <- ack
	return <-ack
}

// Failures counts the transactions that failed since the start, retries included.
func (w *Writer) Failures() int64 { return w.failures.Load() }

// Add queues b. It blocks only when the writer is far behind.
func (w *Writer) Add(b Beat) { w.in <- b }

// Close flushes what is queued and waits. Stop every caller of Add first.
func (w *Writer) Close() {
	close(w.in)
	<-w.done
}

// Run writes batches until Close.
func (w *Writer) Run() {
	defer close(w.done)
	tick := time.NewTicker(flushEvery)
	defer tick.Stop()
	batch := make([]Beat, 0, flushSize)
	failed := false // the last write failed: wait for the tick instead of retrying on every beat
	flush := func() {
		failed = false
		for len(batch) > 0 {
			next := batch[:min(len(batch), flushSize)]
			// A failed transaction rolls back as a whole, so retrying it cannot count a beat twice.
			if err := w.st.Tx(context.Background(), func(q *store.Queries) error { return write(q, next) }); err != nil {
				w.log.Error("write heartbeats, will retry", "beats", len(batch), "err", err)
				failed = true
				w.failures.Add(1)
				batch = w.trim(batch, maxPending)
				return
			}
			if w.onCommit != nil {
				w.onCommit(next)
			}
			batch = slices.Delete(batch, 0, len(next))
		}
	}
	add := func(b Beat) {
		if batch = append(batch, b); len(batch) >= flushSize && !failed {
			flush()
		}
	}
	for {
		select {
		case b, ok := <-w.in:
			if !ok {
				flush()
				w.trim(batch, 0) // no later retry: log what is lost
				return
			}
			add(b)
		case <-tick.C:
			flush()
		case ack := <-w.sync:
			// Take what is already queued: Add happened before Sync for those beats.
			for drained := false; !drained; {
				select {
				case b, ok := <-w.in:
					if ok {
						add(b)
					} else {
						drained = true
					}
				default:
					drained = true
				}
			}
			flush()
			if failed {
				ack <- ErrPending
			} else {
				ack <- nil
			}
		}
	}
}

// trim drops beats until at most limit are left: the oldest plain ones first, then, with an
// error for each, the oldest that carry a status change or an alert.
func (w *Writer) trim(beats []Beat, limit int) []Beat {
	excess := len(beats) - limit
	if excess <= 0 {
		return beats
	}
	kept, plain := make([]Beat, 0, limit), 0
	for _, b := range beats {
		// A cert alert counts as plain: the next check sees the same cert and queues it.
		// So does Docker being unreachable, which the runner repeats.
		if plain < excess && !b.StatusChanged && b.Change == nil && b.Alert == monitor.NoAlert && b.DockerUpSince.IsZero() {
			plain++
			continue
		}
		kept = append(kept, b)
	}
	if plain > 0 {
		w.log.Error("dropped heartbeats", "beats", plain)
	}
	lost := kept[:excess-plain]
	for _, b := range lost {
		w.log.Error("dropped status change", "monitor", b.MonitorID, "time", b.Time, "status", string(b.Status), "alert", string(b.Alert), "message", b.Message)
	}
	return slices.Delete(kept, 0, len(lost))
}

func write(q *store.Queries, beats []Beat) error {
	ctx := context.Background()
	for _, b := range beats {
		if b.MonitorID == 0 {
			if err := dockerBeat(ctx, q, b); err != nil {
				return err
			}
			continue
		}
		if b.Probe {
			continue
		}
		if b.StatusOnly {
			if err := q.SetMonitorStatus(ctx, store.SetMonitorStatusParams{Status: string(b.Status), ID: b.MonitorID}); err != nil {
				return err
			}
			if err := q.ClearLatestCounters(ctx, b.MonitorID); err != nil {
				return err
			}
			continue
		}
		at := b.Time.UnixMilli()
		var ms *int64
		var msF *float64
		if b.ResponseMs != nil {
			v := int64(*b.ResponseMs)
			ms = &v
			if b.Status == monitor.Up && !b.Maintenance { // response stats come from beats that count as up
				f := float64(v)
				msF = &f
			}
		}
		var msg *string
		if b.Message != "" {
			msg = &b.Message
		}
		if err := q.InsertHeartbeat(ctx, store.InsertHeartbeatParams{
			MonitorID: b.MonitorID, Time: at, Status: string(b.Status), ResponseMs: ms, Message: msg,
			Retries: int64(b.Retries), DownCount: int64(b.DownCount),
		}); err != nil {
			return err
		}

		up, down, maint, unknown := counts(b.Status)
		if b.Maintenance {
			up, down, maint, unknown = 0, 0, 1, 0
		}
		// Additive upserts: a restart mid-bucket adds to the stored row instead of replacing it.
		if err := q.UpsertRollup10m(ctx, store.UpsertRollup10mParams{
			MonitorID: b.MonitorID, Bucket: floor(at, bucket10m), Up: up, Down: down, Maintenance: maint, Unknown: unknown, Ms: msF,
		}); err != nil {
			return err
		}
		if err := q.UpsertRollup1h(ctx, store.UpsertRollup1hParams{
			MonitorID: b.MonitorID, Bucket: floor(at, bucket1h), Up: up, Down: down, Maintenance: maint, Unknown: unknown, Ms: msF,
		}); err != nil {
			return err
		}

		if b.StatusChanged {
			if err := q.SetMonitorStatus(ctx, store.SetMonitorStatusParams{Status: string(b.Status), ID: b.MonitorID}); err != nil {
				return err
			}
		}
		if b.Change != nil {
			if err := InsertChange(ctx, q, b.MonitorID, b.Time, *b.Change, msg); err != nil {
				return err
			}
		}
		if b.Alert != monitor.NoAlert {
			if err := enqueue(ctx, q, b); err != nil {
				return err
			}
		}
		if b.Cert != nil {
			if err := certBeat(ctx, q, b); err != nil {
				return err
			}
		}
	}
	return nil
}

func enqueue(ctx context.Context, q *store.Queries, b Beat) error {
	language, err := q.AlertLanguage(ctx)
	if err != nil {
		return err
	}
	e := notifyEvent(b, language, string(b.Alert), b.Message)
	if b.Change != nil && b.Change.Previous != "" {
		p := string(b.Change.Previous)
		e.PreviousStatus = &p
	}
	if b.Alert == monitor.AlertUp {
		since, err := q.LastDownSince(ctx, b.MonitorID)
		if err != nil {
			return err
		}
		if since > 0 {
			d := (b.Time.UnixMilli() - since) / 1000
			e.DowntimeSeconds = &d
		}
	}
	payload, err := json.Marshal(e)
	if err != nil {
		return err
	}
	jobs, err := q.EnqueueMonitorNotify(ctx, store.EnqueueMonitorNotifyParams{
		Payload: string(payload), Now: time.Now().UnixMilli(), MonitorID: b.MonitorID,
	})
	if err != nil || b.Alert != monitor.AlertDown {
		return err
	}
	for _, job := range jobs {
		if err := q.AddIncidentNotification(ctx, store.AddIncidentNotificationParams{MonitorID: b.MonitorID, JobID: job}); err != nil {
			return err
		}
	}
	return nil
}

func notifyEvent(b Beat, language, event, msg string) notify.Event {
	return notify.Event{Event: event, Monitor: b.Subject, Status: string(b.Status), Message: msg, Language: language, Time: time.UnixMilli(b.Time.UnixMilli()).UTC()}
}

// endReasons says why an incident ended, by the status that ended it. Only a PUT of the check
// settings takes a monitor from down to pending.
var endReasons = map[monitor.Status]string{
	monitor.Up: "recovered", monitor.Paused: "paused", monitor.Pending: "edited",
}

// InsertChange records one status_changes row, and starts or ends the monitor's incident.
// Pause and resume call it directly.
func InsertChange(ctx context.Context, q *store.Queries, monitorID int64, at time.Time, c monitor.Change, msg *string) error {
	var prev *string
	if c.Previous != "" {
		p := string(c.Previous)
		prev = &p
	}
	if err := q.InsertStatusChange(ctx, store.InsertStatusChangeParams{
		MonitorID: monitorID, Time: at.UnixMilli(), Status: string(c.Status), PreviousStatus: prev, Message: msg,
	}); err != nil {
		return err
	}
	if c.Status == monitor.Down {
		return q.StartIncident(ctx, store.StartIncidentParams{MonitorID: monitorID, StartedAt: at.UnixMilli(), Cause: msg})
	}
	end := store.EndIncidentParams{At: at.UnixMilli(), MonitorID: monitorID}
	if r, ok := endReasons[c.Status]; ok {
		end.Reason = &r
	}
	return q.EndIncident(ctx, end)
}

// counts maps a status to rollup columns; pending counts as down.
func counts(s monitor.Status) (up, down, maintenance, unknown int64) {
	switch s {
	case monitor.Up:
		return 1, 0, 0, 0
	case monitor.Maintenance:
		return 0, 0, 1, 0
	case monitor.Unknown:
		return 0, 0, 0, 1
	default:
		return 0, 1, 0, 0
	}
}

// floor gives the bucket start in unix ms. Buckets align to UTC.
// shortcut: 1h buckets misalign for half-hour time zones (e.g. UTC+5:30); fine for UTC+7.
func floor(ms int64, size time.Duration) int64 { return ms - ms%size.Milliseconds() }
