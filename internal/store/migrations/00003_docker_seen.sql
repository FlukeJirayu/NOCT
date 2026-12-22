-- Container names the auto-monitor has already handled (created a monitor for, found one
-- for, or found existing when the feature was first turned on). A name is never handled
-- twice, so deleting an auto-created monitor does not bring it back.

-- +goose Up
CREATE TABLE docker_seen (
    name    TEXT    PRIMARY KEY,
    seen_at INTEGER NOT NULL
) WITHOUT ROWID;

-- +goose Down
DROP TABLE docker_seen;
