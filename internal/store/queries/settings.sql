-- name: AlertLanguage :one
-- 'en' when not set. A stored value that is not known counts as 'th', as it does in notify.
SELECT CAST(COALESCE((
    SELECT CASE value WHEN 'en' THEN 'en' ELSE 'th' END FROM settings WHERE key = 'alert_language'
), 'en') AS TEXT) AS language;

-- name: SetAlertLanguage :exec
INSERT INTO settings (key, value) VALUES ('alert_language', ?)
ON CONFLICT (key) DO UPDATE SET value = excluded.value;
