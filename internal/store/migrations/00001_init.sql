-- +goose Up
CREATE TABLE IF NOT EXISTS devices (
    id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    domain VARCHAR(64) NOT NULL,
    extension VARCHAR(64) NOT NULL,
    display_name VARCHAR(128) NOT NULL DEFAULT '',
    password VARCHAR(128) NOT NULL DEFAULT '',
    call_timeout INT NOT NULL DEFAULT 30,
    contact VARCHAR(255) NOT NULL DEFAULT '',
    status VARCHAR(32) NOT NULL DEFAULT 'unavailable',
    enabled TINYINT(1) NOT NULL DEFAULT 1,
    created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    PRIMARY KEY (id),
    UNIQUE KEY uk_devices_domain_extension (domain, extension),
    KEY idx_devices_domain_status (domain, status)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE IF NOT EXISTS queues (
    id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    domain VARCHAR(64) NOT NULL,
    name VARCHAR(64) NOT NULL,
    strategy VARCHAR(64) NOT NULL DEFAULT 'longest-idle-agent',
    sound VARCHAR(255) NOT NULL DEFAULT '',
    ring_timeout INT NOT NULL DEFAULT 30,
    ring_interval INT NOT NULL DEFAULT 5,
    max_wait INT NOT NULL DEFAULT 120,
    enabled TINYINT(1) NOT NULL DEFAULT 1,
    created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    PRIMARY KEY (id),
    UNIQUE KEY uk_queues_domain_name (domain, name)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE IF NOT EXISTS queue_members (
    id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    queue_id BIGINT UNSIGNED NOT NULL,
    device VARCHAR(128) NOT NULL,
    weight INT NOT NULL DEFAULT 0,
    enabled TINYINT(1) NOT NULL DEFAULT 1,
    created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    PRIMARY KEY (id),
    UNIQUE KEY uk_queue_members_queue_device (queue_id, device),
    KEY idx_queue_members_device (device)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE IF NOT EXISTS ivrs (
    id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    domain VARCHAR(64) NOT NULL,
    name VARCHAR(64) NOT NULL,
    data LONGTEXT NOT NULL,
    version INT NOT NULL DEFAULT 1,
    enabled TINYINT(1) NOT NULL DEFAULT 1,
    created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    PRIMARY KEY (id),
    UNIQUE KEY uk_ivrs_domain_name (domain, name)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE IF NOT EXISTS cdr_calls (
    id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    call_uuid VARCHAR(64) NOT NULL,
    domain VARCHAR(64) NOT NULL DEFAULT '',
    direction VARCHAR(32) NOT NULL DEFAULT '',
    caller VARCHAR(64) NOT NULL DEFAULT '',
    callee VARCHAR(64) NOT NULL DEFAULT '',
    trunk_id VARCHAR(64) NOT NULL DEFAULT '',
    trunk_did VARCHAR(64) NOT NULL DEFAULT '',
    device VARCHAR(128) NOT NULL DEFAULT '',
    status VARCHAR(32) NOT NULL DEFAULT 'in_progress',
    scene VARCHAR(32) NOT NULL DEFAULT '',
    start_epoch BIGINT NOT NULL DEFAULT 0,
    ring_epoch BIGINT NOT NULL DEFAULT 0,
    answer_epoch BIGINT NOT NULL DEFAULT 0,
    hangup_epoch BIGINT NOT NULL DEFAULT 0,
    bill_seconds INT NOT NULL DEFAULT 0,
    hangup_by VARCHAR(32) NOT NULL DEFAULT '',
    hangup_cause VARCHAR(64) NOT NULL DEFAULT '',
    source VARCHAR(32) NOT NULL DEFAULT '',
    ref_id VARCHAR(64) NOT NULL DEFAULT '',
    interrupted TINYINT(1) NOT NULL DEFAULT 0,
    created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    PRIMARY KEY (id),
    UNIQUE KEY uk_cdr_calls_call_uuid (call_uuid),
    KEY idx_cdr_calls_domain_start (domain, start_epoch),
    KEY idx_cdr_calls_caller (caller),
    KEY idx_cdr_calls_callee (callee),
    KEY idx_cdr_calls_device (device),
    KEY idx_cdr_calls_status (status)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE IF NOT EXISTS cdr_legs (
    id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    call_uuid VARCHAR(64) NOT NULL,
    leg_uuid VARCHAR(64) NOT NULL,
    device VARCHAR(128) NOT NULL DEFAULT '',
    scene VARCHAR(32) NOT NULL DEFAULT '',
    direction VARCHAR(32) NOT NULL DEFAULT '',
    status VARCHAR(32) NOT NULL DEFAULT '',
    start_epoch BIGINT NOT NULL DEFAULT 0,
    ring_epoch BIGINT NOT NULL DEFAULT 0,
    answer_epoch BIGINT NOT NULL DEFAULT 0,
    hangup_epoch BIGINT NOT NULL DEFAULT 0,
    hangup_cause VARCHAR(64) NOT NULL DEFAULT '',
    created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    PRIMARY KEY (id),
    UNIQUE KEY uk_cdr_legs_leg_uuid (leg_uuid),
    KEY idx_cdr_legs_call_uuid (call_uuid)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE IF NOT EXISTS cdr_flows (
    id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    call_uuid VARCHAR(64) NOT NULL,
    node_id VARCHAR(64) NOT NULL DEFAULT '',
    name VARCHAR(128) NOT NULL DEFAULT '',
    type VARCHAR(64) NOT NULL DEFAULT '',
    arguments LONGTEXT NOT NULL,
    result VARCHAR(64) NOT NULL DEFAULT '',
    error VARCHAR(512) NOT NULL DEFAULT '',
    start_epoch BIGINT NOT NULL DEFAULT 0,
    end_epoch BIGINT NOT NULL DEFAULT 0,
    created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    PRIMARY KEY (id),
    KEY idx_cdr_flows_call_uuid (call_uuid)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE IF NOT EXISTS recordings (
    id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    call_uuid VARCHAR(64) NOT NULL,
    leg_uuid VARCHAR(64) NOT NULL DEFAULT '',
    path VARCHAR(512) NOT NULL,
    duration INT NOT NULL DEFAULT 0,
    size BIGINT NOT NULL DEFAULT 0,
    created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    PRIMARY KEY (id),
    KEY idx_recordings_call_uuid (call_uuid)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

-- +goose Down
DROP TABLE IF EXISTS recordings;
DROP TABLE IF EXISTS cdr_flows;
DROP TABLE IF EXISTS cdr_legs;
DROP TABLE IF EXISTS cdr_calls;
DROP TABLE IF EXISTS ivrs;
DROP TABLE IF EXISTS queue_members;
DROP TABLE IF EXISTS queues;
DROP TABLE IF EXISTS devices;
