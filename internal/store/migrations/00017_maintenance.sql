-- maintenance_windows: planned work, during which checks go on but send no alerts and do not
-- count in uptime. kind says which columns hold the schedule: 'once' has starts_at and ends_at
-- (unix ms), 'weekly' has the local start time in zone, so it follows daylight saving, and the
-- length. cut_at ends the occurrence of a weekly window that it falls in, for "End now".
--
-- target says what the window covers. maintenance_window_monitors has rows only for 'monitors',
-- and can be empty: a window whose monitors were all deleted covers nothing, never everything.

-- +goose Up
CREATE TABLE maintenance_windows (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    name         TEXT    NOT NULL,
    note         TEXT    NOT NULL,
    target       TEXT    NOT NULL CHECK (target IN ('all', 'tag', 'monitors')),
    tag          TEXT    CHECK ((tag IS NOT NULL) = (target = 'tag')),
    kind         TEXT    NOT NULL CHECK (kind IN ('once', 'weekly')),
    starts_at    INTEGER,
    ends_at      INTEGER,
    days         TEXT,    -- JSON array of 'mon' to 'sun', the local days on which it starts
    start_time   TEXT,    -- HH:MM
    duration_min INTEGER, -- elapsed minutes, also across a daylight-saving change
    zone         TEXT,    -- IANA name
    end_date     TEXT,    -- YYYY-MM-DD in zone, the last day on which it can start; NULL is no end
    cut_at       INTEGER,
    created_at   INTEGER NOT NULL,
    updated_at   INTEGER NOT NULL,
    CHECK (kind = 'once' AND starts_at IS NOT NULL AND ends_at IS NOT NULL AND ends_at >= starts_at
        OR kind = 'weekly' AND days IS NOT NULL AND start_time IS NOT NULL AND duration_min IS NOT NULL AND zone IS NOT NULL)
);

CREATE TABLE maintenance_window_monitors (
    window_id  INTEGER NOT NULL REFERENCES maintenance_windows (id) ON DELETE CASCADE,
    monitor_id INTEGER NOT NULL REFERENCES monitors (id) ON DELETE CASCADE,
    PRIMARY KEY (window_id, monitor_id)
) WITHOUT ROWID;
CREATE INDEX maintenance_window_monitors_monitor ON maintenance_window_monitors (monitor_id);

-- +goose Down
DROP TABLE maintenance_window_monitors;
DROP TABLE maintenance_windows;
