-- name: CreateInventory :one
INSERT INTO inventories (id, project_id, name, kind, description, host_key_policy, default_username,
                         default_port, default_credential_id, created_at, updated_at)
VALUES (sqlc.arg(id), sqlc.arg(project_id), sqlc.arg(name), sqlc.arg(kind), sqlc.arg(description),
        sqlc.arg(host_key_policy), sqlc.arg(default_username), sqlc.arg(default_port),
        sqlc.narg(default_credential_id), sqlc.arg(created_at), sqlc.arg(updated_at))
RETURNING *;

-- name: GetInventory :one
SELECT * FROM inventories WHERE id = sqlc.arg(id);

-- name: GetInventoryByName :one
SELECT * FROM inventories WHERE project_id = sqlc.arg(project_id) AND name = sqlc.arg(name);

-- name: ListInventories :many
SELECT * FROM inventories WHERE project_id = sqlc.arg(project_id) ORDER BY name;

-- name: UpdateInventory :one
UPDATE inventories
SET description = sqlc.arg(description), host_key_policy = sqlc.arg(host_key_policy),
    default_username = sqlc.arg(default_username), default_port = sqlc.arg(default_port),
    default_credential_id = sqlc.narg(default_credential_id), updated_at = sqlc.arg(updated_at)
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: DeleteInventory :execrows
DELETE FROM inventories WHERE id = sqlc.arg(id);

-- name: CountCredentialReferences :one
SELECT (SELECT count(*) FROM inventories WHERE default_credential_id = sqlc.arg(credential_id))
     + (SELECT count(*) FROM nodes WHERE credential_id = sqlc.arg(credential_id)) AS refs;
