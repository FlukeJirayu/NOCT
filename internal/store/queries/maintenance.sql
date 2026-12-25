-- name: ListMaintenanceWindows :many
SELECT * FROM maintenance_windows ORDER BY id;

-- name: GetMaintenanceWindow :one
SELECT * FROM maintenance_windows WHERE id = ?;

-- name: ListMaintenanceMonitors :many
SELECT * FROM maintenance_window_monitors ORDER BY window_id, monitor_id;

-- name: CreateMaintenanceWindow :one
INSERT INTO maintenance_windows (
    name, note, target, tag, kind, starts_at, ends_at, days, start_time, duration_min, zone, end_date, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: UpdateMaintenanceWindow :one
-- cut_at is given too: it stays while the schedule does.
UPDATE maintenance_windows SET
    name = ?, note = ?, target = ?, tag = ?, kind = ?, starts_at = ?, ends_at = ?, days = ?, start_time = ?,
    duration_min = ?, zone = ?, end_date = ?, cut_at = ?, updated_at = ?
WHERE id = ?
RETURNING *;

-- name: EndMaintenanceWindow :exec
UPDATE maintenance_windows SET
    ends_at = CASE kind WHEN 'once' THEN CAST(@at AS INTEGER) END,
    cut_at = CASE kind WHEN 'weekly' THEN CAST(@at AS INTEGER) END,
    updated_at = CAST(@at AS INTEGER)
WHERE id = @id;

-- name: DeleteMaintenanceWindow :execrows
DELETE FROM maintenance_windows WHERE id = ?;

-- name: ClearMaintenanceMonitors :exec
DELETE FROM maintenance_window_monitors WHERE window_id = ?;

-- name: AddMaintenanceMonitor :exec
INSERT INTO maintenance_window_monitors (window_id, monitor_id) VALUES (?, ?);

-- name: PurgeMaintenanceWindows :execrows
-- Only one-time windows end for good; a weekly one is a plan that somebody may extend.
DELETE FROM maintenance_windows WHERE kind = 'once' AND ends_at < ?;
