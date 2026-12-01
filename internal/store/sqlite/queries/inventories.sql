-- name: CreateInventory :one
INSERT INTO inventories (id, project_id, name, kind, description, host_key_policy, default_username,
                         default_port, default_credential_id, origin_repository_id, origin_path, origin_commit,
                         source, created_at, updated_at)
VALUES (sqlc.arg(id), sqlc.arg(project_id), sqlc.arg(name), sqlc.arg(kind), sqlc.arg(description),
        sqlc.arg(host_key_policy), sqlc.arg(default_username), sqlc.arg(default_port),
        sqlc.narg(default_credential_id), sqlc.narg(origin_repository_id), sqlc.arg(origin_path), sqlc.arg(origin_commit),
        sqlc.arg(source), sqlc.arg(created_at), sqlc.arg(updated_at))
RETURNING *;

-- name: GetInventory :one
SELECT * FROM inventories WHERE id = sqlc.arg(id);

-- name: GetInventoryByName :one
SELECT * FROM inventories WHERE project_id = sqlc.arg(project_id) AND lower(name) = lower(sqlc.arg(name));

-- name: ListInventories :many
SELECT * FROM inventories WHERE project_id = sqlc.arg(project_id) ORDER BY name;

-- name: UpdateInventory :one
UPDATE inventories
SET name = sqlc.arg(name), description = sqlc.arg(description), host_key_policy = sqlc.arg(host_key_policy),
    default_username = sqlc.arg(default_username), default_port = sqlc.arg(default_port),
    default_credential_id = sqlc.narg(default_credential_id), origin_repository_id = sqlc.narg(origin_repository_id),
    origin_path = sqlc.arg(origin_path), origin_commit = sqlc.arg(origin_commit), source = sqlc.arg(source),
    updated_at = sqlc.arg(updated_at)
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: ListAllInventories :many
SELECT * FROM inventories WHERE kind = sqlc.arg(kind) ORDER BY id;

-- name: ListInventoriesByOrigin :many
SELECT * FROM inventories WHERE origin_repository_id = sqlc.arg(origin_repository_id) ORDER BY name;

-- name: UpdateInventorySync :execrows
UPDATE inventories
SET sync_status = sqlc.arg(sync_status), sync_error = sqlc.arg(sync_error), synced_at = sqlc.arg(synced_at),
    synced_commit = CASE WHEN sqlc.arg(synced_commit) = '' THEN synced_commit ELSE sqlc.arg(synced_commit) END,
    sync_execution_id = CASE WHEN sqlc.arg(sync_execution_id) = '' THEN sync_execution_id ELSE sqlc.arg(sync_execution_id) END
WHERE id = sqlc.arg(id);

-- name: DeleteInventory :execrows
DELETE FROM inventories WHERE id = sqlc.arg(id);

-- name: CountCredentialReferences :one
SELECT (SELECT count(*) FROM inventories WHERE default_credential_id = sqlc.arg(credential_id))
     + (SELECT count(*) FROM nodes WHERE credential_id = sqlc.arg(credential_id))
     + (SELECT count(*) FROM repositories WHERE credential_id = sqlc.arg(credential_id))
     + (SELECT count(*) FROM webhooks WHERE secret_credential_id = sqlc.arg(credential_id)) AS refs;
