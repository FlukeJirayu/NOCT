-- Memory use over time, of the host and of each container.

-- +goose Up
CREATE TABLE memory_series (
    id   INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT    NOT NULL UNIQUE -- container name; '' is the host
);

CREATE TABLE memory_raw (
    series_id  INTEGER NOT NULL,
    time       INTEGER NOT NULL,
    used_bytes INTEGER NOT NULL,
    PRIMARY KEY (series_id, time)
) WITHOUT ROWID;

CREATE TABLE memory_10m (
    series_id INTEGER NOT NULL,
    bucket    INTEGER NOT NULL,
    samples   INTEGER NOT NULL,
    avg_bytes REAL    NOT NULL,
    min_bytes INTEGER NOT NULL,
    max_bytes INTEGER NOT NULL,
    PRIMARY KEY (series_id, bucket)
) WITHOUT ROWID;

-- +goose Down
DROP TABLE memory_10m;
DROP TABLE memory_raw;
DROP TABLE memory_series;
