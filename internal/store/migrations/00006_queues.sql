-- Queue definitions are strictly domain-scoped. The previous tables were an
-- early placeholder and are empty in current deployments.
-- +goose Up
DROP TABLE IF EXISTS queue_members;
DROP TABLE IF EXISTS queues;

CREATE TABLE queues (
    id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    domain VARCHAR(64) NOT NULL,
    name VARCHAR(64) NOT NULL,
    strategy VARCHAR(32) NOT NULL DEFAULT 'longest-idle-agent',
    max_wait INT NOT NULL DEFAULT 120,
    ring_timeout INT NOT NULL DEFAULT 30,
    retry_delay INT NOT NULL DEFAULT 5,
    wrap_up INT NOT NULL DEFAULT 0,
    max_waiting INT NOT NULL DEFAULT 0,
    service_level INT NOT NULL DEFAULT 20,
    moh VARCHAR(255) NOT NULL DEFAULT '',
    announce_interval INT NOT NULL DEFAULT 0,
    enabled TINYINT(1) NOT NULL DEFAULT 1,
    created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    PRIMARY KEY (id),
    UNIQUE KEY uk_queues_domain_name (domain, name)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE queue_members (
    id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    queue_id BIGINT UNSIGNED NOT NULL,
    extension VARCHAR(64) NOT NULL,
    penalty INT NOT NULL DEFAULT 0,
    enabled TINYINT(1) NOT NULL DEFAULT 1,
    created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    PRIMARY KEY (id),
    UNIQUE KEY uk_queue_members_queue_extension (queue_id, extension),
    KEY idx_queue_members_extension (extension)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

-- +goose Down
DROP TABLE IF EXISTS queue_members;
DROP TABLE IF EXISTS queues;

CREATE TABLE queues (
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

CREATE TABLE queue_members (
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
