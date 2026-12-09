-- +goose Up
-- Superseded by idx_cdr_flows_domain_call_start (domain, call_uuid, start_epoch).
ALTER TABLE cdr_flows DROP INDEX idx_cdr_flows_domain_call;

-- +goose Down
ALTER TABLE cdr_flows ADD KEY idx_cdr_flows_domain_call (domain, call_uuid);
