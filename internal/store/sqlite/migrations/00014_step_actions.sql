-- +goose Up
-- parent_step is the step of parent_execution_id that started this
-- execution: a job step or an inventory refresh step (D-111).
ALTER TABLE executions ADD COLUMN parent_step INTEGER;
CREATE INDEX executions_parent_step ON executions (parent_execution_id, parent_step);

-- +goose Down
DROP INDEX executions_parent_step;
ALTER TABLE executions DROP COLUMN parent_step;
