// Package purge deletes data past its retention and the data of deleted
// monitors. It works in small batches with pauses in between, so the heartbeat
// writer, which shares the single write connection, never waits long.
package purge

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/store"
)

// Retention per table; the heartbeats and memory APIs reject ranges past it. 1h keeps
// a day over a year so a "1y" chart is full. Incidents counts from the end of the incident,
// and is also how long a one-time maintenance window is kept after its end.
var Retention = struct{ Raw, TenMin, Hour, Incidents time.Duration }{
	Raw: 7 * 24 * time.Hour, TenMin: 30 * 24 * time.Hour, Hour: 366 * 24 * time.Hour, Incidents: 366 * 24 * time.Hour,
}

const (
	batch        = 1000                  // rows per delete transaction
	pause        = 20 * time.Millisecond // between transactions, so the writer gets its turn
	every        = 10 * time.Minute
	firstDelay   = time.Minute
	vacuumPages  = 500
	maxBatchWarn = 200 * time.Millisecond
)

// Each statement deletes at most `batch` rows of one monitor older than a cutoff, using
// the (monitor_id, time|bucket) index or primary key.
var tables = []struct{ name, sql string }{
	{"heartbeats_raw", `DELETE FROM heartbeats_raw WHERE rowid IN
		(SELECT rowid FROM heartbeats_raw WHERE monitor_id = ?1 AND time < ?2 LIMIT ?3)`},
	{"heartbeats_10m", `DELETE FROM heartbeats_10m WHERE monitor_id = ?1 AND bucket IN
		(SELECT bucket FROM heartbeats_10m WHERE monitor_id = ?1 AND bucket < ?2 LIMIT ?3)`},
	{"heartbeats_1h", `DELETE FROM heartbeats_1h WHERE monitor_id = ?1 AND bucket IN
		(SELECT bucket FROM heartbeats_1h WHERE monitor_id = ?1 AND bucket < ?2 LIMIT ?3)`},
	{"status_changes", `DELETE FROM status_changes WHERE rowid IN
		(SELECT rowid FROM status_changes WHERE monitor_id = ?1 AND time < ?2 LIMIT ?3)`},
	{"incidents", `DELETE FROM incidents WHERE id IN
		(SELECT id FROM incidents WHERE monitor_id = ?1 AND started_at < ?2
		AND coalesce(ended_at, 9223372036854775806) < ?2 LIMIT ?3)`}, // ongoing: only with its monitor
}

// memoryTables hold samples per memory series instead of per monitor. A container's series
// goes once its last sample has expired.
var memoryTables = []struct{ name, sql string }{
	{"memory_raw", `DELETE FROM memory_raw WHERE series_id = ?1 AND time IN
		(SELECT time FROM memory_raw WHERE series_id = ?1 AND time < ?2 LIMIT ?3)`},
	{"memory_10m", `DELETE FROM memory_10m WHERE series_id = ?1 AND bucket IN
		(SELECT bucket FROM memory_10m WHERE series_id = ?1 AND bucket < ?2 LIMIT ?3)`},
}

// Job runs purge passes. Not safe for concurrent Pass calls.
type Job struct {
	st   *store.Store
	log  *slog.Logger
	done map[int64]bool // deleted monitors already fully purged in this process
	// Longest single delete transaction of the last pass, for tests and the log.
	MaxBatch time.Duration
}

func New(st *store.Store, log *slog.Logger) *Job {
	return &Job{st: st, log: log, done: map[int64]bool{}}
}

// Run makes a pass a minute after start and then every 10 minutes until ctx ends.
func (j *Job) Run(ctx context.Context) {
	t := time.NewTimer(firstDelay)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		start := time.Now()
		n, err := j.Pass(ctx)
		switch {
		case err != nil && ctx.Err() == nil:
			j.log.Error("purge", "err", err)
		case n > 0:
			j.log.Info("purge", "rows", n, "took", time.Since(start).Round(time.Millisecond).String(), "max_batch", j.MaxBatch.Round(time.Millisecond).String())
		}
		t.Reset(every)
	}
}

