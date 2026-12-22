// Package stats stores check results: raw heartbeats and the 10m / 1h rollups.
package stats

import (
	"context"
	"encoding/json"
	"log/slog"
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
}

// Writer batches beats: one transaction per second or per 100 beats.
type Writer struct {
	st       *store.Store
	log      *slog.Logger
	onCommit func([]Beat)
	in       chan Beat
	sync     chan chan struct{}
	done     chan struct{}
}

// NewWriter makes a writer. onCommit, if set, runs after each committed batch (for SSE);
// it must not keep the slice.
func NewWriter(st *store.Store, log *slog.Logger, onCommit func([]Beat)) *Writer {
	return &Writer{st: st, log: log, onCommit: onCommit, in: make(chan Beat, 4*flushSize), sync: make(chan chan struct{}), done: make(chan struct{})}
}

// Sync returns once every beat added before the call is committed. Pause, resume, reset and
// delete call it so a queued beat cannot land after their own write.
func (w *Writer) Sync() {
	ack := make(chan struct{})
	w.sync <- ack
	<-ack
}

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
	flush := func() {
		if len(batch) == 0 {
			return
		}
		if err := w.st.Tx(context.Background(), func(q *store.Queries) error { return write(q, batch) }); err != nil {
			w.log.Error("write heartbeats", "beats", len(batch), "err", err)
		} else if w.onCommit != nil {
			w.onCommit(batch)
		}
		batch = batch[:0]
	}
	for {
		select {
		case b, ok := <-w.in:
			if !ok {
				flush()
				return
			}
			if batch = append(batch, b); len(batch) >= flushSize {
				flush()
			}
		case <-tick.C:
			flush()
		case ack := <-w.sync:
			// Take what is already queued: Add happened before Sync for those beats.
			for drained := false; !drained; {
				select {
				case b, ok := <-w.in:
					if ok {
						batch = append(batch, b)
						if len(batch) >= flushSize {
							flush()
						}
					} else {
						drained = true
					}
				default:
					drained = true
				}
			}
			flush()
			close(ack)
		}
	}
}

func write(q *store.Queries, beats []Beat) error {
	ctx := context.Background()
	for _, b := range beats {
		at := b.Time.UnixMilli()
		var ms *int64
		var msF *float64
		if b.ResponseMs != nil {
			v := int64(*b.ResponseMs)
			ms = &v
			if b.Status == monitor.Up { // response stats come from up beats only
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

		up, down, maint := counts(b.Status)
		// Additive upserts: a restart mid-bucket adds to the stored row instead of replacing it.
		if err := q.UpsertRollup10m(ctx, store.UpsertRollup10mParams{
			MonitorID: b.MonitorID, Bucket: floor(at, bucket10m), Up: up, Down: down, Maintenance: maint, Ms: msF,
		}); err != nil {
			return err
		}
		if err := q.UpsertRollup1h(ctx, store.UpsertRollup1hParams{
			MonitorID: b.MonitorID, Bucket: floor(at, bucket1h), Up: up, Down: down, Maintenance: maint, Ms: msF,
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
	e := notifyEvent(b, string(b.Alert), b.Message)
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
	_, err = q.EnqueueMonitorNotify(ctx, store.EnqueueMonitorNotifyParams{
		Payload: string(payload), Now: time.Now().UnixMilli(), MonitorID: b.MonitorID,
	})
	return err
}

func notifyEvent(b Beat, event, msg string) notify.Event {
	return notify.Event{Event: event, Monitor: b.Subject, Status: string(b.Status), Message: msg, Time: time.UnixMilli(b.Time.UnixMilli()).UTC()}
}

// InsertChange records one status_changes row. Pause and resume call it directly.
func InsertChange(ctx context.Context, q *store.Queries, monitorID int64, at time.Time, c monitor.Change, msg *string) error {
	var prev *string
	if c.Previous != "" {
		p := string(c.Previous)
		prev = &p
	}
	return q.InsertStatusChange(ctx, store.InsertStatusChangeParams{
		MonitorID: monitorID, Time: at.UnixMilli(), Status: string(c.Status), PreviousStatus: prev, Message: msg,
	})
}

// counts maps a status to rollup columns; pending counts as down.
func counts(s monitor.Status) (up, down, maintenance int64) {
	switch s {
	case monitor.Up:
		return 1, 0, 0
	case monitor.Maintenance:
		return 0, 0, 1
	default:
		return 0, 1, 0
	}
}

// floor gives the bucket start in unix ms. Buckets align to UTC.
// shortcut: 1h buckets misalign for half-hour time zones (e.g. UTC+5:30); fine for UTC+7.
func floor(ms int64, size time.Duration) int64 { return ms - ms%size.Milliseconds() }
