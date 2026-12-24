-- What an API key may do: 'read' (safe requests only) or 'write' (everything a key can do).
-- Keys made before this column existed had full access and keep it.

-- +goose Up
ALTER TABLE api_keys ADD COLUMN scope TEXT NOT NULL DEFAULT 'write' CHECK (scope IN ('read', 'write'));

-- +goose Down
ALTER TABLE api_keys DROP COLUMN scope;