// Pass deletes everything due now and returns the number of rows deleted.
func (j *Job) Pass(ctx context.Context) (int64, error) {
	j.MaxBatch = 0
	now := time.Now()
	live, maxID, err := j.ids(ctx)
	if err != nil {
		return 0, err
	}
	cutoff := map[string]int64{
		"heartbeats_raw": now.Add(-Retention.Raw).UnixMilli(),
		"heartbeats_10m": now.Add(-Retention.TenMin).UnixMilli(),
		"heartbeats_1h":  now.Add(-Retention.Hour).UnixMilli(),
		"status_changes": math.MinInt64, // kept while the monitor exists
		"incidents":      now.Add(-Retention.Incidents).UnixMilli(),
		"memory_raw":     now.Add(-Retention.Raw).UnixMilli(),
		"memory_10m":     now.Add(-Retention.TenMin).UnixMilli(),
	}
	var total int64
	for id := int64(1); id <= maxID; id++ {
		if j.done[id] {
			continue
		}
		deleted := !live[id]
		for _, tb := range tables {
			c := cutoff[tb.name]
			if deleted {
				c = math.MaxInt64
			}
			n, err := j.drain(ctx, tb.sql, id, c)
			total += n
			if err != nil {
				return total, fmt.Errorf("%s monitor %d: %w", tb.name, id, err)
			}
		}
		if deleted {
			j.done[id] = true
		}
	}
	n, err := j.memory(ctx, cutoff)
	total += n
	if err != nil {
		return total, err
	}
	// Nobody makes enough of them by hand, but a deploy script can.
	n, err = j.st.PurgeMaintenanceWindows(ctx, new(cutoff["incidents"]))
	total += n
	if err != nil {
		return total, err
	}
	return total, j.vacuum(ctx)
}

func (j *Job) memory(ctx context.Context, cutoff map[string]int64) (int64, error) {
	ids, err := store.New(j.st.R).ListMemorySeriesIDs(ctx)
	if err != nil {
		return 0, err
	}
	var total int64
	for _, id := range ids {
		for _, tb := range memoryTables {
			n, err := j.drain(ctx, tb.sql, id, cutoff[tb.name])
			total += n
			if err != nil {
				return total, fmt.Errorf("%s series %d: %w", tb.name, id, err)
			}
		}
	}
	return total, j.st.DeleteEmptyMemorySeries(ctx)
}

// ids returns the existing monitor ids and the highest id ever given out (ids are never
// reused, so every id up to it that is not live belongs to a deleted monitor).
// maxID is read first: a monitor created between the two reads is then above it and
// skipped, instead of looking deleted.
func (j *Job) ids(ctx context.Context) (map[int64]bool, int64, error) {
	var maxID int64
	if err := j.st.R.QueryRowContext(ctx, `SELECT coalesce(max(seq), 0) FROM sqlite_sequence WHERE name = 'monitors'`).Scan(&maxID); err != nil {
		return nil, 0, err
	}
	rows, err := j.st.R.QueryContext(ctx, `SELECT id FROM monitors`)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()
	live := map[int64]bool{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, 0, err
		}
		live[id] = true
	}
	return live, maxID, rows.Err()
}

func (j *Job) drain(ctx context.Context, sql string, id, cutoff int64) (int64, error) {
	var total int64
	for {
		start := time.Now()
		res, err := j.st.W.ExecContext(ctx, sql, id, cutoff, batch)
		if err != nil {
			return total, err
		}
		if d := time.Since(start); d > j.MaxBatch {
			j.MaxBatch = d
			if d > maxBatchWarn {
				j.log.Warn("slow purge batch", "took", d.String())
			}
		}
		n, _ := res.RowsAffected()
		total += n
		if n < batch {
			return total, nil
		}
		select {
		case <-ctx.Done():
			return total, ctx.Err()
		case <-time.After(pause):
		}
	}
}

// vacuum returns freed pages to the OS a few hundred at a time (auto_vacuum=INCREMENTAL).
func (j *Job) vacuum(ctx context.Context) error {
	last := int64(math.MaxInt64)
	for {
		var free int64
		if err := j.st.R.QueryRowContext(ctx, `PRAGMA freelist_count`).Scan(&free); err != nil || free == 0 {
			return err
		}
		if free >= last {
			return nil // not shrinking (e.g. a DB without auto_vacuum): stop rather than spin
		}
		last = free
		start := time.Now()
		if _, err := j.st.W.ExecContext(ctx, fmt.Sprintf(`PRAGMA incremental_vacuum(%d)`, vacuumPages)); err != nil {
			return err
		}
		if d := time.Since(start); d > j.MaxBatch {
			j.MaxBatch = d
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pause):
		}
	}
}
