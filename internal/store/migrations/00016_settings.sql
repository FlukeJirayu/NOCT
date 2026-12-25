-- settings: options of the whole server, one row each. A missing row means the default, which is
-- in the query that reads it.
--
-- alert_language: 'th' or 'en'. Alerts were only in Thai before this table, so an installation
-- that is in use keeps Thai. A new one has no user or monitor yet and gets the default.

-- +goose Up
CREATE TABLE settings (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
) WITHOUT ROWID;

INSERT INTO settings (key, value)
SELECT 'alert_language', 'th'
WHERE EXISTS (SELECT 1 FROM users) OR EXISTS (SELECT 1 FROM monitors);

-- +goose Down
DROP TABLE settings;
