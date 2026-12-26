-- docker_outage: channels that were told that Docker is unreachable. since is when that outage
-- began and told_at when the channel was told. open is 1 until the channel was also told that
-- Docker is back. The row stays after that, because told_at limits how soon the next one may go.
--
-- unknown counts the checks that could not reach Docker. They are neither up nor down.

-- +goose Up
CREATE TABLE docker_outage (
    notification_id INTEGER PRIMARY KEY REFERENCES notifications (id) ON DELETE CASCADE,
    since           INTEGER NOT NULL,
    told_at         INTEGER NOT NULL,
    open            INTEGER NOT NULL
);
ALTER TABLE heartbeats_10m ADD COLUMN unknown INTEGER NOT NULL DEFAULT 0;
ALTER TABLE heartbeats_1h ADD COLUMN unknown INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE heartbeats_1h DROP COLUMN unknown;
ALTER TABLE heartbeats_10m DROP COLUMN unknown;
DROP TABLE docker_outage;
