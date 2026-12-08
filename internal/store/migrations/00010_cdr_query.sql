-- +goose Up
ALTER TABLE cdr_flows ADD COLUMN exec_id VARCHAR(64) NOT NULL DEFAULT '' AFTER call_uuid;
UPDATE cdr_flows SET exec_id = CONCAT('legacy-', id) WHERE exec_id = '';
ALTER TABLE cdr_flows ADD UNIQUE KEY uk_cdr_flows_node_exec (fs_node, exec_id);
ALTER TABLE cdr_flows ADD KEY idx_cdr_flows_domain_call_start (domain, call_uuid, start_epoch);

ALTER TABLE cdr_calls ADD KEY idx_cdr_calls_domain_node_start (domain, node, start_epoch);

-- +goose Down
ALTER TABLE cdr_calls DROP INDEX idx_cdr_calls_domain_node_start;
ALTER TABLE cdr_flows DROP INDEX idx_cdr_flows_domain_call_start;
ALTER TABLE cdr_flows DROP INDEX uk_cdr_flows_node_exec;
ALTER TABLE cdr_flows DROP COLUMN exec_id;
