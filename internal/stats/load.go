package stats

import (
	"context"
	"database/sql"
	"errors"

	"github.com/FlukeJirayu/NOCT/internal/monitor"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

// LoadState rebuilds a monitor's engine state after a restart:
// status from monitors.status, lastConfirmed from the latest status_changes row,
// counters from the latest heartbeat.
func LoadState(ctx context.Context, q *store.Queries, m store.Monitor) (monitor.State, error) {
	st := monitor.State{Status: monitor.Status(m.Status)}
	st.Failed = st.Status == monitor.Down || st.Status == monitor.Maintenance // also when the beat is purged

	change, err := q.LatestStatusChange(ctx, m.ID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return monitor.State{}, err
	case change.Status == string(monitor.Up) || change.Status == string(monitor.Down):
		st.LastConfirmed = monitor.Status(change.Status)
	}

	beat, err := q.LatestHeartbeat(ctx, m.ID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return monitor.State{}, err
	// A pause, resume or reset after the last beat cleared the counters.
	case change.Time > beat.Time:
	default:
		st.Retries, st.DownCount = int(beat.Retries), int(beat.DownCount)
		st.Failed = beat.Status != string(monitor.Up)
	}
	return st, nil
}
