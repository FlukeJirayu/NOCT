package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"sync"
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
// provider accepted a message but before the job row is deleted sends it again.
type Worker struct {
	st     *store.Store
	client *http.Client
	log    *slog.Logger
	wake   chan struct{}

	mu       sync.Mutex
	inflight map[int64]bool // notification id; one job per channel at a time keeps order
}

// New makes a worker. client is used for every provider call; tests pass one that reaches
// a local server.
func New(st *store.Store, client *http.Client, log *slog.Logger) *Worker {
	return &Worker{st: st, client: client, log: log, wake: make(chan struct{}, 1), inflight: map[int64]bool{}}
}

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
	bad := func(err error) error { return fmt.Errorf("bad stored config: %w", err) }
	switch typ {
	case "discord":
		var c DiscordConfig
		if err := json.Unmarshal([]byte(config), &c); err != nil {
			return bad(err)
		}
		return sendDiscord(ctx, w.client, c, Text(e))
	case "telegram":
		var c TelegramConfig
		if err := json.Unmarshal([]byte(config), &c); err != nil {
			return bad(err)
		}
		return sendTelegram(ctx, w.client, c, Text(e))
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
		return sendEmail(ctx, c, Text(e))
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
			busy := w.inflight[j.NotificationID]
			w.inflight[j.NotificationID] = true
			w.mu.Unlock()
			if busy {
				continue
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

func (w *Worker) deliver(ctx context.Context, j store.DueNotifyJobsRow) {
	db := context.WithoutCancel(ctx)
	var e Event
	if err := json.Unmarshal([]byte(j.Payload), &e); err != nil {
		w.log.Error("drop unreadable notify job", "job", j.ID, "err", err)
		_ = w.st.DeleteNotifyJob(db, j.ID)
		return
	}
	err := w.Send(ctx, j.Type, j.Config, e)
	if err != nil && ctx.Err() != nil {
		return // cut by shutdown: not an attempt; the job stays due and is sent after restart
	}
	now := time.Now()
	// A channel deleted meanwhile cascades its jobs away; these writes then touch no rows.
	if err == nil {
		if derr := w.st.DeleteNotifyJob(db, j.ID); derr != nil {
			w.log.Error("delete sent notify job", "job", j.ID, "err", derr)
		}
		if derr := w.st.SetNotificationError(db, store.SetNotificationErrorParams{ID: j.NotificationID}); derr != nil {
			w.log.Error("clear notification error", "notification", j.NotificationID, "err", derr)
		}
		return
	}
	attempts := int(j.Attempts) + 1
	if attempts <= len(Backoff) {
		w.log.Warn("notify failed, will retry", "notification", j.NotificationID, "job", j.ID, "attempt", attempts, "err", err)
		if derr := w.st.RetryNotifyJob(db, store.RetryNotifyJobParams{
			Attempts: int64(attempts), NextAttemptAt: now.Add(Backoff[attempts-1]).UnixMilli(), ID: j.ID,
		}); derr != nil {
			w.log.Error("reschedule notify job", "job", j.ID, "err", derr)
		}
		return
	}
	w.log.Error("notify gave up", "notification", j.NotificationID, "job", j.ID, "event", e.Event, "err", err)
	msg, at := err.Error(), now.UnixMilli()
	if derr := w.st.DeleteNotifyJob(db, j.ID); derr != nil {
		w.log.Error("delete failed notify job", "job", j.ID, "err", derr)
	}
	if derr := w.st.SetNotificationError(db, store.SetNotificationErrorParams{Error: &msg, At: &at, ID: j.NotificationID}); derr != nil {
		w.log.Error("record notification error", "notification", j.NotificationID, "err", derr)
	}
}
