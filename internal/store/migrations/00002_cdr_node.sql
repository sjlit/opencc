-- +goose Up
ALTER TABLE cdr_calls ADD COLUMN node VARCHAR(64) NOT NULL DEFAULT '' AFTER id;
ALTER TABLE cdr_calls DROP INDEX uk_cdr_calls_call_uuid;
ALTER TABLE cdr_calls ADD UNIQUE KEY uk_cdr_calls_node_call_uuid (node, call_uuid);
ALTER TABLE cdr_calls ADD KEY idx_cdr_calls_node (node);

ALTER TABLE cdr_legs ADD COLUMN node VARCHAR(64) NOT NULL DEFAULT '' AFTER id;
ALTER TABLE cdr_legs DROP INDEX uk_cdr_legs_leg_uuid;
ALTER TABLE cdr_legs ADD UNIQUE KEY uk_cdr_legs_node_leg_uuid (node, leg_uuid);
ALTER TABLE cdr_legs ADD KEY idx_cdr_legs_node (node);

-- +goose Down
ALTER TABLE cdr_legs DROP INDEX idx_cdr_legs_node;
ALTER TABLE cdr_legs DROP INDEX uk_cdr_legs_node_leg_uuid;
ALTER TABLE cdr_legs ADD UNIQUE KEY uk_cdr_legs_leg_uuid (leg_uuid);
ALTER TABLE cdr_legs DROP COLUMN node;

ALTER TABLE cdr_calls DROP INDEX idx_cdr_calls_node;
ALTER TABLE cdr_calls DROP INDEX uk_cdr_calls_node_call_uuid;
ALTER TABLE cdr_calls ADD UNIQUE KEY uk_cdr_calls_call_uuid (call_uuid);
ALTER TABLE cdr_calls DROP COLUMN node;
