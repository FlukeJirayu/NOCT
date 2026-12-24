-- name: ListMonitors :many
SELECT * FROM monitors ORDER BY id;

-- name: GetMonitor :one
SELECT * FROM monitors WHERE id = ?;

-- name: GetMonitorByPushToken :one
SELECT * FROM monitors WHERE push_token = ?;

-- name: CreateMonitor :one
INSERT INTO monitors (
    name, type, interval_s, retry_interval_s, timeout_s, retries, resend_every,
    upside_down, status, tags, config, push_token, created_at, updated_at, auto_containers
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: UpdateMonitor :one
UPDATE monitors SET
    name = ?, interval_s = ?, retry_interval_s = ?, timeout_s = ?, retries = ?,
    resend_every = ?, upside_down = ?, tags = ?, config = ?, updated_at = ?,
    auto_containers = ?
WHERE id = ?
RETURNING *;

-- name: SetMonitorStatus :exec
UPDATE monitors SET status = ? WHERE id = ?;

-- name: SetMonitorCert :exec
UPDATE monitors SET cert_expires_at = ?, cert_issuer = ? WHERE id = ?;

-- name: SetMonitorPinned :execrows
-- Leaves updated_at alone: pinning is not an edit.
UPDATE monitors SET pinned = ? WHERE id = ?;

-- name: DeleteMonitor :execrows
-- Only the monitor row; its history is purged in the background.
DELETE FROM monitors WHERE id = ?;

-- name: ListMonitorNotificationIDs :many
SELECT notification_id FROM monitor_notifications WHERE monitor_id = ? ORDER BY notification_id;

-- name: CountMonitorChannels :many
-- Channels per monitor, and how many of them failed their last delivery. A monitor
-- without channels has no row.
SELECT mn.monitor_id, COUNT(*) AS channels, COUNT(n.last_error) AS failing
FROM monitor_notifications mn
JOIN notifications n ON n.id = mn.notification_id
GROUP BY mn.monitor_id;

-- name: AddMonitorNotification :exec
INSERT INTO monitor_notifications (monitor_id, notification_id) VALUES (?, ?);

-- name: AttachMonitorNotification :exec
-- Keeps a link that exists.
INSERT INTO monitor_notifications (monitor_id, notification_id) VALUES (?, ?) ON CONFLICT DO NOTHING;

-- name: ClearMonitorNotifications :exec
DELETE FROM monitor_notifications WHERE monitor_id = ?;

-- name: ListNotificationRefs :many
-- For validating notificationIds and picking defaults.
SELECT id, is_default FROM notifications ORDER BY id;

-- name: ListCertAlerts :many
SELECT days, fingerprint FROM cert_alerts_sent WHERE monitor_id = ?;

-- name: ClearCertAlerts :exec
DELETE FROM cert_alerts_sent WHERE monitor_id = ?;

-- name: AddCertAlert :exec
INSERT OR IGNORE INTO cert_alerts_sent (monitor_id, days, fingerprint) VALUES (?, ?, ?);
