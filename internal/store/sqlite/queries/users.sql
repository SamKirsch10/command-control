-- name: CreateUser :one
INSERT INTO users (id, username, display_name, password_hash, is_admin, created_at, updated_at)
VALUES (sqlc.arg(id), sqlc.arg(username), sqlc.arg(display_name), sqlc.arg(password_hash),
        sqlc.arg(is_admin), sqlc.arg(created_at), sqlc.arg(updated_at))
RETURNING *;

-- name: GetUser :one
SELECT * FROM users WHERE id = sqlc.arg(id);

-- name: GetUserByUsername :one
SELECT * FROM users WHERE username = sqlc.arg(username);

-- name: ListUsers :many
SELECT * FROM users WHERE id > sqlc.arg(after) ORDER BY id LIMIT sqlc.arg(max_rows);

-- name: UpdateUser :one
UPDATE users
SET display_name = sqlc.arg(display_name), is_admin = sqlc.arg(is_admin),
    disabled = sqlc.arg(disabled), updated_at = sqlc.arg(updated_at)
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: SetUserPassword :one
UPDATE users
SET password_hash = sqlc.arg(password_hash), session_epoch = session_epoch + 1,
    updated_at = sqlc.arg(updated_at)
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: BumpSessionEpoch :one
UPDATE users SET session_epoch = session_epoch + 1, updated_at = sqlc.arg(updated_at)
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: RecordUserLogin :execrows
UPDATE users SET last_login_at = sqlc.arg(last_login_at) WHERE id = sqlc.arg(id);

-- name: DeleteUser :execrows
DELETE FROM users WHERE id = sqlc.arg(id);

-- name: CountUsers :one
SELECT count(*) FROM users;

-- name: CountActiveAdmins :one
SELECT count(*) FROM users WHERE is_admin = TRUE AND disabled = FALSE;

-- name: SetUserTheme :one
UPDATE users SET theme = sqlc.arg(theme), updated_at = sqlc.arg(updated_at)
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: SetUserTimezone :one
UPDATE users SET timezone = sqlc.arg(timezone), updated_at = sqlc.arg(updated_at)
WHERE id = sqlc.arg(id)
RETURNING *;
