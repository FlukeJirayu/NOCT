package domain

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/check"
	"github.com/FlukeJirayu/NOCT/internal/notify"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

// Thresholds are the days-left marks that alert once each. A renewal takes longer than a new
// certificate: 30 days is about when registrars send their first reminder and leaves time to
// fix a payment or an account, and 1 day is the last chance.
var Thresholds = []int64{30, 14, 7, 1}

const (
	expired = 0 // the mark after the thresholds

	passEvery   = time.Minute
	lookupPause = time.Second // between two lookups, so many domains are not one burst
	lookupEvery = 24 * time.Hour
	keepUnused  = 30 * 24 * time.Hour // so turning the option off and on does not ask or alert again
	maxNames    = 5                   // monitors named in an alert
)

// backoff after each failed lookup in a row; the last one repeats.
var backoff = []time.Duration{time.Hour, 6 * time.Hour, lookupEvery}

// Job looks up the domains of the monitors and queues the alerts. It runs beside the checks,
// so a slow registry never delays one.
type Job struct {
	st     *store.Store
	log    *slog.Logger
	lookup func(ctx context.Context, name string) Result
	now    func() time.Time
	jitter func(limit time.Duration) time.Duration
	pause  time.Duration

	// notBefore repeats next_check_at in memory: while the database refuses writes, a lookup
	// must not run again every minute.
	notBefore map[string]time.Time
}

func NewJob(st *store.Store, c *Client, log *slog.Logger) *Job {
	return &Job{st: st, log: log, lookup: c.Lookup, now: time.Now, jitter: rand.N[time.Duration], pause: lookupPause, notBefore: map[string]time.Time{}}
}

