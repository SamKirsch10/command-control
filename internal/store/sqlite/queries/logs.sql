-- name: InsertLogChunk :exec
INSERT INTO execution_log_chunks (execution_id, seq, ts, step, node, stream, data)
VALUES (sqlc.arg(execution_id), sqlc.arg(seq), sqlc.arg(ts), sqlc.arg(step), sqlc.arg(node), sqlc.arg(stream), sqlc.arg(data))
ON CONFLICT (execution_id, seq) DO NOTHING;

-- name: ReadLogChunks :many
SELECT * FROM execution_log_chunks
WHERE execution_id = sqlc.arg(execution_id) AND seq > sqlc.arg(after)
ORDER BY seq LIMIT sqlc.arg(max_rows);

-- name: MaxLogSeq :one
SELECT CAST(COALESCE(MAX(seq), 0) AS BIGINT) AS max_seq FROM execution_log_chunks WHERE execution_id = sqlc.arg(execution_id);

-- name: GetLogState :one
SELECT * FROM execution_log_state WHERE execution_id = sqlc.arg(execution_id);

-- name: FinalizeLog :exec
INSERT INTO execution_log_state (execution_id, finalized, object_key, last_seq)
VALUES (sqlc.arg(execution_id), TRUE, sqlc.arg(object_key), sqlc.arg(last_seq))
ON CONFLICT (execution_id) DO UPDATE SET finalized = TRUE, object_key = excluded.object_key, last_seq = excluded.last_seq;

-- name: DeleteLogChunks :exec
DELETE FROM execution_log_chunks WHERE execution_id = sqlc.arg(execution_id);

-- name: DeleteLogState :exec
DELETE FROM execution_log_state WHERE execution_id = sqlc.arg(execution_id);

-- name: ListUnfinalizedLogs :many
SELECT e.id FROM executions e
WHERE ((e.status IN ('succeeded','failed','canceled','timed_out') AND e.finished_at < sqlc.arg(before))
    OR (e.status = 'lost' AND e.finished_at < sqlc.arg(lost_before)))
  AND e.finished_at IS NOT NULL
  AND EXISTS (SELECT 1 FROM execution_log_chunks c WHERE c.execution_id = e.id)
  AND NOT EXISTS (SELECT 1 FROM execution_log_state s WHERE s.execution_id = e.id)
ORDER BY e.id LIMIT sqlc.arg(max_rows);
