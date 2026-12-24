package store

import (
	"context"
	"math"
	"path/filepath"
	"strings"
	"testing"
)

// Each filter of the incident list reads its own index, with and without table statistics.
func TestIncidentQueryPlans(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	for _, q := range []string{
		`WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c WHERE x < 20)
		INSERT INTO monitors (name, type, interval_s, timeout_s, retries, resend_every, upside_down, status, tags, config, created_at, updated_at)
		SELECT 'm' || x, 'http', 60, 10, 0, 0, 0, 'up', '[]', '{}', 1, 1 FROM c`,
		`WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c WHERE x < 5000)
		INSERT INTO incidents (monitor_id, started_at, ended_at, alerts_recorded) SELECT x % 20 + 1, x * 1000, x * 1000 + 500, 1 FROM c`,
		`INSERT INTO incidents (monitor_id, started_at, alerts_recorded) SELECT id, 6000000 + id, 1 FROM monitors WHERE id < 10`,
	} {
		if _, err := st.W.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	const at, last = int64(math.MaxInt64), int64(math.MaxInt64)
	for _, analyzed := range []bool{false, true} {
		if analyzed {
			if _, err := st.W.ExecContext(ctx, "ANALYZE"); err != nil {
				t.Fatal(err)
			}
		}
		for _, tc := range []struct {
			name, query string
			args        []any
			want        string
		}{
			{"no filter", listIncidents, []any{1, at, at, last, 50}, "incidents_started (started_at<?)"},
			{"ended", listIncidents, []any{0, at, at, last, 50}, "incidents_started (started_at<?)"},
			{"monitor", listMonitorIncidents, []any{1, 1, 0, at, at, last, 50}, "incidents_monitor_started (monitor_id=? AND started_at<?)"},
			{"monitor, ended, since", listMonitorIncidents, []any{1, 0, 4_900_000, at, at, last, 50}, "incidents_monitor_started (monitor_id=? AND started_at<?)"},
			{"ongoing", listOngoingIncidents, []any{0, at, at, last, 50}, "incidents_ongoing"},
			{"ongoing, monitor", listOngoingIncidents, []any{1, at, at, last, 50}, "incidents_ongoing"},
			{"since", listIncidentsSince, []any{4_900_000, 1, at, at, last, 50}, "incidents_ended (ended_at>?)"},
			{"since, ended", listIncidentsSince, []any{4_900_000, 0, at, at, last, 50}, "incidents_ended (ended_at>?)"},
		} {
			rows, err := st.R.QueryContext(ctx, "EXPLAIN QUERY PLAN "+tc.query, tc.args...)
			if err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			var plan []string
			for rows.Next() {
				var id, parent, unused int
				var detail string
				if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
					t.Fatal(err)
				}
				plan = append(plan, detail)
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			t.Logf("analyzed %v, %s: %s", analyzed, tc.name, strings.Join(plan, "; "))
			if !strings.Contains(strings.Join(plan, "\n"), tc.want) {
				t.Errorf("analyzed %v, %s = %q, want %s", analyzed, tc.name, plan, tc.want)
			}
		}
	}
}
