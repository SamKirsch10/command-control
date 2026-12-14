-- name: CreateRepository :one
INSERT INTO repositories (id, project_id, name, description, url, ref, credential_id, resource_dir,
                          sync_interval_seconds, webhook_secret, created_at, updated_at)
VALUES (sqlc.arg(id), sqlc.arg(project_id), sqlc.arg(name), sqlc.arg(description), sqlc.arg(url), sqlc.arg(ref),
        sqlc.narg(credential_id), sqlc.arg(resource_dir), sqlc.arg(sync_interval_seconds), sqlc.arg(webhook_secret),
        sqlc.arg(created_at), sqlc.arg(updated_at))
RETURNING *;

-- name: GetRepository :one
SELECT * FROM repositories WHERE id = sqlc.arg(id);

-- name: GetRepositoryByName :one
SELECT * FROM repositories WHERE project_id = sqlc.arg(project_id) AND lower(name) = lower(sqlc.arg(name));

-- name: ListRepositories :many
SELECT * FROM repositories WHERE project_id = sqlc.arg(project_id) ORDER BY name;

-- name: ListAllRepositories :many
SELECT * FROM repositories ORDER BY id;

-- name: UpdateRepository :one
UPDATE repositories
SET description = sqlc.arg(description), url = sqlc.arg(url), ref = sqlc.arg(ref), credential_id = sqlc.narg(credential_id),
    resource_dir = sqlc.arg(resource_dir), sync_interval_seconds = sqlc.arg(sync_interval_seconds),
    webhook_secret = sqlc.arg(webhook_secret), updated_at = sqlc.arg(updated_at)
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: DeleteRepository :execrows
DELETE FROM repositories WHERE id = sqlc.arg(id);

-- name: SetRepositorySyncState :execrows
UPDATE repositories
SET last_sync_at = sqlc.arg(last_sync_at), last_sync_status = sqlc.arg(last_sync_status),
    last_sync_error = sqlc.arg(last_sync_error),
    last_commit = CASE WHEN sqlc.arg(last_sync_status) = 'succeeded' THEN sqlc.arg(last_commit) ELSE last_commit END
WHERE id = sqlc.arg(id);

-- name: CreateRepositorySync :exec
INSERT INTO repository_syncs (id, repository_id, trigger, status, commit_sha, previous_commit, author, message, summary,
                              error, started_at, finished_at)
VALUES (sqlc.arg(id), sqlc.arg(repository_id), sqlc.arg(trigger), sqlc.arg(status), sqlc.arg(commit_sha),
        sqlc.arg(previous_commit), sqlc.arg(author), sqlc.arg(message), sqlc.arg(summary), sqlc.arg(error),
        sqlc.arg(started_at), sqlc.arg(finished_at));

-- name: PruneRepositorySyncs :exec
DELETE FROM repository_syncs
WHERE repository_syncs.repository_id = sqlc.arg(repository_id) AND repository_syncs.id NOT IN (
    SELECT s.id FROM repository_syncs s WHERE s.repository_id = sqlc.arg(repository_id) ORDER BY s.id DESC LIMIT sqlc.arg(keep_rows));

-- name: ListRepositorySyncs :many
SELECT * FROM repository_syncs WHERE repository_id = sqlc.arg(repository_id) ORDER BY id DESC LIMIT sqlc.arg(max_rows);
