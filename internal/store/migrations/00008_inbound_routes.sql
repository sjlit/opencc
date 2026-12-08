-- +goose Up
CREATE TABLE IF NOT EXISTS inbound_routes (
    id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    domain VARCHAR(64) NOT NULL,
    destination VARCHAR(64) NOT NULL,
    flow_id VARCHAR(64) NOT NULL,
    flow_version INT NOT NULL DEFAULT 0,
    enabled TINYINT(1) NOT NULL DEFAULT 1,
    created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    PRIMARY KEY (id),
    UNIQUE KEY uk_inbound_routes_domain_destination (domain, destination),
    KEY idx_inbound_routes_domain_enabled (domain, enabled)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

-- +goose Down
DROP TABLE IF EXISTS inbound_routes;
