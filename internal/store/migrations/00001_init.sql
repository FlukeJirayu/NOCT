-- +goose Up
-- Times are unix milliseconds (INTEGER). Statuses are the lowercase enum.
-- auto_vacuum is set on the writer connection before this runs (it must precede the first table).
--
-- Large per-monitor tables (heartbeats_*, status_changes) have no foreign key: deleting a
-- monitor removes only its row, and a background job purges the rest in small batches
--. AUTOINCREMENT keeps a deleted monitor's id from being reused before then.

CREATE TABLE users (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    username      TEXT    NOT NULL UNIQUE,
    password_hash TEXT    NOT NULL,
    created_at    INTEGER NOT NULL
);

CREATE TABLE sessions (
    token_hash BLOB    PRIMARY KEY,
    user_id    INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    expires_at INTEGER NOT NULL
) WITHOUT ROWID;

CREATE TABLE api_keys (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    name         TEXT    NOT NULL,
    prefix       TEXT    NOT NULL,
    token_hash   BLOB    NOT NULL UNIQUE,
    created_at   INTEGER NOT NULL,
    expires_at   INTEGER,
    last_used_at INTEGER
);

CREATE TABLE monitors (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    name             TEXT    NOT NULL,
    type             TEXT    NOT NULL CHECK (type IN ('http', 'tcp', 'ping', 'dns', 'push')),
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
    updated_at       INTEGER NOT NULL
);

CREATE TABLE heartbeats_raw (
    monitor_id  INTEGER NOT NULL,
    time        INTEGER NOT NULL,
    status      TEXT    NOT NULL,
    response_ms INTEGER,
    message     TEXT,
    retries     INTEGER NOT NULL,
    down_count  INTEGER NOT NULL
);
CREATE INDEX heartbeats_raw_monitor_time ON heartbeats_raw (monitor_id, time);

-- pending counts as down; response stats come from up beats only.
CREATE TABLE heartbeats_10m (
    monitor_id  INTEGER NOT NULL,
    bucket      INTEGER NOT NULL,
    up          INTEGER NOT NULL,
    down        INTEGER NOT NULL,
    maintenance INTEGER NOT NULL,
    avg_ms      REAL,
    min_ms      INTEGER,
    max_ms      INTEGER,
    PRIMARY KEY (monitor_id, bucket)
) WITHOUT ROWID;

CREATE TABLE heartbeats_1h (
    monitor_id  INTEGER NOT NULL,
    bucket      INTEGER NOT NULL,
    up          INTEGER NOT NULL,
    down        INTEGER NOT NULL,
    maintenance INTEGER NOT NULL,
    avg_ms      REAL,
    min_ms      INTEGER,
    max_ms      INTEGER,
    PRIMARY KEY (monitor_id, bucket)
) WITHOUT ROWID;

CREATE TABLE status_changes (
    monitor_id      INTEGER NOT NULL,
    time            INTEGER NOT NULL,
    status          TEXT    NOT NULL,
    previous_status TEXT,
    message         TEXT
);
CREATE INDEX status_changes_monitor_time ON status_changes (monitor_id, time);

CREATE TABLE notifications (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    name          TEXT    NOT NULL,
    type          TEXT    NOT NULL CHECK (type IN ('line', 'discord', 'telegram', 'email', 'webhook')),
    is_default    INTEGER NOT NULL,
    config        TEXT    NOT NULL, -- JSON, secrets in plaintext; DB file is 0600
    created_at    INTEGER NOT NULL,
    last_error    TEXT,
    last_error_at INTEGER
);

CREATE TABLE monitor_notifications (
    monitor_id      INTEGER NOT NULL REFERENCES monitors (id) ON DELETE CASCADE,
    notification_id INTEGER NOT NULL REFERENCES notifications (id) ON DELETE CASCADE,
    PRIMARY KEY (monitor_id, notification_id)
) WITHOUT ROWID;
CREATE INDEX monitor_notifications_notification ON monitor_notifications (notification_id);

CREATE TABLE notify_jobs (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    notification_id INTEGER NOT NULL REFERENCES notifications (id) ON DELETE CASCADE,
    payload         TEXT    NOT NULL, -- JSON
    attempts        INTEGER NOT NULL,
    next_attempt_at INTEGER NOT NULL,
    created_at      INTEGER NOT NULL
);
CREATE INDEX notify_jobs_next_attempt ON notify_jobs (next_attempt_at);
CREATE INDEX notify_jobs_notification ON notify_jobs (notification_id);

CREATE TABLE cert_alerts_sent (
    monitor_id  INTEGER NOT NULL REFERENCES monitors (id) ON DELETE CASCADE,
    days        INTEGER NOT NULL,
    fingerprint TEXT    NOT NULL,
    PRIMARY KEY (monitor_id, days)
) WITHOUT ROWID;

-- +goose Down
DROP TABLE cert_alerts_sent;
DROP TABLE notify_jobs;
DROP TABLE monitor_notifications;
DROP TABLE notifications;
DROP TABLE status_changes;
DROP TABLE heartbeats_1h;
DROP TABLE heartbeats_10m;
DROP TABLE heartbeats_raw;
DROP TABLE monitors;
DROP TABLE api_keys;
DROP TABLE sessions;
DROP TABLE users;
