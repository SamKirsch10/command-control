-- name: GetSetting :one
SELECT key, value, updated_at FROM settings WHERE key = $1;

-- name: ListSettings :many
SELECT key, value, updated_at FROM settings ORDER BY key;

-- name: PutSetting :one
INSERT INTO settings (key, value, updated_at) VALUES ($1, $2, $3)
ON CONFLICT (key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at
RETURNING key, value, updated_at;

-- name: DeleteSetting :execrows
DELETE FROM settings WHERE key = $1;

-- name: CreateSetting :one
INSERT INTO settings (key, value, updated_at) VALUES ($1, $2, $3)
RETURNING key, value, updated_at;
