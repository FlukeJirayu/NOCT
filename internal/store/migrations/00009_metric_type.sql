-- Allow monitor type 'metric'. The table is rebuilt as in 00002, which explains why foreign
-- keys are off and why the AUTOINCREMENT counter is carried over. SELECT * copies by position,
-- so the columns are in the order the table has now: auto_containers (00008) comes last.

-- +goose NO TRANSACTION
-- +goose Up
PRAGMA foreign_keys = OFF;
-- +goose StatementBegin
BEGIN;
CREATE TABLE monitors_new (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    name             TEXT    NOT NULL,
    type             TEXT    NOT NULL CHECK (type IN ('http', 'tcp', 'ping', 'dns', 'push', 'docker', 'memory', 'metric')),
    interval_s       INTEGER NOT NULL,
    retry_interval_s INTEGER,
    timeout_s        INTEGER NOT NULL,
    retries          INTEGER NOT NULL,
    resend_every     INTEGER NOT NULL,
    upside_down      INTEGER NOT NULL,
    status           TEXT    NOT NULL CHECK (status IN ('up', 'down', 'pending', 'maintenance', 'paused')),
    tags             TEXT    NOT NULL, -- JSON array of strings
    config           TEXT    NOT NULL, -- JSON object for `type`
    push_token       TEXT    UNIQUE,
    cert_expires_at  INTEGER,
    cert_issuer      TEXT,
    created_at       INTEGER NOT NULL,
    updated_at       INTEGER NOT NULL,
    auto_containers  TEXT -- JSON array, see 00008
);
INSERT INTO monitors_new SELECT * FROM monitors;
-- sqlite_sequence has no unique key on name, so update the row the copy created, or add
-- one when there were no rows to copy (every monitor deleted).
UPDATE sqlite_sequence SET seq = (SELECT seq FROM sqlite_sequence WHERE name = 'monitors')
    WHERE name = 'monitors_new';
INSERT INTO sqlite_sequence (name, seq)
    SELECT 'monitors_new', seq FROM sqlite_sequence WHERE name = 'monitors'
    AND NOT EXISTS (SELECT 1 FROM sqlite_sequence WHERE name = 'monitors_new');
DROP TABLE monitors;
ALTER TABLE monitors_new RENAME TO monitors;
COMMIT;
-- +goose StatementEnd
PRAGMA foreign_keys = ON;

-- +goose Down
-- Not reversible without losing metric monitors; restore from a backup instead.
SELECT 1;
