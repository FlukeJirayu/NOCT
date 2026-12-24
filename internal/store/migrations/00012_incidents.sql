-- incidents: one row per outage of a monitor, from its change to down until its next change to
-- any other status. Written together with status_changes. Like that table it has no foreign key
-- to monitors: the purge job removes the rows of deleted monitors, and incidents that ended more
-- than a year ago. end_reason is NULL while ongoing, and when the reason is not known.
--
-- incident_notifications: the channels that the down alert of an incident went to. name and type
-- are copies, and notification_id has no foreign key, so a deleted channel stays in the history.
-- outcome is 'sent' or 'failed'. NULL is pending while the job is in notify_jobs; without a job
-- the alert never went out (the channel was deleted first).

-- +goose Up
CREATE TABLE incidents (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    monitor_id      INTEGER NOT NULL,
    started_at      INTEGER NOT NULL,
    ended_at        INTEGER, -- NULL while ongoing
    end_reason      TEXT,    -- recovered, paused or edited
    cause           TEXT,
    alerts_recorded INTEGER NOT NULL -- 0 for outages from before this table
);
CREATE INDEX incidents_started ON incidents (started_at, id);
CREATE INDEX incidents_monitor_started ON incidents (monitor_id, started_at, id);
CREATE INDEX incidents_ended ON incidents (ended_at);
CREATE UNIQUE INDEX incidents_ongoing ON incidents (monitor_id) WHERE ended_at IS NULL;

CREATE TABLE incident_notifications (
    incident_id     INTEGER NOT NULL REFERENCES incidents (id) ON DELETE CASCADE,
    notification_id INTEGER NOT NULL,
    job_id          INTEGER NOT NULL UNIQUE,
    name            TEXT    NOT NULL,
    type            TEXT    NOT NULL,
    outcome         TEXT CHECK (outcome IN ('sent', 'failed')),
    PRIMARY KEY (incident_id, notification_id)
) WITHOUT ROWID;

-- Outages so far. flips keeps the changes that enter or leave down, so each down row in it is a
-- start and the row after it, if any, is the end.
INSERT INTO incidents (monitor_id, started_at, ended_at, cause, alerts_recorded)
WITH changes AS (
    SELECT c.rowid AS seq, c.monitor_id, c.time, c.status, c.message,
        lag(c.status) OVER (PARTITION BY c.monitor_id ORDER BY c.time, c.rowid) AS prior
    FROM status_changes c JOIN monitors m ON m.id = c.monitor_id
), flips AS (
    SELECT seq, monitor_id, time, status, message,
        lead(time) OVER (PARTITION BY monitor_id ORDER BY time, seq) AS next_time
    FROM changes WHERE (status = 'down') != (coalesce(prior, '') = 'down')
)
SELECT monitor_id, time, next_time, message, 0 FROM flips WHERE status = 'down' ORDER BY time, seq;

-- +goose Down
DROP TABLE incident_notifications;
DROP TABLE incidents;
