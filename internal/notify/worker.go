package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/store"
)

// Backoff before each retry: 1 try plus 3 retries, then give up.
var Backoff = []time.Duration{5 * time.Second, 30 * time.Second, 2 * time.Minute}

const (
	sendTimeout = 15 * time.Second
	pollEvery   = time.Second
)

// Worker sends queued jobs from notify_jobs. Delivery is at least once: a crash after the
// provider accepted a message but before the job row is deleted sends it again. While the
// database refuses writes, outcomes are kept in memory, so only a restart sends it again.
type Worker struct {
	BaseURL string // where users open Noct, no trailing slash; "" sends alerts without a link

	st     *store.Store
	client *http.Client
	log    *slog.Logger
	wake   chan struct{}

	sent, failed atomic.Int64 // jobs finished since the start; see Totals

	mu       sync.Mutex
	inflight map[int64]bool    // notification id; one job per channel at a time keeps order
	unsaved  map[int64]outcome // job id; at most one per channel, as only its oldest job is ever due
}

// outcome is the result of a send that is not in the database yet.
type outcome struct {
	save     func(*store.Queries) error
	attempts int64
	next     time.Time // when to send again; zero means never
}

// New makes a worker. client is used for every provider call; tests pass one that reaches
// a local server.
func New(st *store.Store, client *http.Client, log *slog.Logger) *Worker {
	return &Worker{st: st, client: client, log: log, wake: make(chan struct{}, 1), inflight: map[int64]bool{}, unsaved: map[int64]outcome{}}
}

// Totals counts the queued jobs finished since the start: sent, and failed for good. An
// attempt that will be retried is in neither.
func (w *Worker) Totals() (sent, failed int64) { return w.sent.Load(), w.failed.Load() }

// Wake makes Run look for due jobs now instead of at the next poll. Never blocks.
func (w *Worker) Wake() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// Send delivers e through one channel right away (the test endpoint, and each job).
func (w *Worker) Send(ctx context.Context, typ, config string, e Event) error {
	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	e.URL = pageURL(w.BaseURL, e)
	if catalogue[e.Language] == nil { // queued by a version that had only Thai; see in
		e.Language = Thai
	}
	bad := func(err error) error { return fmt.Errorf("bad stored config: %w", err) }
	switch typ {
	case "discord":
		var c DiscordConfig
		if err := json.Unmarshal([]byte(config), &c); err != nil {
			return bad(err)
		}
		return sendDiscord(ctx, w.client, c, Text(e), e.URL)
	case "telegram":
		var c TelegramConfig
		if err := json.Unmarshal([]byte(config), &c); err != nil {
			return bad(err)
		}
		return sendTelegram(ctx, w.client, c, Text(e), e.URL)
	case "webhook":
		var c WebhookConfig
		if err := json.Unmarshal([]byte(config), &c); err != nil {
			return bad(err)
		}
		return sendWebhook(ctx, w.client, c, e)
	case "email":
		var c EmailConfig
		if err := json.Unmarshal([]byte(config), &c); err != nil {
			return bad(err)
		}
		return sendEmail(ctx, c, withLink(Text(e), e.URL, math.MaxInt))
	case "ntfy":
		var c NtfyConfig
		if err := json.Unmarshal([]byte(config), &c); err != nil {
			return bad(err)
		}
		return sendNtfy(ctx, w.client, c, e)
	default:
		return fmt.Errorf("channel type %q is not supported yet", typ)
	}
}

