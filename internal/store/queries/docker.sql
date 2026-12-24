-- name: ListDockerSeen :many
SELECT name FROM docker_seen;

-- name: AddDockerSeen :exec
INSERT OR IGNORE INTO docker_seen (name, seen_at) VALUES (?, ?);

-- name: DeleteDockerSeen :exec
DELETE FROM docker_seen WHERE name = ?;

-- name: AddDockerOutage :many
-- Records the channels of the given monitors that are active and returns those to tell now: not told
-- about this outage before, nor about another one in the last 10 minutes. The runner repeats the
-- call, so then they are told when the 10 minutes have passed, if Docker is still unreachable.
-- An open row of another outage is a leftover. A told_at in the future means that the clock was
-- set back.
INSERT INTO docker_outage (notification_id, since, told_at, open)
SELECT DISTINCT mn.notification_id, CAST(sqlc.arg(since) AS INTEGER), CAST(sqlc.arg(now) AS INTEGER), 1
FROM monitor_notifications mn JOIN monitors m ON m.id = mn.monitor_id
WHERE m.id IN (SELECT value FROM json_each(CAST(sqlc.arg(monitor_ids) AS TEXT))) AND m.status != 'paused'
ON CONFLICT (notification_id) DO UPDATE SET since = excluded.since, told_at = excluded.told_at, open = 1
WHERE (docker_outage.open = 0 OR docker_outage.since != excluded.since)
  AND (docker_outage.told_at <= excluded.told_at - 600000 OR docker_outage.told_at > excluded.told_at)
RETURNING notification_id;

-- name: EndDockerOutage :many
-- Returns the channels that were told about the outage.
UPDATE docker_outage SET open = 0 WHERE open = 1 RETURNING notification_id, since;

-- name: DockerOutageSince :one
-- 0 when there is no outage.
SELECT CAST(coalesce(max(since), 0) AS INTEGER) FROM docker_outage WHERE open = 1;

-- name: CountActiveDockerMonitors :one
-- Without the monitor except, which may be 0.
SELECT count(*) FROM monitors WHERE type = 'docker' AND status != 'paused' AND id != sqlc.arg(except_id);
