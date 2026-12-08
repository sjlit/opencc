-- +goose Up
ALTER TABLE queues
    ADD COLUMN tts_engine VARCHAR(32) NOT NULL DEFAULT 'tts_commandline' AFTER moh,
    ADD COLUMN tts_voice VARCHAR(64) NOT NULL DEFAULT '' AFTER tts_engine,
    ADD COLUMN announce_template VARCHAR(255) NOT NULL DEFAULT '' AFTER announce_interval;

UPDATE queues SET moh = 'local_stream://default' WHERE moh = '';
ALTER TABLE queues MODIFY COLUMN moh VARCHAR(255) NOT NULL DEFAULT 'local_stream://default';

-- +goose Down
ALTER TABLE queues MODIFY COLUMN moh VARCHAR(255) NOT NULL DEFAULT '';
ALTER TABLE queues
    DROP COLUMN announce_template,
    DROP COLUMN tts_voice,
    DROP COLUMN tts_engine;
