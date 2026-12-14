-- name: CreateExecution :one
INSERT INTO executions (id, project_id, job_id, kind, job_name, job_version, spec, options, secret_options,
                        trigger, triggered_by, triggered_by_name, status, retry_of, avoid_worker, repositories,
                        parent_execution_id, chain_depth, trigger_id, parent_step, queued_at)
VALUES (sqlc.arg(id), sqlc.arg(project_id), sqlc.narg(job_id), sqlc.arg(kind), sqlc.arg(job_name),
        sqlc.arg(job_version), sqlc.arg(spec), sqlc.arg(options), sqlc.arg(secret_options), sqlc.arg(trigger),
        sqlc.narg(triggered_by), sqlc.arg(triggered_by_name), 'queued', sqlc.narg(retry_of), sqlc.arg(avoid_worker),
        sqlc.arg(repositories), sqlc.narg(parent_execution_id), sqlc.arg(chain_depth), sqlc.arg(trigger_id),
        sqlc.narg(parent_step), sqlc.arg(queued_at))
RETURNING *;

-- name: GetExecution :one
SELECT * FROM executions WHERE id = sqlc.arg(id);

-- name: ListExecutions :many
SELECT * FROM executions
WHERE project_id = sqlc.arg(project_id)
  AND (CAST(sqlc.narg(job_id) AS TEXT) IS NULL OR job_id = sqlc.narg(job_id))
  AND (CAST(sqlc.narg(status) AS TEXT) IS NULL OR status = sqlc.narg(status))
  AND id < sqlc.arg(before)
ORDER BY id DESC
LIMIT sqlc.arg(max_rows);

-- name: ListQueuedExecutions :many
SELECT * FROM executions WHERE status = 'queued' ORDER BY id LIMIT sqlc.arg(max_rows);

-- name: ListQueuedExecutionsAfter :many
SELECT * FROM executions WHERE status = 'queued' AND id > sqlc.arg(after_id) ORDER BY id LIMIT sqlc.arg(max_rows);

-- name: CountJobExecutions :one
SELECT
    count(CASE WHEN status IN ('dispatched', 'running') THEN 1 END) AS active,
    count(CASE WHEN status IN ('queued', 'dispatched', 'running') THEN 1 END) AS pending
FROM executions WHERE job_id = sqlc.arg(job_id);

-- name: CountProjectExecutions :one
SELECT count(*) FROM executions
WHERE project_id = sqlc.arg(project_id) AND kind != 'system' AND status IN ('dispatched', 'running');

-- name: ListRunningExecutions :many
SELECT * FROM executions WHERE status = 'running' ORDER BY id LIMIT sqlc.arg(max_rows);

-- name: CountActiveExecutionsByWorker :many
SELECT worker, count(*) AS cnt FROM executions
WHERE status IN ('dispatched', 'running') AND worker != ''
GROUP BY worker;

-- name: ListProjectExecutionIDs :many
SELECT id FROM executions WHERE project_id = sqlc.arg(project_id) ORDER BY id;

-- name: MarkExecutionDispatched :execrows
UPDATE executions SET status = 'dispatched', worker = sqlc.arg(worker), dispatched_at = sqlc.arg(dispatched_at)
WHERE id = sqlc.arg(id) AND status = 'queued';

-- name: RequeueExecution :execrows
UPDATE executions SET status = 'queued', worker = '', dispatched_at = NULL
WHERE id = sqlc.arg(id) AND status = 'dispatched' AND worker = sqlc.arg(worker);

-- name: ListStaleDispatchedExecutions :many
SELECT * FROM executions WHERE status = 'dispatched' AND dispatched_at < sqlc.arg(before) ORDER BY id;

-- name: MarkExecutionRunning :execrows
UPDATE executions SET status = 'running', started_at = sqlc.arg(started_at)
WHERE id = sqlc.arg(id) AND status = 'dispatched' AND worker = sqlc.arg(worker);

-- name: FinishExecution :execrows
UPDATE executions
SET status = sqlc.arg(status), error = sqlc.arg(error), finished_at = sqlc.arg(finished_at), secret_options = ''
WHERE id = sqlc.arg(id) AND status IN ('queued', 'dispatched', 'running');

-- name: RequestExecutionCancel :execrows
UPDATE executions SET cancel_requested = TRUE
WHERE id = sqlc.arg(id) AND status IN ('queued', 'dispatched', 'running');

-- name: ListActiveExecutionsForWorker :many
SELECT * FROM executions WHERE worker = sqlc.arg(worker) AND status IN ('dispatched', 'running') ORDER BY id;

