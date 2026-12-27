-- name: AlertLanguage :one
-- 'en' when not set. A stored value that is not known counts as 'th', as it does in notify.
SELECT CAST(COALESCE((
    SELECT CASE value WHEN 'en' THEN 'en' ELSE 'th' END FROM settings WHERE key = 'alert_language'
), 'en') AS TEXT) AS language;

-- name: SetAlertLanguage :exec
INSERT INTO settings (key, value) VALUES ('alert_language', ?)
ON CONFLICT (key) DO UPDATE SET value = excluded.value;

-- name: AutoMonitorMode :one
-- '' when not set: the server then takes the value of DOCKER_AUTO_MONITOR.
SELECT CAST(COALESCE((
    SELECT value FROM settings WHERE key = 'docker_auto_monitor'
), '') AS TEXT) AS mode;

-- name: SetAutoMonitorMode :exec
INSERT INTO settings (key, value) VALUES ('docker_auto_monitor', ?)
ON CONFLICT (key) DO UPDATE SET value = excluded.value;

-- name: AutoMonitorBaseline :one
-- Whether the watcher must first record the containers that exist, see SetAutoMonitorBaseline.
SELECT CAST(EXISTS (SELECT 1 FROM settings WHERE key = 'docker_auto_baseline') AS INTEGER) AS pending;

-- name: SetAutoMonitorBaseline :exec
-- Written when automatic monitors are turned on, and kept until the watcher has recorded the
-- containers of that moment, so a restart in between does not give each of them a monitor.
INSERT INTO settings (key, value) VALUES ('docker_auto_baseline', '1')
ON CONFLICT (key) DO NOTHING;

-- name: ClearAutoMonitorBaseline :exec
DELETE FROM settings WHERE key = 'docker_auto_baseline';
