-- name: CreateJob :one
INSERT INTO jobs (id, project_id, name, description, spec, version, origin_repository_id, origin_path, origin_commit,
                  created_at, updated_at)
VALUES (sqlc.arg(id), sqlc.arg(project_id), sqlc.arg(name), sqlc.arg(description), sqlc.arg(spec), 1,
        sqlc.narg(origin_repository_id), sqlc.arg(origin_path), sqlc.arg(origin_commit), sqlc.arg(created_at),
        sqlc.arg(updated_at))
RETURNING *;

-- name: GetJob :one
SELECT * FROM jobs WHERE id = sqlc.arg(id);

-- name: GetJobByName :one
SELECT * FROM jobs WHERE project_id = sqlc.arg(project_id) AND lower(name) = lower(sqlc.arg(name));

-- name: ListJobs :many
SELECT * FROM jobs WHERE project_id = sqlc.arg(project_id) ORDER BY name;

-- name: ListJobsByOrigin :many
SELECT * FROM jobs WHERE origin_repository_id = sqlc.arg(origin_repository_id) ORDER BY name;

-- name: UpdateJob :one
UPDATE jobs
SET name = sqlc.arg(name), description = sqlc.arg(description), spec = sqlc.arg(spec), version = version + 1,
    origin_repository_id = sqlc.narg(origin_repository_id), origin_path = sqlc.arg(origin_path),
    origin_commit = sqlc.arg(origin_commit), updated_at = sqlc.arg(updated_at)
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: DeleteJob :execrows
DELETE FROM jobs WHERE id = sqlc.arg(id);
