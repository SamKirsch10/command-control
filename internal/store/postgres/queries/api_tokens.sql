-- name: CreateAPIToken :one
INSERT INTO api_tokens (id, user_id, name, secret_hash, expires_at, created_at)
VALUES (sqlc.arg(id), sqlc.arg(user_id), sqlc.arg(name), sqlc.arg(secret_hash),
        sqlc.narg(expires_at), sqlc.arg(created_at))
RETURNING *;

-- name: GetAPIToken :one
SELECT * FROM api_tokens WHERE id = sqlc.arg(id);

-- name: ListAPITokens :many
SELECT * FROM api_tokens WHERE user_id = sqlc.arg(user_id) ORDER BY id;

-- name: DeleteAPIToken :execrows
DELETE FROM api_tokens WHERE id = sqlc.arg(id) AND user_id = sqlc.arg(user_id);

-- name: TouchAPIToken :execrows
UPDATE api_tokens SET last_used_at = sqlc.arg(last_used_at) WHERE id = sqlc.arg(id);
