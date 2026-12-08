-- +goose Up
UPDATE flows SET domain = 'default' WHERE domain = '' AND flow_id = 'default';

ALTER TABLE cdr_legs ADD COLUMN domain VARCHAR(64) NOT NULL DEFAULT '' AFTER leg_uuid;
ALTER TABLE cdr_legs ADD KEY idx_cdr_legs_domain_call (domain, call_uuid);

ALTER TABLE cdr_flows ADD COLUMN domain VARCHAR(64) NOT NULL DEFAULT '' AFTER id;
ALTER TABLE cdr_flows ADD COLUMN fs_node VARCHAR(64) NOT NULL DEFAULT '' AFTER domain;
ALTER TABLE cdr_flows ADD KEY idx_cdr_flows_domain_call (domain, call_uuid);

-- +goose Down
ALTER TABLE cdr_flows DROP INDEX idx_cdr_flows_domain_call;
ALTER TABLE cdr_flows DROP COLUMN fs_node;
ALTER TABLE cdr_flows DROP COLUMN domain;

ALTER TABLE cdr_legs DROP INDEX idx_cdr_legs_domain_call;
ALTER TABLE cdr_legs DROP COLUMN domain;
