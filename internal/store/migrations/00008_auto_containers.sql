-- auto_containers is a JSON array of the containers the auto-monitor put into this monitor:
-- all of a monitor it created, or those it added to a user's group. NULL means none. Only
-- these are taken out when they are gone, and a monitor left with no container is deleted.
-- A PUT sets it back to NULL, so a monitor that a user created or edited is never deleted.
--
-- Monitors made before this column existed count as auto-created when all of this holds:
--   - docker type, exactly one container, and the monitor is named after it;
--   - the container is in docker_seen, so the auto-monitor has handled it;
--   - the tags are exactly those the auto-monitor sets, and the row was never edited.
-- The last point matters: docker_seen also lists containers that existed before the feature
-- was turned on, and a user may have made a monitor named after one of those by hand.

-- +goose Up
ALTER TABLE monitors ADD COLUMN auto_containers TEXT;
UPDATE monitors SET auto_containers = json_array(name)
    WHERE type = 'docker'
    AND json_array_length(config, '$.containers') = 1
    AND json_extract(config, '$.containers[0]') = name
    AND name IN (SELECT docker_seen.name FROM docker_seen)
    AND tags = '["docker","auto"]'
    AND updated_at = created_at;

-- +goose Down
ALTER TABLE monitors DROP COLUMN auto_containers;
