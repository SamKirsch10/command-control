-- name: CreateWorker :one
INSERT INTO workers (id, name, pinned_labels, cert_serial, cert_expires_at, join_token_id, created_at)
VALUES (sqlc.arg(id), sqlc.arg(name), sqlc.arg(pinned_labels), sqlc.arg(cert_serial), sqlc.narg(cert_expires_at),
        sqlc.narg(join_token_id), sqlc.arg(created_at))
RETURNING *;

-- name: GetWorker :one
SELECT * FROM workers WHERE id = sqlc.arg(id);

-- name: GetWorkerByName :one
SELECT * FROM workers WHERE name = sqlc.arg(name);

-- name: ListWorkers :many
SELECT * FROM workers ORDER BY name;

-- name: RegisterWorker :execrows
UPDATE workers
SET labels = sqlc.arg(labels), capabilities = sqlc.arg(capabilities), capacity = sqlc.arg(capacity),
    version = sqlc.arg(version), last_seen_at = sqlc.arg(last_seen_at)
WHERE id = sqlc.arg(id);

-- name: TouchWorker :execrows
UPDATE workers SET last_seen_at = sqlc.arg(last_seen_at) WHERE id = sqlc.arg(id) AND revoked_at IS NULL;

-- name: UpdateWorkerCertificate :execrows
UPDATE workers SET cert_serial = sqlc.arg(cert_serial), cert_expires_at = sqlc.arg(cert_expires_at)
WHERE id = sqlc.arg(id) AND revoked_at IS NULL;

-- name: RevokeWorker :execrows
UPDATE workers SET revoked_at = sqlc.arg(revoked_at) WHERE id = sqlc.arg(id) AND revoked_at IS NULL;

-- name: DeleteWorker :execrows
DELETE FROM workers WHERE id = sqlc.arg(id);

-- name: CreateJoinToken :one
INSERT INTO worker_join_tokens (id, description, secret_hash, labels, max_uses, expires_at, created_by, created_by_name, created_at)
VALUES (sqlc.arg(id), sqlc.arg(description), sqlc.arg(secret_hash), sqlc.arg(labels), sqlc.arg(max_uses),
        sqlc.arg(expires_at), sqlc.narg(created_by), sqlc.arg(created_by_name), sqlc.arg(created_at))
RETURNING *;

-- name: GetJoinToken :one
SELECT * FROM worker_join_tokens WHERE id = sqlc.arg(id);

-- name: ListJoinTokens :many
SELECT * FROM worker_join_tokens ORDER BY id DESC;

-- name: UseJoinToken :execrows
UPDATE worker_join_tokens SET uses = uses + 1
WHERE id = sqlc.arg(id) AND revoked_at IS NULL AND expires_at > sqlc.arg(now) AND (max_uses = 0 OR uses < max_uses);

-- name: RevokeJoinToken :execrows
UPDATE worker_join_tokens SET revoked_at = sqlc.arg(revoked_at) WHERE id = sqlc.arg(id) AND revoked_at IS NULL;
