-- pinned monitors come first in the web UI. A later migration that rebuilds monitors as in 00011
-- must have this column, last.

-- +goose Up
ALTER TABLE monitors ADD COLUMN pinned INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE monitors DROP COLUMN pinned;
