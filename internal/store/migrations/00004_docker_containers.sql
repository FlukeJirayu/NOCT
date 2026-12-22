-- A docker monitor now checks a list of containers instead of exactly one.

-- +goose Up
UPDATE monitors
    SET config = json_object('containers', json_array(json_extract(config, '$.container')))
    WHERE type = 'docker' AND json_extract(config, '$.container') IS NOT NULL;

-- +goose Down
-- Groups cannot be expressed in the old form; restore from a backup instead.
SELECT 1;
