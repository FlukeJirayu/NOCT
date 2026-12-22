-- name: UpsertMemorySeries :one
-- The no-op update makes RETURNING give the id of an existing row too.
INSERT INTO memory_series (name) VALUES (?)
ON CONFLICT (name) DO UPDATE SET name = excluded.name
RETURNING id;

-- name: GetMemorySeries :one
SELECT id FROM memory_series WHERE name = ?;

-- name: InsertMemoryRaw :exec
-- OR REPLACE: the clock may be set back onto a time that is already stored.
INSERT OR REPLACE INTO memory_raw (series_id, time, used_bytes) VALUES (?, ?, ?);

-- name: UpsertMemory10m :exec
-- SQLite evaluates every SET expression against the old row.
INSERT INTO memory_10m (series_id, bucket, samples, avg_bytes, min_bytes, max_bytes)
VALUES (@series_id, @bucket, 1, @used, @used, @used)
ON CONFLICT (series_id, bucket) DO UPDATE SET
    avg_bytes = (avg_bytes * samples + excluded.avg_bytes) / (samples + 1),
    min_bytes = min(min_bytes, excluded.min_bytes),
    max_bytes = max(max_bytes, excluded.max_bytes),
    samples = samples + 1;

-- name: ListMemoryRaw :many
SELECT time, used_bytes FROM memory_raw
WHERE series_id = ? AND time >= ? AND time < ?
ORDER BY time;

-- name: ListMemory10m :many
SELECT bucket, avg_bytes, max_bytes FROM memory_10m
WHERE series_id = ? AND bucket >= ? AND bucket < ?
ORDER BY bucket;

-- name: ListMemory1h :many
SELECT CAST(bucket / 3600000 AS INTEGER) * 3600000 AS hour,
    CAST(sum(avg_bytes * samples) / sum(samples) AS REAL) AS avg_bytes,
    CAST(max(max_bytes) AS INTEGER) AS max_bytes
FROM memory_10m
WHERE series_id = ? AND bucket >= ? AND bucket < ?
GROUP BY 1 ORDER BY 1;

-- name: ListMemoryMinimums :many
-- The lowest use of each series in each hour, oldest first.
SELECT s.name, CAST(m.bucket / 3600000 AS INTEGER) * 3600000 AS hour, CAST(min(m.min_bytes) AS INTEGER) AS min_bytes
FROM memory_10m m JOIN memory_series s ON s.id = m.series_id
WHERE m.bucket >= ?
GROUP BY s.name, hour ORDER BY s.name, hour;

-- name: ListMemorySeriesIDs :many
SELECT id FROM memory_series ORDER BY id;

-- name: DeleteEmptyMemorySeries :exec
DELETE FROM memory_series
WHERE NOT EXISTS (SELECT 1 FROM memory_raw WHERE series_id = memory_series.id)
    AND NOT EXISTS (SELECT 1 FROM memory_10m WHERE series_id = memory_series.id);
