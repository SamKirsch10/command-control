-- name: CreateNode :one
INSERT INTO nodes (id, inventory_id, name, hostname, port, username, tags, attributes, credential_id,
                   host_key, created_at, updated_at)
VALUES (sqlc.arg(id), sqlc.arg(inventory_id), sqlc.arg(name), sqlc.arg(hostname), sqlc.narg(port),
        sqlc.arg(username), sqlc.arg(tags), sqlc.arg(attributes), sqlc.narg(credential_id),
        sqlc.arg(host_key), sqlc.arg(created_at), sqlc.arg(updated_at))
RETURNING *;

-- name: GetNodeByName :one
SELECT * FROM nodes WHERE inventory_id = sqlc.arg(inventory_id) AND name = sqlc.arg(name);

-- name: ListNodes :many
SELECT * FROM nodes WHERE inventory_id = sqlc.arg(inventory_id) ORDER BY name;

-- name: UpdateNode :one
UPDATE nodes
SET hostname = sqlc.arg(hostname), port = sqlc.narg(port), username = sqlc.arg(username),
    tags = sqlc.arg(tags), attributes = sqlc.arg(attributes), credential_id = sqlc.narg(credential_id),
    host_key = sqlc.arg(host_key), updated_at = sqlc.arg(updated_at)
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: DeleteNode :execrows
DELETE FROM nodes WHERE id = sqlc.arg(id);

-- name: CountNodes :one
SELECT count(*) FROM nodes WHERE inventory_id = sqlc.arg(inventory_id);

-- name: CountNodesByProject :many
SELECT i.id, count(n.id) AS cnt FROM inventories i
LEFT JOIN nodes n ON n.inventory_id = i.id
WHERE i.project_id = sqlc.arg(project_id)
GROUP BY i.id;

-- name: DeleteInventoryNodes :exec
DELETE FROM nodes WHERE inventory_id = sqlc.arg(inventory_id);
