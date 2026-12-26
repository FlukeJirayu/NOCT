-- name: InsertHeartbeat :exec
INSERT INTO heartbeats_raw (monitor_id, time, status, response_ms, message, retries, down_count)
VALUES (?, ?, ?, ?, ?, ?, ?);

-- name: LatestHeartbeat :one
-- Counters to resume from after restart.
SELECT * FROM heartbeats_raw WHERE monitor_id = ? ORDER BY time DESC LIMIT 1;

-- name: RecentHeartbeats :many
SELECT time, status, response_ms FROM heartbeats_raw WHERE monitor_id = ? ORDER BY time DESC LIMIT ?;

-- name: SumRollup10mSince :many
-- Uptime counts per monitor for the dashboard (pending counts as down).
SELECT monitor_id, CAST(sum(up) AS INTEGER) AS up, CAST(sum(down) AS INTEGER) AS down
FROM heartbeats_10m WHERE bucket >= ? GROUP BY monitor_id;

-- name: ListRawHeartbeats :many
SELECT * FROM heartbeats_raw
WHERE monitor_id = ? AND time >= ? AND time < ?
ORDER BY time LIMIT ?;

-- name: UpsertRollup10m :exec
-- Adds one beat. up/down/maintenance/unknown are 0 or 1 (pending counts as down), ms is NULL
-- unless up, and may be NULL for an up beat (upsideDown on a failed connection).
-- SQLite evaluates every SET expression against the old row.
-- shortcut: avg weights by up, so a timed beat after an untimed up beat is under-weighted; add a sample count column if that matters.
INSERT INTO heartbeats_10m (monitor_id, bucket, up, down, maintenance, unknown, avg_ms, min_ms, max_ms)
VALUES (@monitor_id, @bucket, @up, @down, @maintenance, @unknown, @ms, @ms, @ms)
ON CONFLICT (monitor_id, bucket) DO UPDATE SET
    avg_ms = CASE WHEN excluded.avg_ms IS NOT NULL THEN (coalesce(avg_ms, 0) * up + excluded.avg_ms) / (up + 1) ELSE avg_ms END,
    min_ms = CASE WHEN excluded.avg_ms IS NOT NULL THEN min(coalesce(min_ms, excluded.min_ms), excluded.min_ms) ELSE min_ms END,
    max_ms = CASE WHEN excluded.avg_ms IS NOT NULL THEN max(coalesce(max_ms, excluded.max_ms), excluded.max_ms) ELSE max_ms END,
    up = up + excluded.up,
    down = down + excluded.down,
    maintenance = maintenance + excluded.maintenance,
    unknown = unknown + excluded.unknown;

-- name: UpsertRollup1h :exec
-- Same as UpsertRollup10m for the 1h table.
INSERT INTO heartbeats_1h (monitor_id, bucket, up, down, maintenance, unknown, avg_ms, min_ms, max_ms)
VALUES (@monitor_id, @bucket, @up, @down, @maintenance, @unknown, @ms, @ms, @ms)
ON CONFLICT (monitor_id, bucket) DO UPDATE SET
    avg_ms = CASE WHEN excluded.avg_ms IS NOT NULL THEN (coalesce(avg_ms, 0) * up + excluded.avg_ms) / (up + 1) ELSE avg_ms END,
    min_ms = CASE WHEN excluded.avg_ms IS NOT NULL THEN min(coalesce(min_ms, excluded.min_ms), excluded.min_ms) ELSE min_ms END,
    max_ms = CASE WHEN excluded.avg_ms IS NOT NULL THEN max(coalesce(max_ms, excluded.max_ms), excluded.max_ms) ELSE max_ms END,
    up = up + excluded.up,
    down = down + excluded.down,
    maintenance = maintenance + excluded.maintenance,
    unknown = unknown + excluded.unknown;

-- name: ListRollup10m :many
SELECT * FROM heartbeats_10m
WHERE monitor_id = ? AND bucket >= ? AND bucket < ?
ORDER BY bucket LIMIT ?;

-- name: ListRollup1h :many
SELECT * FROM heartbeats_1h
WHERE monitor_id = ? AND bucket >= ? AND bucket < ?
ORDER BY bucket LIMIT ?;

-- name: InsertStatusChange :exec
INSERT INTO status_changes (monitor_id, time, status, previous_status, message)
VALUES (?, ?, ?, ?, ?);

-- name: LatestStatusChange :one
-- lastConfirmed after restart comes from the latest row.
SELECT * FROM status_changes WHERE monitor_id = ? ORDER BY time DESC LIMIT 1;

