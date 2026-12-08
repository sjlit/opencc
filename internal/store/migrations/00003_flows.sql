-- +goose Up
CREATE TABLE IF NOT EXISTS flows (
    id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    domain VARCHAR(64) NOT NULL DEFAULT '',
    flow_id VARCHAR(64) NOT NULL,
    name VARCHAR(128) NOT NULL DEFAULT '',
    version INT NOT NULL DEFAULT 1,
    definition LONGTEXT NOT NULL,
    enabled TINYINT(1) NOT NULL DEFAULT 1,
    created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    PRIMARY KEY (id),
    UNIQUE KEY uk_flows_domain_flow_version (domain, flow_id, version),
    KEY idx_flows_domain_flow (domain, flow_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

INSERT INTO flows (domain, flow_id, name, version, definition, enabled)
VALUES ('default', 'default', 'default smoke flow', 1, '{"id":"default","name":"default smoke flow","version":1,"start":"start","nodes":[{"id":"start","title":"start","runable":"start","nexts":[{"result":"@success","target":"welcome"}]},{"id":"welcome","title":"welcome","runable":"playback","args":{"sound":"spec/incoming_welcome.wav"},"nexts":[{"result":"@success","target":"menu"},{"result":"@error","target":"hangup"}]},{"id":"menu","title":"main menu","runable":"menu","args":{"sound":"spec/playmusic_tip.wav","store_variable":"menu_choice","min":1,"max":1,"tries":2,"timeout":5000,"terminator":"#","invalid_sound":"silence_stream://250","regexp":"[12]"},"nexts":[{"result":"1","target":"pressed"},{"result":"2","target":"pressed"},{"result":"@timeout","target":"hangup"},{"result":"@error","target":"hangup"}]},{"id":"pressed","title":"pressed","runable":"playback","args":{"sound":"spec/incoming_welcome.wav"},"nexts":[{"result":"@success","target":"hangup"},{"result":"@error","target":"hangup"}]},{"id":"hangup","title":"hangup","runable":"hangup","args":{"cause":"NORMAL_CLEARING"}}]}', 1)
ON DUPLICATE KEY UPDATE definition = VALUES(definition), name = VALUES(name), enabled = 1;

-- +goose Down
DROP TABLE IF EXISTS flows;