// Run sends due jobs until ctx ends, then waits for sends in progress.
func (w *Worker) Run(ctx context.Context) {
	var wg sync.WaitGroup
	defer wg.Wait()
	tick := time.NewTicker(pollEvery)
	defer tick.Stop()
	for {
		w.saveOutcomes(ctx)
		// Channels busy before the query are skipped: a send that finishes between the
		// query and the loop below would otherwise be dispatched again from a stale row.
		w.mu.Lock()
		busyBefore := maps.Clone(w.inflight)
		w.mu.Unlock()
		jobs, err := w.st.DueNotifyJobs(ctx, time.Now().UnixMilli())
		if err != nil && ctx.Err() == nil {
			w.log.Error("load notify jobs", "err", err)
		}
		for _, j := range jobs {
			if busyBefore[j.NotificationID] {
				continue
			}
			w.mu.Lock()
			o, stale := w.unsaved[j.ID] // the row does not have the last outcome
			skip := w.inflight[j.NotificationID] || stale && (o.next.IsZero() || time.Now().Before(o.next))
			if !skip {
				w.inflight[j.NotificationID] = true
				delete(w.unsaved, j.ID) // deliver makes a new one
			}
			w.mu.Unlock()
			if skip {
				continue
			}
			if stale {
				j.Attempts = o.attempts
			}
			wg.Go(func() {
				w.deliver(ctx, j)
				w.mu.Lock()
				delete(w.inflight, j.NotificationID)
				w.mu.Unlock()
				w.Wake() // the channel's next job may be due already
			})
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-w.wake:
		}
	}
}

// saveOutcomes tries again to store the outcomes the database refused.
func (w *Worker) saveOutcomes(ctx context.Context) {
	w.mu.Lock()
	unsaved := maps.Clone(w.unsaved)
	w.mu.Unlock()
	for id, o := range unsaved {
		if w.st.Tx(ctx, o.save) != nil {
			return // logged when it first failed
		}
		w.mu.Lock()
		delete(w.unsaved, id)
		w.mu.Unlock()
	}
}

func (w *Worker) deliver(ctx context.Context, j store.DueNotifyJobsRow) {
	db := context.WithoutCancel(ctx)
	// A channel deleted meanwhile cascades its jobs away; these writes then touch no rows.
	finish := func(o outcome) {
		if err := w.st.Tx(db, o.save); err != nil {
			w.log.Error("save notify outcome, will retry", "notification", j.NotificationID, "job", j.ID, "err", err)
			w.mu.Lock()
			w.unsaved[j.ID] = o
			w.mu.Unlock()
		}
	}
	var e Event
	if err := json.Unmarshal([]byte(j.Payload), &e); err != nil {
		w.log.Error("drop unreadable notify job", "job", j.ID, "err", err)
		w.failed.Add(1)
		finish(outcome{save: func(q *store.Queries) error { return q.DeleteNotifyJob(db, j.ID) }})
		return
	}
	err := w.Send(ctx, j.Type, j.Config, e)
	if err != nil && ctx.Err() != nil {
		return // cut by shutdown: not an attempt; the job stays due and is sent after restart
	}
	now := time.Now()
	attempts := j.Attempts + 1
	if err != nil && attempts <= int64(len(Backoff)) {
		w.log.Warn("notify failed, will retry", "notification", j.NotificationID, "job", j.ID, "attempt", attempts, "err", err)
		next := now.Add(Backoff[attempts-1])
		finish(outcome{attempts: attempts, next: next, save: func(q *store.Queries) error {
			return q.RetryNotifyJob(db, store.RetryNotifyJobParams{Attempts: attempts, NextAttemptAt: next.UnixMilli(), ID: j.ID})
		}})
		return
	}
	result := store.SetNotificationErrorParams{ID: j.NotificationID} // sent: clears the error
	delivery := "sent"
	if err == nil {
		w.sent.Add(1)
	} else {
		delivery = "failed"
		w.failed.Add(1)
		w.log.Error("notify gave up", "notification", j.NotificationID, "job", j.ID, "event", e.Event, "err", err)
		msg, at := err.Error(), now.UnixMilli()
		result.Error, result.At = &msg, &at
	}
	finish(outcome{save: func(q *store.Queries) error {
		if err := q.DeleteNotifyJob(db, j.ID); err != nil {
			return err
		}
		if err := q.SetIncidentNotificationOutcome(db, store.SetIncidentNotificationOutcomeParams{Outcome: &delivery, JobID: j.ID}); err != nil {
			return err
		}
		return q.SetNotificationError(db, result)
	}})
}