-- name: ListStatusChanges :many
SELECT * FROM status_changes WHERE monitor_id = ? AND time < ?
ORDER BY time DESC LIMIT ?;

-- name: ListRecentChanges :many
-- Changes of every monitor. Rows of deleted monitors wait for the purge job, so join.
SELECT c.*, m.name AS monitor_name FROM status_changes c JOIN monitors m ON m.id = c.monitor_id
WHERE c.time >= @since AND (CAST(@status AS TEXT) = '' OR c.status = @status)
ORDER BY c.time DESC LIMIT @max;

-- name: MonitorTotals10mSince :one
-- Uptime and up-beat response time for one monitor. ms_sum / ms_n is the
-- average response weighted by up beats.
SELECT CAST(coalesce(sum(up), 0) AS INTEGER) AS up, CAST(coalesce(sum(down), 0) AS INTEGER) AS down,
       CAST(coalesce(sum(avg_ms * up), 0) AS REAL) AS ms_sum,
       CAST(coalesce(sum(CASE WHEN avg_ms IS NOT NULL THEN up END), 0) AS INTEGER) AS ms_n
FROM heartbeats_10m WHERE monitor_id = ? AND bucket >= ?;

-- name: MonitorTotals1hSince :one
SELECT CAST(coalesce(sum(up), 0) AS INTEGER) AS up, CAST(coalesce(sum(down), 0) AS INTEGER) AS down
FROM heartbeats_1h WHERE monitor_id = ? AND bucket >= ?;

-- name: OverviewTotals10m :many
-- MonitorTotals10mSince for every monitor, per @step ms. The step that holds @split gives two
-- rows, one on each side. CROSS JOIN makes SQLite start from monitors: that uses the primary
-- key of the rollup and skips deleted monitors that wait for the purge job.
SELECT m.id, m.name, m.type,
       CAST(h.bucket / CAST(@step AS INTEGER) AS INTEGER) * CAST(@step AS INTEGER) AS point,
       CAST(h.bucket >= @split AS INTEGER) AS is_current, CAST(min(h.bucket) AS INTEGER) AS first_bucket,
       CAST(sum(h.up) AS INTEGER) AS up, CAST(sum(h.down) AS INTEGER) AS down,
       CAST(coalesce(sum(h.avg_ms * h.up), 0) AS REAL) AS ms_sum,
       CAST(coalesce(sum(CASE WHEN h.avg_ms IS NOT NULL THEN h.up END), 0) AS INTEGER) AS ms_n
FROM monitors m CROSS JOIN heartbeats_10m h ON h.monitor_id = m.id
WHERE h.bucket >= @since
GROUP BY m.id, point, is_current ORDER BY m.id, point, is_current;

-- name: OverviewTotals1h :many
-- Same as OverviewTotals10m for the 1h table.
SELECT m.id, m.name, m.type,
       CAST(h.bucket / CAST(@step AS INTEGER) AS INTEGER) * CAST(@step AS INTEGER) AS point,
       CAST(h.bucket >= @split AS INTEGER) AS is_current, CAST(min(h.bucket) AS INTEGER) AS first_bucket,
       CAST(sum(h.up) AS INTEGER) AS up, CAST(sum(h.down) AS INTEGER) AS down,
       CAST(coalesce(sum(h.avg_ms * h.up), 0) AS REAL) AS ms_sum,
       CAST(coalesce(sum(CASE WHEN h.avg_ms IS NOT NULL THEN h.up END), 0) AS INTEGER) AS ms_n
FROM monitors m CROSS JOIN heartbeats_1h h ON h.monitor_id = m.id
WHERE h.bucket >= @since
GROUP BY m.id, point, is_current ORDER BY m.id, point, is_current;

-- name: OverviewUptime1h :many
SELECT CAST(sum(h.up) AS INTEGER) AS up, CAST(sum(h.down) AS INTEGER) AS down
FROM monitors m CROSS JOIN heartbeats_1h h ON h.monitor_id = m.id
WHERE h.bucket >= @since GROUP BY m.id;

-- name: ClearLatestCounters :exec
-- A maintenance window that starts or ends resets the counters without a check, and
-- LatestHeartbeat is where a restart reads them.
UPDATE heartbeats_raw SET retries = 0, down_count = 0
WHERE rowid = (SELECT h.rowid FROM heartbeats_raw h WHERE h.monitor_id = ? ORDER BY h.time DESC LIMIT 1);