// Run makes a pass every minute until ctx ends.
func (j *Job) Run(ctx context.Context) {
	tick := time.NewTicker(passEvery)
	defer tick.Stop()
	for {
		if err := j.Pass(ctx); err != nil && ctx.Err() == nil {
			j.log.Error("domain expiry", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// Pass looks up each domain that is due and queues each alert that is due.
func (j *Job) Pass(ctx context.Context) error {
	r := store.New(j.st.R)
	monitors, err := r.ListMonitors(ctx)
	if err != nil {
		return err
	}
	rows, err := r.ListDomains(ctx)
	if err != nil {
		return err
	}
	known := make(map[string]store.Domain, len(rows))
	for _, d := range rows {
		known[d.Name] = d
	}
	used := map[string][]store.Monitor{} // ordered by id
	for _, m := range monitors {
		if m.Status == "paused" { // no checks, so no lookups and alerts either
			continue
		}
		cfg, err := check.Decode(m.Type, m.Config)
		if err != nil {
			continue // logged by the runner
		}
		if name := Of(cfg); name != "" {
			used[name] = append(used[name], m)
		}
	}

	asked := false
	for _, name := range slices.Sorted(maps.Keys(used)) {
		d, ok := known[name]
		if !ok || j.due(d) {
			if j.now().Before(j.notBefore[name]) {
				continue
			}
			if asked {
				select {
				case <-ctx.Done():
				case <-time.After(j.pause):
				}
			}
			asked = true
			res := j.lookup(ctx, name)
			if ctx.Err() != nil {
				return ctx.Err() // cut by shutdown: not a result
			}
			d = j.record(name, d, res)
			j.notBefore[name] = time.UnixMilli(d.NextCheckAt)
			if err := j.st.SaveDomain(ctx, store.SaveDomainParams(d)); err != nil {
				return err
			}
		}
		if err := j.alert(ctx, d, used[name]); err != nil {
			return err
		}
	}
	for name, d := range known {
		if used[name] == nil && j.now().Sub(time.UnixMilli(d.CheckedAt)) > keepUnused {
			if err := j.st.DeleteDomain(ctx, name); err != nil {
				return err
			}
		}
	}
	return nil
}

func (j *Job) due(d store.Domain) bool {
	wait := time.UnixMilli(d.NextCheckAt).Sub(j.now())
	return wait <= 0 || wait > maxRetryAfter+lookupEvery // the clock was wrong when it was set
}

// record is d after a lookup.
func (j *Job) record(name string, d store.Domain, res Result) store.Domain {
	now := j.now()
	d.Name, d.State, d.Error, d.CheckedAt = name, res.State, nil, now.UnixMilli()
	wait := lookupEvery
	if res.State == Failed {
		j.log.Warn("domain lookup failed, will retry", "domain", name, "err", res.Error)
		d.Error = &res.Error
		wait = backoff[min(int(d.Failures), len(backoff)-1)]
		d.Failures++
	} else {
		d.Failures = 0
	}
	if res.State == OK {
		at := res.ExpiresAt.UnixMilli()
		// Renewed. A date that only moves by hours is the same registration.
		if d.ExpiresAt != nil && at-*d.ExpiresAt >= (24*time.Hour).Milliseconds() {
			d.AlertedDays = nil
		}
		d.ExpiresAt, d.Registrar = &at, nil
		if res.Registrar != "" {
			d.Registrar = &res.Registrar
		}
	}
	d.NextCheckAt = now.Add(max(wait+j.jitter(wait/12), res.RetryAfter)).UnixMilli()
	return d
}

// DaysLeft counts whole days, below 0 once the date has passed.
func DaysLeft(expiresAt, now time.Time) int64 {
	return int64(math.Floor(expiresAt.Sub(now).Hours() / 24))
}

// dueMark is the mark to alert now. As for certificates, only the smallest one reached counts,
// so a domain first seen at 5 days sends one message. After an error the last known date still
// counts, but "expired" needs a reply from after the date: many domains renew on that day.
func dueMark(d store.Domain, now time.Time) (int64, bool) {
	if d.ExpiresAt == nil || d.State != OK && d.State != Failed {
		return 0, false
	}
	mark := int64(math.MaxInt64)
	if at := time.UnixMilli(*d.ExpiresAt); at.After(now) {
		days := DaysLeft(at, now)
		for _, t := range Thresholds {
			if days <= t {
				mark = min(mark, t)
			}
		}
	} else if d.State == OK && d.CheckedAt >= *d.ExpiresAt {
		mark = expired
	}
	return mark, mark != math.MaxInt64 && (d.AlertedDays == nil || mark < *d.AlertedDays)
}

// alert queues one message per channel of the monitors, together with the mark that keeps it
// from being sent again.
func (j *Job) alert(ctx context.Context, d store.Domain, monitors []store.Monitor) error {
	now := j.now()
	mark, due := dueMark(d, now)
	if !due {
		return nil
	}
	first := monitors[0] // the page that the alert opens
	cfg, err := check.Decode(first.Type, first.Config)
	if err != nil {
		return err
	}
	ids := make([]int64, len(monitors))
	names := make([]string, len(monitors))
	for i, m := range monitors {
		ids[i], names[i] = m.ID, m.Name
	}
	payload, err := json.Marshal(notify.Event{
		Event: "domain.expiring", Domain: Display(d.Name), Status: first.Status, Time: now.UTC().Truncate(time.Millisecond),
		Monitor: notify.Monitor{ID: first.ID, Name: first.Name, Type: first.Type, Target: cfg.Target()},
		Message: message(d, names, now),
	})
	if err != nil {
		return err
	}
	list, _ := json.Marshal(ids)
	return j.st.Tx(ctx, func(q *store.Queries) error {
		n, err := q.EnqueueMonitorsNotify(ctx, store.EnqueueMonitorsNotifyParams{Payload: string(payload), Now: time.Now().UnixMilli(), MonitorIds: string(list)})
		if err != nil || n == 0 {
			return err // no channel linked: mark nothing, so linking one later still alerts
		}
		return q.SetDomainAlerted(ctx, store.SetDomainAlertedParams{AlertedDays: &mark, Name: d.Name})
	})
}

func message(d store.Domain, monitors []string, now time.Time) string {
	at := time.UnixMilli(*d.ExpiresAt)
	name, date, days := Display(d.Name), at.Local().Format(time.DateOnly), DaysLeft(at, now)
	msg := fmt.Sprintf("โดเมน %s จะหมดอายุในอีก %d วัน (%s)", name, days, date)
	switch {
	case !at.After(now):
		msg = fmt.Sprintf("โดเมน %s หมดอายุแล้ว (%s) ควรต่ออายุทันที", name, date)
	case days == 0:
		msg = fmt.Sprintf("โดเมน %s จะหมดอายุภายใน 24 ชั่วโมง (%s)", name, date)
	}
	msg += "\nmonitor ที่ใช้: " + strings.Join(monitors[:min(len(monitors), maxNames)], ", ")
	if more := len(monitors) - maxNames; more > 0 {
		msg += fmt.Sprintf(" และอีก %d ตัว", more)
	}
	return msg
}