-- name: DeleteExecutionNodes :exec
DELETE FROM execution_nodes WHERE execution_id = sqlc.arg(execution_id);

-- name: CreateExecutionNode :exec
INSERT INTO execution_nodes (execution_id, name, position, hostname, status)
VALUES (sqlc.arg(execution_id), sqlc.arg(name), sqlc.arg(position), sqlc.arg(hostname), sqlc.arg(status));

-- name: UpdateExecutionNode :execrows
UPDATE execution_nodes
SET status = sqlc.arg(status), error = sqlc.arg(error),
    started_at = COALESCE(started_at, sqlc.narg(started_at)), finished_at = sqlc.narg(finished_at)
WHERE execution_id = sqlc.arg(execution_id) AND name = sqlc.arg(name);

-- name: ListExecutionNodes :many
SELECT * FROM execution_nodes WHERE execution_id = sqlc.arg(execution_id) ORDER BY position;

-- name: UpsertStepResult :exec
INSERT INTO step_results (execution_id, step_index, step_id, node_name, status, exit_code, attempts, outputs,
                          error, started_at, finished_at)
VALUES (sqlc.arg(execution_id), sqlc.arg(step_index), sqlc.arg(step_id), sqlc.arg(node_name), sqlc.arg(status),
        sqlc.narg(exit_code), sqlc.arg(attempts), sqlc.arg(outputs), sqlc.arg(error), sqlc.narg(started_at),
        sqlc.narg(finished_at))
ON CONFLICT (execution_id, step_index, node_name) DO UPDATE
SET status = excluded.status, exit_code = excluded.exit_code, attempts = excluded.attempts,
    outputs = excluded.outputs, error = excluded.error,
    started_at = COALESCE(step_results.started_at, excluded.started_at), finished_at = excluded.finished_at;

-- name: ListStepResults :many
SELECT * FROM step_results WHERE execution_id = sqlc.arg(execution_id) ORDER BY step_index, node_name;

-- name: SetExecutionOutputs :execrows
UPDATE executions SET outputs = sqlc.arg(outputs) WHERE id = sqlc.arg(id);

-- name: ListChildExecutions :many
SELECT * FROM executions WHERE parent_execution_id = sqlc.arg(parent_execution_id) ORDER BY id;

-- name: ListExpiredExecutions :many
SELECT id FROM executions
WHERE status IN ('succeeded', 'failed', 'canceled', 'timed_out', 'lost') AND finished_at IS NOT NULL AND finished_at < sqlc.arg(cutoff)
ORDER BY id LIMIT sqlc.arg(max_rows);

-- name: ListExcessExecutions :many
-- Finished executions beyond each (project, kind, job) group's newest keep_rows.
SELECT id FROM (
    SELECT id, status,
           ROW_NUMBER() OVER (PARTITION BY project_id, kind, COALESCE(job_id, job_name) ORDER BY id DESC) AS rn
    FROM executions
    WHERE kind IN ('job', 'system')
) ranked
WHERE rn > CAST(sqlc.arg(keep_rows) AS INTEGER)
  AND status IN ('succeeded', 'failed', 'canceled', 'timed_out', 'lost')
ORDER BY id LIMIT sqlc.arg(max_rows);

-- name: DeleteFinishedExecution :execrows
DELETE FROM executions WHERE id = sqlc.arg(id) AND status IN ('succeeded', 'failed', 'canceled', 'timed_out', 'lost');

-- name: GetStepChild :one
SELECT * FROM executions
WHERE parent_execution_id = sqlc.arg(parent_execution_id) AND parent_step = sqlc.arg(parent_step)
ORDER BY queued_at DESC, id DESC LIMIT 1;

-- name: ListActiveStepChildren :many
SELECT * FROM executions
WHERE parent_execution_id = sqlc.arg(parent_execution_id) AND parent_step IS NOT NULL
  AND status IN ('queued', 'dispatched', 'running')
ORDER BY id;

-- name: SetExecutionRepositories :execrows
UPDATE executions SET repositories = sqlc.arg(repositories) WHERE id = sqlc.arg(id);

-- name: ListExecutionSecretOptions :many
SELECT id, secret_options FROM executions WHERE secret_options != '' ORDER BY id;

-- name: SetExecutionSecretOptions :execrows
UPDATE executions SET secret_options = sqlc.arg(secret_options)
WHERE id = sqlc.arg(id) AND secret_options != '';
