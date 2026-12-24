-- name: CountUsers :one
SELECT count(*) FROM users;

-- name: CreateUser :one
INSERT INTO users (username, password_hash, created_at) VALUES (?, ?, ?)
RETURNING *;

-- name: GetUserByUsername :one
SELECT * FROM users WHERE username = ?;

-- name: GetUser :one
SELECT * FROM users WHERE id = ?;

-- name: UpdatePasswordHash :exec
UPDATE users SET password_hash = ? WHERE id = ?;

-- name: CreateSession :exec
INSERT INTO sessions (token_hash, user_id, expires_at) VALUES (?, ?, ?);

-- name: GetSession :one
SELECT * FROM sessions WHERE token_hash = ? AND expires_at > ?;

-- name: ExtendSession :exec
UPDATE sessions SET expires_at = ? WHERE token_hash = ?;

-- name: DeleteSession :exec
DELETE FROM sessions WHERE token_hash = ?;

-- name: DeleteOtherSessions :exec
DELETE FROM sessions WHERE user_id = ? AND token_hash != ?;

-- name: DeleteExpiredSessions :exec
DELETE FROM sessions WHERE expires_at <= ?;

-- name: FirstUserID :one
SELECT id FROM users ORDER BY id LIMIT 1;

-- name: DeleteUserSessions :exec
DELETE FROM sessions WHERE user_id = ?;

-- name: CreateApiKey :one
INSERT INTO api_keys (name, prefix, token_hash, created_at, expires_at, scope) VALUES (?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: ListApiKeys :many
SELECT * FROM api_keys ORDER BY id;

-- name: DeleteApiKey :execrows
DELETE FROM api_keys WHERE id = ?;

-- name: GetApiKeyByHash :one
SELECT * FROM api_keys WHERE token_hash = ? AND (expires_at IS NULL OR expires_at > ?);

-- name: TouchApiKey :exec
UPDATE api_keys SET last_used_at = ? WHERE id = ?;
