-- name: CreateCredential :one
INSERT INTO credentials (id, project_id, name, type, description, fields, secret_keys, secret_data, created_at, updated_at)
VALUES (sqlc.arg(id), sqlc.arg(project_id), sqlc.arg(name), sqlc.arg(type), sqlc.arg(description),
        sqlc.arg(fields), sqlc.arg(secret_keys), sqlc.arg(secret_data), sqlc.arg(created_at), sqlc.arg(updated_at))
RETURNING *;

-- name: GetCredential :one
SELECT * FROM credentials WHERE id = sqlc.arg(id);

-- name: GetCredentialByName :one
SELECT * FROM credentials WHERE project_id = sqlc.arg(project_id) AND lower(name) = lower(sqlc.arg(name));

-- name: ListCredentials :many
SELECT * FROM credentials WHERE project_id = sqlc.arg(project_id) ORDER BY name;

-- name: UpdateCredential :one
UPDATE credentials
SET description = sqlc.arg(description), fields = sqlc.arg(fields), secret_keys = sqlc.arg(secret_keys),
    secret_data = sqlc.arg(secret_data), updated_at = sqlc.arg(updated_at)
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: DeleteCredential :execrows
DELETE FROM credentials WHERE id = sqlc.arg(id);

-- name: ListAllCredentialSecrets :many
SELECT id, secret_data FROM credentials ORDER BY id;

-- name: SetCredentialSecretData :execrows
UPDATE credentials SET secret_data = sqlc.arg(secret_data) WHERE id = sqlc.arg(id);
