-- name: GetHostKey :one
SELECT * FROM known_host_keys
WHERE project_id = sqlc.arg(project_id) AND host = sqlc.arg(host) AND port = sqlc.arg(port);

-- name: CreateHostKey :one
INSERT INTO known_host_keys (id, project_id, host, port, public_key, fingerprint, created_at)
VALUES (sqlc.arg(id), sqlc.arg(project_id), sqlc.arg(host), sqlc.arg(port), sqlc.arg(public_key),
        sqlc.arg(fingerprint), sqlc.arg(created_at))
RETURNING *;

-- name: ListHostKeys :many
SELECT * FROM known_host_keys WHERE project_id = sqlc.arg(project_id) ORDER BY host, port;

-- name: DeleteHostKey :execrows
DELETE FROM known_host_keys WHERE id = sqlc.arg(id) AND project_id = sqlc.arg(project_id);
