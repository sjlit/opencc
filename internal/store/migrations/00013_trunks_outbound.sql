-- +goose Up
ALTER TABLE devices ADD COLUMN version BIGINT UNSIGNED NOT NULL DEFAULT 1;
ALTER TABLE queues ADD COLUMN version BIGINT UNSIGNED NOT NULL DEFAULT 1;
ALTER TABLE inbound_routes ADD COLUMN version BIGINT UNSIGNED NOT NULL DEFAULT 1;

CREATE TABLE IF NOT EXISTS trunks (
    id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    domain VARCHAR(64) NOT NULL,
    name VARCHAR(64) NOT NULL,
    mode VARCHAR(32) NOT NULL,
    profile VARCHAR(64) NOT NULL DEFAULT 'default',
    gateway_name VARCHAR(64) NOT NULL DEFAULT '',
    proxy VARCHAR(255) NOT NULL DEFAULT '',
    transport VARCHAR(16) NOT NULL DEFAULT 'udp',
    username VARCHAR(128) NOT NULL DEFAULT '',
    password VARCHAR(128) NOT NULL DEFAULT '',
    from_domain VARCHAR(128) NOT NULL DEFAULT '',
    from_user VARCHAR(128) NOT NULL DEFAULT '',
    register_user VARCHAR(64) NOT NULL DEFAULT '',
    register_password VARCHAR(128) NOT NULL DEFAULT '',
    caller_id_name VARCHAR(128) NOT NULL DEFAULT '',
    caller_id_number VARCHAR(64) NOT NULL DEFAULT '',
    expire_seconds INT NOT NULL DEFAULT 3600,
    retry_seconds INT NOT NULL DEFAULT 30,
    codec_prefs VARCHAR(255) NOT NULL DEFAULT '',
    enabled TINYINT(1) NOT NULL DEFAULT 1,
    version BIGINT UNSIGNED NOT NULL DEFAULT 1,
    created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    PRIMARY KEY (id),
    UNIQUE KEY uk_trunks_domain_name (domain, name),
    KEY idx_trunks_mode (mode, enabled),
    KEY idx_trunks_register_user (domain, register_user)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE IF NOT EXISTS outbound_routes (
    id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    domain VARCHAR(64) NOT NULL,
    name VARCHAR(64) NOT NULL,
    priority INT NOT NULL DEFAULT 0,
    match_prefix VARCHAR(32) NOT NULL,
    strip_digits INT NOT NULL DEFAULT 0,
    prepend VARCHAR(32) NOT NULL DEFAULT '',
    trunk_name VARCHAR(64) NOT NULL,
    caller_id_mode VARCHAR(16) NOT NULL DEFAULT 'trunk',
    caller_id_number VARCHAR(64) NOT NULL DEFAULT '',
    enabled TINYINT(1) NOT NULL DEFAULT 1,
    version BIGINT UNSIGNED NOT NULL DEFAULT 1,
    created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    PRIMARY KEY (id),
    UNIQUE KEY uk_outbound_routes_domain_name (domain, name),
    KEY idx_outbound_routes_lookup (domain, enabled, priority)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

-- +goose Down
DROP TABLE IF EXISTS outbound_routes;
DROP TABLE IF EXISTS trunks;
ALTER TABLE inbound_routes DROP COLUMN version;
ALTER TABLE queues DROP COLUMN version;
ALTER TABLE devices DROP COLUMN version;
