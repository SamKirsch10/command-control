-- +goose Up
-- System executions (inventory syncs, D-024) and Ansible inventories (INV-A1, D-029).
ALTER TABLE executions DROP CONSTRAINT executions_kind_check;
ALTER TABLE executions ADD CONSTRAINT executions_kind_check CHECK (kind IN ('job', 'adhoc', 'system'));
ALTER TABLE inventories DROP CONSTRAINT inventories_kind_check;
ALTER TABLE inventories ADD CONSTRAINT inventories_kind_check CHECK (kind IN ('static', 'ansible-file', 'ansible-plugin'));

-- +goose Down
ALTER TABLE inventories DROP CONSTRAINT inventories_kind_check;
ALTER TABLE inventories ADD CONSTRAINT inventories_kind_check CHECK (kind IN ('static'));
ALTER TABLE executions DROP CONSTRAINT executions_kind_check;
ALTER TABLE executions ADD CONSTRAINT executions_kind_check CHECK (kind IN ('job', 'adhoc'));
