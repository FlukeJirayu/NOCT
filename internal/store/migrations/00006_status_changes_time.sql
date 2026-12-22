-- The overview lists the latest changes of every monitor.

-- +goose Up
CREATE INDEX status_changes_time ON status_changes (time);

-- +goose Down
DROP INDEX status_changes_time;
