-- +goose Up
ALTER TABLE devices
    ADD COLUMN user_context VARCHAR(64) NOT NULL DEFAULT 'default' AFTER contact,
    ADD COLUMN caller_id_name VARCHAR(128) NOT NULL DEFAULT '' AFTER user_context,
    ADD COLUMN caller_id_number VARCHAR(64) NOT NULL DEFAULT '' AFTER caller_id_name;

-- +goose Down
ALTER TABLE devices
    DROP COLUMN caller_id_number,
    DROP COLUMN caller_id_name,
    DROP COLUMN user_context;
