-- name: ListNotifications :many
SELECT * FROM notifications ORDER BY id;

-- name: GetNotification :one
SELECT * FROM notifications WHERE id = ?;

-- name: CreateNotification :one
INSERT INTO notifications (name, type, is_default, config, created_at)
VALUES (?, ?, ?, ?, ?)
RETURNING *;

-- name: UpdateNotification :one
UPDATE notifications SET name = ?, is_default = ?, config = ? WHERE id = ?
RETURNING *;

-- name: DeleteNotification :execrows
DELETE FROM notifications WHERE id = ?;

-- name: SetNotificationError :exec
-- error NULL clears it after a successful send.
UPDATE notifications SET last_error = sqlc.narg(error), last_error_at = sqlc.narg(at) WHERE id = sqlc.arg(id);

-- name: EnqueueMonitorNotify :many
-- One job per channel linked to the monitor. Returns the job ids.
INSERT INTO notify_jobs (notification_id, payload, attempts, next_attempt_at, created_at)
SELECT notification_id, sqlc.arg(payload), 0, sqlc.arg(now), sqlc.arg(now)
FROM monitor_notifications WHERE monitor_id = sqlc.arg(monitor_id)
RETURNING id;

-- name: EnqueueNotify :exec
INSERT INTO notify_jobs (notification_id, payload, attempts, next_attempt_at, created_at)
VALUES (sqlc.arg(notification_id), sqlc.arg(payload), 0, sqlc.arg(now), sqlc.arg(now));

-- name: DueNotifyJobs :many
-- Only the oldest job of each channel is eligible, so a later message (up) never passes
-- an earlier one (down) that is waiting for a retry.
SELECT j.id, j.notification_id, j.payload, j.attempts, n.type, n.config
FROM notify_jobs j
JOIN notifications n ON n.id = j.notification_id
WHERE j.id IN (SELECT MIN(id) FROM notify_jobs GROUP BY notification_id)
  AND j.next_attempt_at <= ?
ORDER BY j.id;

-- name: CountNotifyJobs :one
SELECT COUNT(*) FROM notify_jobs;

-- name: DeleteNotifyJob :exec
DELETE FROM notify_jobs WHERE id = ?;

-- name: RetryNotifyJob :exec
UPDATE notify_jobs SET attempts = ?, next_attempt_at = ? WHERE id = ?;

-- name: LastDownSince :one
-- When the current outage began: the latest change to down before now.
SELECT CAST(COALESCE(MAX(time), 0) AS INTEGER) FROM status_changes
WHERE monitor_id = ? AND status = 'down';
