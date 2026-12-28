package store

import (
	"context"
	"fmt"
	"strings"

	"gorm.io/gorm"
)

func migrateControlCDRSchema(ctx context.Context, db *gorm.DB, driver string) error {
	switch strings.ToLower(strings.TrimSpace(driver)) {
	case "mysql":
		for _, statement := range mysqlControlCDRTableDDL() {
			if err := db.WithContext(ctx).Exec(statement).Error; err != nil {
				return fmt.Errorf("create mysql control cdr table: %w", err)
			}
		}
		return nil
	case "postgres", "postgresql":
		for _, statement := range postgresControlCDRTableDDL() {
			if err := db.WithContext(ctx).Exec(statement).Error; err != nil {
				return fmt.Errorf("create postgres control cdr table: %w", err)
			}
		}
		return nil
	default:
		return fmt.Errorf("unsupported control cdr driver %q", driver)
	}
}

func mysqlControlCDRTableDDL() []string {
	return []string{
		`CREATE TABLE IF NOT EXISTS cdr_call_checkpoints (
		node VARCHAR(64) NOT NULL,
		call_id VARCHAR(64) NOT NULL,
		domain VARCHAR(64) NOT NULL,
		call_month INT NOT NULL DEFAULT 0,
		started_at DATETIME(6) NOT NULL,
		snapshot LONGTEXT NOT NULL,
		updated_at DATETIME(6) NOT NULL,
		PRIMARY KEY (node, call_id),
		KEY idx_cdr_call_checkpoints_updated (updated_at)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,
		`CREATE TABLE IF NOT EXISTS cdr_queue_attempt_checkpoints (
		id VARCHAR(36) NOT NULL,
		domain VARCHAR(64) NOT NULL,
		node VARCHAR(64) NOT NULL,
		call_id VARCHAR(64) NOT NULL,
		queue_name VARCHAR(64) NOT NULL,
		call_month INT NOT NULL DEFAULT 0,
		enqueued_at DATETIME(6) NOT NULL,
		snapshot LONGTEXT NOT NULL,
		updated_at DATETIME(6) NOT NULL,
		PRIMARY KEY (id),
		KEY idx_cdr_queue_checkpoints_node (node),
		KEY idx_cdr_queue_checkpoints_updated (updated_at)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,
		`CREATE TABLE IF NOT EXISTS cdr_annotation_outbox (
		domain VARCHAR(64) NOT NULL,
		node VARCHAR(64) NOT NULL,
		call_id VARCHAR(64) NOT NULL,
		revision BIGINT UNSIGNED NOT NULL,
		payload LONGTEXT NOT NULL,
		updated_at DATETIME(6) NOT NULL,
		PRIMARY KEY (domain, node, call_id),
		KEY idx_cdr_annotation_outbox_updated (updated_at)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,
	}
}

func postgresControlCDRTableDDL() []string {
	return []string{
		`CREATE TABLE IF NOT EXISTS cdr_call_checkpoints (
		node VARCHAR(64) NOT NULL,
		call_id VARCHAR(64) NOT NULL,
		domain VARCHAR(64) NOT NULL,
		call_month INTEGER NOT NULL DEFAULT 0,
		started_at TIMESTAMP(6) NOT NULL,
		snapshot TEXT NOT NULL,
		updated_at TIMESTAMP(6) NOT NULL,
		PRIMARY KEY (node, call_id)
	)`,
		`CREATE INDEX IF NOT EXISTS idx_cdr_call_checkpoints_updated ON cdr_call_checkpoints (updated_at)`,
		`CREATE TABLE IF NOT EXISTS cdr_queue_attempt_checkpoints (
		id VARCHAR(36) NOT NULL,
		domain VARCHAR(64) NOT NULL,
		node VARCHAR(64) NOT NULL,
		call_id VARCHAR(64) NOT NULL,
		queue_name VARCHAR(64) NOT NULL,
		call_month INTEGER NOT NULL DEFAULT 0,
		enqueued_at TIMESTAMP(6) NOT NULL,
		snapshot TEXT NOT NULL,
		updated_at TIMESTAMP(6) NOT NULL,
		PRIMARY KEY (id)
	)`,
		`CREATE INDEX IF NOT EXISTS idx_cdr_queue_checkpoints_node ON cdr_queue_attempt_checkpoints (node)`,
		`CREATE INDEX IF NOT EXISTS idx_cdr_queue_checkpoints_updated ON cdr_queue_attempt_checkpoints (updated_at)`,
		`CREATE TABLE IF NOT EXISTS cdr_annotation_outbox (
		domain VARCHAR(64) NOT NULL,
		node VARCHAR(64) NOT NULL,
		call_id VARCHAR(64) NOT NULL,
		revision BIGINT NOT NULL,
		payload TEXT NOT NULL,
		updated_at TIMESTAMP(6) NOT NULL,
		PRIMARY KEY (domain, node, call_id)
	)`,
		`CREATE INDEX IF NOT EXISTS idx_cdr_annotation_outbox_updated ON cdr_annotation_outbox (updated_at)`,
	}
}
