-- name: ListDomains :many
SELECT * FROM domains;

-- name: SaveDomain :exec
INSERT OR REPLACE INTO domains (name, state, error, expires_at, registrar, found_at, checked_at, next_check_at, failures, alerted_days, missing_alerted)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: SetDomainAlerted :exec
UPDATE domains SET alerted_days = ?, missing_alerted = ? WHERE name = ?;

-- name: DeleteDomain :exec
DELETE FROM domains WHERE name = ?;

-- name: EnqueueMonitorsNotify :execrows
-- One job per channel, also when it is linked to several of the monitors. monitor_ids is a JSON array.
INSERT INTO notify_jobs (notification_id, payload, attempts, next_attempt_at, created_at)
SELECT DISTINCT notification_id, sqlc.arg(payload), 0, sqlc.arg(now), sqlc.arg(now)
FROM monitor_notifications WHERE monitor_id IN (SELECT value FROM json_each(CAST(sqlc.arg(monitor_ids) AS TEXT)));
