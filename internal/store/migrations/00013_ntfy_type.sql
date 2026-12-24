-- Allow notification type 'ntfy'. The table is rebuilt as monitors is in 00011, with foreign
-- keys off so that dropping the old table does not cascade into links and queued alerts.

-- +goose NO TRANSACTION
-- +goose Up
PRAGMA foreign_keys = OFF;
-- +goose StatementBegin
BEGIN;
CREATE TABLE notifications_new (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    name          TEXT    NOT NULL,
    type          TEXT    NOT NULL CHECK (type IN ('line', 'discord', 'telegram', 'email', 'webhook', 'ntfy')),
    is_default    INTEGER NOT NULL,
    config        TEXT    NOT NULL, -- JSON, secrets in plaintext; DB file is 0600
    created_at    INTEGER NOT NULL,
    last_error    TEXT,
    last_error_at INTEGER
);
INSERT INTO notifications_new SELECT * FROM notifications;
UPDATE sqlite_sequence SET seq = (SELECT seq FROM sqlite_sequence WHERE name = 'notifications')
    WHERE name = 'notifications_new';
INSERT INTO sqlite_sequence (name, seq)
    SELECT 'notifications_new', seq FROM sqlite_sequence WHERE name = 'notifications'
    AND NOT EXISTS (SELECT 1 FROM sqlite_sequence WHERE name = 'notifications_new');
DROP TABLE notifications;
ALTER TABLE notifications_new RENAME TO notifications;
COMMIT;
-- +goose StatementEnd
PRAGMA foreign_keys = ON;

-- +goose Down
-- Not reversible without losing ntfy channels; restore from a backup instead.
SELECT 1;
