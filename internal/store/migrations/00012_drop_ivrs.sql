-- +goose Up
-- IVR definitions moved to flows/flow versions; the legacy ivrs table has no
-- readers or writers.
DROP TABLE IF EXISTS ivrs;

-- +goose Down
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
