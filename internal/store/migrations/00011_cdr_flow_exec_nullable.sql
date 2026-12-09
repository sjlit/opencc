-- +goose Up
-- NULL allows multiple legacy writers (which do not know exec_id) to insert
-- rows for the same node during a rolling upgrade. New writers always send a
-- UUID; the unique key still deduplicates retries of one execution.
ALTER TABLE cdr_flows MODIFY COLUMN exec_id VARCHAR(64) NULL DEFAULT NULL;
UPDATE cdr_flows SET exec_id = NULL WHERE exec_id = '';

-- +goose Down
UPDATE cdr_flows SET exec_id = CONCAT('legacy-', id) WHERE exec_id IS NULL;
ALTER TABLE cdr_flows MODIFY COLUMN exec_id VARCHAR(64) NOT NULL DEFAULT '';
