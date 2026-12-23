-- name: ListDockerSeen :many
SELECT name FROM docker_seen;

-- name: AddDockerSeen :exec
INSERT OR IGNORE INTO docker_seen (name, seen_at) VALUES (?, ?);

-- name: DeleteDockerSeen :exec
DELETE FROM docker_seen WHERE name = ?;
