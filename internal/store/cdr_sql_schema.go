package store

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/sjlit/opencc/internal/timebase"
)

// SQL CDR fact tables are created with explicit DDL rather than GORM
// AutoMigrate: they are monthly RANGE-partitioned by call_month and every
// unique key includes the partition column. This gives SQL deployments the
// same whole-month retention semantics as ClickHouse.

const (
	sqlPartitionMonthsBack   = 72
	sqlPartitionMonthsAhead  = 24
	sqlPartitionTableMaxName = 60
)

type sqlPartitionDef struct {
	name string
	from int
	to   int
}

func monthSeq(t time.Time) int {
	t = timebase.In(t)
	return t.Year()*12 + int(t.Month()) - 1
}

func monthFromSeq(seq int) int {
	year := seq / 12
	month := seq%12 + 1
	return year*100 + month
}

func sqlPartitionDefs(now time.Time) []sqlPartitionDef {
	current := monthSeq(now)
	start := current - sqlPartitionMonthsBack
	end := current + sqlPartitionMonthsAhead
	defs := make([]sqlPartitionDef, 0, end-start+1)
	for seq := start; seq <= end; seq++ {
		defs = append(defs, sqlPartitionDef{
			name: "p" + strconv.Itoa(monthFromSeq(seq)),
			from: monthFromSeq(seq),
			to:   monthFromSeq(seq + 1),
		})
	}
	return defs
}

// migrateControlCDRSchema creates the primary-database tables that belong to
// the control plane regardless of which CDR fact backend is selected:
// active-call checkpoints and the annotation outbox.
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

func migrateSQLCDRSchema(ctx context.Context, db *gorm.DB, driver string, now time.Time) error {
	switch strings.ToLower(strings.TrimSpace(driver)) {
	case "mysql":
		return migrateMySQLCDRSchema(ctx, db, now)
	case "postgres", "postgresql":
		return migratePostgresCDRSchema(ctx, db, now)
	default:
		return fmt.Errorf("unsupported SQL CDR driver %q", driver)
	}
}

func migrateMySQLCDRSchema(ctx context.Context, db *gorm.DB, now time.Time) error {
	defs := sqlPartitionDefs(now)
	for _, table := range mysqlCDRTableDDL() {
		if err := db.WithContext(ctx).Exec(table).Error; err != nil {
			return fmt.Errorf("create mysql cdr table: %w", err)
		}
	}
	for _, table := range []string{"cdr_calls", "cdr_legs", "cdr_queue_attempts", "flow_run_steps"} {
		if err := ensureMySQLPartitions(ctx, db, table, defs); err != nil {
			return err
		}
	}
	return nil
}

func mysqlCDRTableDDL() []string {
	bound := func() string {
		defs := sqlPartitionDefs(time.Now())
		parts := make([]string, 0, len(defs)+1)
		for _, def := range defs {
			parts = append(parts, fmt.Sprintf("PARTITION %s VALUES LESS THAN (%d)", def.name, def.to))
		}
		parts = append(parts, "PARTITION pmax VALUES LESS THAN MAXVALUE")
		return strings.Join(parts, ",\n\t\t")
	}
	return []string{
		`CREATE TABLE IF NOT EXISTS cdr_calls (
		call_month INT NOT NULL,
		node VARCHAR(64) NOT NULL,
		call_id VARCHAR(64) NOT NULL,
		domain VARCHAR(64) NOT NULL,
		direction VARCHAR(32) NOT NULL,
		caller VARCHAR(64) NOT NULL,
		callee VARCHAR(64) NOT NULL,
		caller_device_number VARCHAR(64) NOT NULL DEFAULT '',
		last_agent_user_id BIGINT UNSIGNED NOT NULL DEFAULT 0,
		last_agent_username VARCHAR(64) NOT NULL DEFAULT '',
		last_agent_device_number VARCHAR(64) NOT NULL DEFAULT '',
		state VARCHAR(32) NOT NULL,
		end_reason VARCHAR(32) NOT NULL DEFAULT '',
		started_at DATETIME(6) NOT NULL,
		answered_at DATETIME(6) NULL,
		first_agent_answered_at DATETIME(6) NULL,
		hangup_at DATETIME(6) NULL,
		finalized_at DATETIME(6) NULL,
		bill_seconds BIGINT NOT NULL DEFAULT 0,
		agent_talk_seconds BIGINT NOT NULL DEFAULT 0,
		transfer_count INT NOT NULL DEFAULT 0,
		hangup_cause VARCHAR(64) NOT NULL DEFAULT '',
		created_at DATETIME(6) NOT NULL,
		updated_at DATETIME(6) NOT NULL,
		PRIMARY KEY (call_month, node, call_id),
		KEY idx_cdr_calls_domain_start (domain, started_at),
		KEY idx_cdr_calls_domain_node_start (domain, node, started_at),
		KEY idx_cdr_calls_caller (caller),
		KEY idx_cdr_calls_callee (callee),
		KEY idx_cdr_calls_caller_device (caller_device_number),
		KEY idx_cdr_calls_last_agent_user (last_agent_user_id),
		KEY idx_cdr_calls_last_agent_device (last_agent_device_number),
		KEY idx_cdr_calls_state (state),
		KEY idx_cdr_calls_finalized (finalized_at)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci
	PARTITION BY RANGE (call_month) (
		` + bound() + `
	)`,
		`CREATE TABLE IF NOT EXISTS cdr_legs (
		call_month INT NOT NULL,
		node VARCHAR(64) NOT NULL,
		call_id VARCHAR(64) NOT NULL,
		leg_id VARCHAR(64) NOT NULL,
		domain VARCHAR(64) NOT NULL,
		device_number VARCHAR(64) NOT NULL DEFAULT '',
		user_id BIGINT UNSIGNED NOT NULL DEFAULT 0,
		leg_role VARCHAR(32) NOT NULL DEFAULT '',
		trunk_name VARCHAR(64) NOT NULL DEFAULT '',
		gateway_name VARCHAR(64) NOT NULL DEFAULT '',
		direction VARCHAR(32) NOT NULL,
		state VARCHAR(32) NOT NULL,
		queue_attempt_id VARCHAR(36) NULL,
		queue_name VARCHAR(64) NOT NULL DEFAULT '',
		recording_id VARCHAR(64) NULL,
		is_primary TINYINT(1) NOT NULL DEFAULT 0,
		started_at DATETIME(6) NOT NULL,
		answered_at DATETIME(6) NULL,
		bridged_at DATETIME(6) NULL,
		hangup_at DATETIME(6) NULL,
		bill_seconds BIGINT NOT NULL DEFAULT 0,
		hangup_cause VARCHAR(64) NOT NULL DEFAULT '',
		created_at DATETIME(6) NOT NULL,
		updated_at DATETIME(6) NOT NULL,
		PRIMARY KEY (call_month, node, leg_id),
		KEY idx_cdr_legs_call_id (node, call_id),
		KEY idx_cdr_legs_domain_call (domain, call_id, call_month),
		KEY idx_cdr_legs_domain_role_device (domain, leg_role, device_number),
		KEY idx_cdr_legs_user (user_id),
		KEY idx_cdr_legs_queue_attempt (queue_attempt_id),
		KEY idx_cdr_legs_recording (recording_id)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci
	PARTITION BY RANGE (call_month) (
		` + bound() + `
	)`,
		`CREATE TABLE IF NOT EXISTS cdr_queue_attempts (
		id VARCHAR(36) NOT NULL,
		call_month INT NOT NULL,
		domain VARCHAR(64) NOT NULL,
		node VARCHAR(64) NOT NULL,
		call_id VARCHAR(64) NOT NULL,
		queue_name VARCHAR(64) NOT NULL,
		enqueued_at DATETIME(6) NOT NULL,
		dequeued_at DATETIME(6) NULL,
		wait_seconds BIGINT NOT NULL DEFAULT 0,
		max_wait_seconds BIGINT NOT NULL DEFAULT 0,
		service_level_target_seconds BIGINT NOT NULL DEFAULT 0,
		result VARCHAR(32) NOT NULL,
		answered_leg_id VARCHAR(64) NULL,
		answered_device_number VARCHAR(64) NOT NULL DEFAULT '',
		answered_user_id BIGINT UNSIGNED NOT NULL DEFAULT 0,
		finished TINYINT(1) NOT NULL DEFAULT 1,
		finalized_at DATETIME(6) NULL,
		created_at DATETIME(6) NOT NULL,
		updated_at DATETIME(6) NOT NULL,
		PRIMARY KEY (id, call_month),
		KEY idx_cdr_queue_attempts_domain_queue_enqueued (domain, queue_name, enqueued_at),
		KEY idx_cdr_queue_attempts_domain_result (domain, result),
		KEY idx_cdr_queue_attempts_domain_enqueued (domain, enqueued_at),
		KEY idx_cdr_queue_attempts_node_call (node, call_id),
		KEY idx_cdr_queue_attempts_call_id (call_id),
		KEY idx_cdr_queue_attempts_answered_leg (answered_leg_id),
		KEY idx_cdr_queue_attempts_answered_user (answered_user_id),
		KEY idx_cdr_queue_attempts_finished (finished),
		KEY idx_cdr_queue_attempts_finalized (finalized_at)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci
	PARTITION BY RANGE (call_month) (
		` + bound() + `
	)`,
		`CREATE TABLE IF NOT EXISTS flow_run_steps (
		id VARCHAR(36) NOT NULL,
		call_month INT NOT NULL,
		run_id VARCHAR(36) NOT NULL,
		domain VARCHAR(64) NOT NULL DEFAULT '',
		node VARCHAR(64) NOT NULL DEFAULT '',
		call_id VARCHAR(64) NOT NULL DEFAULT '',
		seq INT NOT NULL DEFAULT 0,
		flow_id VARCHAR(64) NOT NULL DEFAULT '',
		flow_version INT NOT NULL DEFAULT 0,
		node_id VARCHAR(64) NOT NULL,
		title VARCHAR(128) NOT NULL,
		runnable VARCHAR(64) NOT NULL,
		arguments LONGTEXT NOT NULL,
		result VARCHAR(128) NOT NULL,
		error VARCHAR(512) NOT NULL,
		started_at DATETIME(6) NOT NULL,
		ended_at DATETIME(6) NOT NULL,
		PRIMARY KEY (id, call_month),
		KEY idx_flow_run_steps_run_seq (run_id, seq),
		KEY idx_flow_run_steps_domain_call (domain, call_id, started_at),
		KEY idx_flow_run_steps_node_call (node, call_id, started_at)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci
	PARTITION BY RANGE (call_month) (
		` + bound() + `
	)`,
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

func ensureMySQLPartitions(ctx context.Context, db *gorm.DB, table string, defs []sqlPartitionDef) error {
	var existing []string
	if err := db.WithContext(ctx).Raw(
		"SELECT CAST(partition_name AS CHAR) FROM information_schema.partitions "+
			"WHERE table_schema = DATABASE() AND table_name = ? AND partition_name IS NOT NULL",
		table,
	).Scan(&existing).Error; err != nil {
		return fmt.Errorf("list mysql partitions for %s: %w", table, err)
	}
	if len(existing) == 0 {
		return fmt.Errorf("table %s is not monthly partitioned; drop and recreate the CDR tables", table)
	}
	have := make(map[string]struct{}, len(existing))
	maxSeq := 0
	hasMax := false
	for _, name := range existing {
		have[name] = struct{}{}
		if name == "pmax" || name == "pMAX" {
			hasMax = true
			continue
		}
		if len(name) == 7 && name[0] == 'p' {
			year, err1 := strconv.Atoi(name[1:5])
			month, err2 := strconv.Atoi(name[5:7])
			if err1 == nil && err2 == nil && year > 2000 && month >= 1 && month <= 12 {
				seq := year*12 + month - 1
				if seq > maxSeq {
					maxSeq = seq
				}
			}
		}
	}
	if !hasMax {
		// Older schemas without a catch-all partition cannot be extended by
		// reorganization; require a clean recreation.
		return fmt.Errorf("table %s is missing pmax partition; drop and recreate the CDR tables", table)
	}
	for _, def := range defs {
		if _, ok := have[def.name]; ok {
			continue
		}
		seq := def.from/100*12 + def.from%100 - 1
		if seq <= maxSeq {
			continue
		}
		statement := fmt.Sprintf(
			"ALTER TABLE `%s` REORGANIZE PARTITION pmax INTO (PARTITION %s VALUES LESS THAN (%d), PARTITION pmax VALUES LESS THAN MAXVALUE)",
			table, def.name, def.to,
		)
		if err := db.WithContext(ctx).Exec(statement).Error; err != nil {
			return fmt.Errorf("extend mysql partition %s.%s: %w", table, def.name, err)
		}
		have[def.name] = struct{}{}
		maxSeq = seq
	}
	return nil
}

// EnsureSQLCDRPartitions extends future monthly partitions for the active
// SQL CDR backend. It is idempotent and called by startup plus the daily
// maintenance loop.
func (s *Store) EnsureSQLCDRPartitions(ctx context.Context, now time.Time) error {
	if s == nil || s.db == nil || s.CDRBackendKind() != "sql" {
		return nil
	}
	if err := migrateSQLCDRSchema(ctx, s.db, s.db.Dialector.Name(), now); err != nil {
		return err
	}
	return nil
}

// DropExpiredSQLCDRPartitions drops whole monthly partitions whose month has
// ended at or before cutoff. It applies to all SQL fact tables together so a
// call and its children expire as one unit. Returns the number of partitions
// dropped.
func (s *Store) DropExpiredSQLCDRPartitions(ctx context.Context, cutoff time.Time) (int64, error) {
	if s == nil || s.db == nil || s.CDRBackendKind() != "sql" {
		return 0, nil
	}
	cutoffMonth := timebase.MonthKey(cutoff)
	if cutoffMonth == 0 {
		return 0, nil
	}
	driver := strings.ToLower(s.db.Dialector.Name())
	var dropped int64
	for _, table := range []string{"cdr_calls", "cdr_legs", "cdr_queue_attempts", "flow_run_steps"} {
		var names []string
		switch driver {
		case "mysql":
			if err := s.db.WithContext(ctx).Raw(
				"SELECT CAST(partition_name AS CHAR) FROM information_schema.partitions "+
					"WHERE table_schema = DATABASE() AND table_name = ? AND partition_name IS NOT NULL",
				table,
			).Scan(&names).Error; err != nil {
				return dropped, fmt.Errorf("list mysql partitions for %s: %w", table, err)
			}
		case "postgres", "postgresql":
			if err := s.db.WithContext(ctx).Raw(
				"SELECT child.relname FROM pg_inherits i "+
					"JOIN pg_class parent ON parent.oid = i.inhparent "+
					"JOIN pg_class child ON child.oid = i.inhrelid "+
					"WHERE parent.relname = ?", table,
			).Scan(&names).Error; err != nil {
				return dropped, fmt.Errorf("list postgres partitions for %s: %w", table, err)
			}
		default:
			return dropped, fmt.Errorf("unsupported SQL driver %q", driver)
		}
		for _, name := range names {
			key := name
			if driver != "mysql" && strings.HasPrefix(name, table+"_") {
				key = strings.TrimPrefix(name, table+"_")
			}
			if len(key) != 7 || key[0] != 'p' {
				continue
			}
			month, err := strconv.Atoi(key[1:])
			if err != nil || month >= cutoffMonth {
				continue
			}
			var statement string
			if driver == "mysql" {
				statement = fmt.Sprintf("ALTER TABLE `%s` DROP PARTITION `%s`", table, key)
			} else {
				statement = fmt.Sprintf(`DROP TABLE IF EXISTS "%s_%s"`, table, key)
			}
			if err := s.db.WithContext(ctx).Exec(statement).Error; err != nil {
				return dropped, fmt.Errorf("drop expired partition %s.%s: %w", table, key, err)
			}
			dropped++
		}
	}
	return dropped, nil
}

func migratePostgresCDRSchema(ctx context.Context, db *gorm.DB, now time.Time) error {
	for _, statement := range postgresCDRParentDDL() {
		if err := db.WithContext(ctx).Exec(statement).Error; err != nil {
			return fmt.Errorf("create postgres cdr table: %w", err)
		}
	}
	defs := sqlPartitionDefs(now)
	for _, table := range []string{"cdr_calls", "cdr_legs", "cdr_queue_attempts", "flow_run_steps"} {
		for _, def := range defs {
			name := fmt.Sprintf("%s_%s", table, def.name)
			statement := fmt.Sprintf(
				"CREATE TABLE IF NOT EXISTS %s PARTITION OF %s FOR VALUES FROM (%d) TO (%d)",
				name, table, def.from, def.to,
			)
			if err := db.WithContext(ctx).Exec(statement).Error; err != nil {
				return fmt.Errorf("create postgres partition %s: %w", name, err)
			}
		}
	}
	return nil
}

func postgresCDRParentDDL() []string {
	return []string{
		`CREATE TABLE IF NOT EXISTS cdr_calls (
		call_month INTEGER NOT NULL,
		node VARCHAR(64) NOT NULL,
		call_id VARCHAR(64) NOT NULL,
		domain VARCHAR(64) NOT NULL,
		direction VARCHAR(32) NOT NULL,
		caller VARCHAR(64) NOT NULL,
		callee VARCHAR(64) NOT NULL,
		caller_device_number VARCHAR(64) NOT NULL DEFAULT '',
		last_agent_user_id BIGINT NOT NULL DEFAULT 0,
		last_agent_username VARCHAR(64) NOT NULL DEFAULT '',
		last_agent_device_number VARCHAR(64) NOT NULL DEFAULT '',
		state VARCHAR(32) NOT NULL,
		end_reason VARCHAR(32) NOT NULL DEFAULT '',
		started_at TIMESTAMP(6) NOT NULL,
		answered_at TIMESTAMP(6) NULL,
		first_agent_answered_at TIMESTAMP(6) NULL,
		hangup_at TIMESTAMP(6) NULL,
		finalized_at TIMESTAMP(6) NULL,
		bill_seconds BIGINT NOT NULL DEFAULT 0,
		agent_talk_seconds BIGINT NOT NULL DEFAULT 0,
		transfer_count INTEGER NOT NULL DEFAULT 0,
		hangup_cause VARCHAR(64) NOT NULL DEFAULT '',
		created_at TIMESTAMP(6) NOT NULL,
		updated_at TIMESTAMP(6) NOT NULL,
		PRIMARY KEY (call_month, node, call_id)
	) PARTITION BY RANGE (call_month)`,
		`CREATE INDEX IF NOT EXISTS idx_cdr_calls_domain_start ON cdr_calls (domain, started_at)`,
		`CREATE INDEX IF NOT EXISTS idx_cdr_calls_domain_node_start ON cdr_calls (domain, node, started_at)`,
		`CREATE INDEX IF NOT EXISTS idx_cdr_calls_caller ON cdr_calls (caller)`,
		`CREATE INDEX IF NOT EXISTS idx_cdr_calls_callee ON cdr_calls (callee)`,
		`CREATE INDEX IF NOT EXISTS idx_cdr_calls_caller_device ON cdr_calls (caller_device_number)`,
		`CREATE INDEX IF NOT EXISTS idx_cdr_calls_last_agent_user ON cdr_calls (last_agent_user_id)`,
		`CREATE INDEX IF NOT EXISTS idx_cdr_calls_last_agent_device ON cdr_calls (last_agent_device_number)`,
		`CREATE INDEX IF NOT EXISTS idx_cdr_calls_state ON cdr_calls (state)`,
		`CREATE INDEX IF NOT EXISTS idx_cdr_calls_finalized ON cdr_calls (finalized_at)`,
		`CREATE TABLE IF NOT EXISTS cdr_legs (
		call_month INTEGER NOT NULL,
		node VARCHAR(64) NOT NULL,
		call_id VARCHAR(64) NOT NULL,
		leg_id VARCHAR(64) NOT NULL,
		domain VARCHAR(64) NOT NULL,
		device_number VARCHAR(64) NOT NULL DEFAULT '',
		user_id BIGINT NOT NULL DEFAULT 0,
		leg_role VARCHAR(32) NOT NULL DEFAULT '',
		trunk_name VARCHAR(64) NOT NULL DEFAULT '',
		gateway_name VARCHAR(64) NOT NULL DEFAULT '',
		direction VARCHAR(32) NOT NULL,
		state VARCHAR(32) NOT NULL,
		queue_attempt_id VARCHAR(36) NULL,
		queue_name VARCHAR(64) NOT NULL DEFAULT '',
		recording_id VARCHAR(64) NULL,
		is_primary BOOLEAN NOT NULL DEFAULT FALSE,
		started_at TIMESTAMP(6) NOT NULL,
		answered_at TIMESTAMP(6) NULL,
		bridged_at TIMESTAMP(6) NULL,
		hangup_at TIMESTAMP(6) NULL,
		bill_seconds BIGINT NOT NULL DEFAULT 0,
		hangup_cause VARCHAR(64) NOT NULL DEFAULT '',
		created_at TIMESTAMP(6) NOT NULL,
		updated_at TIMESTAMP(6) NOT NULL,
		PRIMARY KEY (call_month, node, leg_id)
	) PARTITION BY RANGE (call_month)`,
		`CREATE INDEX IF NOT EXISTS idx_cdr_legs_call_id ON cdr_legs (node, call_id)`,
		`CREATE INDEX IF NOT EXISTS idx_cdr_legs_domain_call ON cdr_legs (domain, call_id, call_month)`,
		`CREATE INDEX IF NOT EXISTS idx_cdr_legs_domain_role_device ON cdr_legs (domain, leg_role, device_number)`,
		`CREATE INDEX IF NOT EXISTS idx_cdr_legs_user ON cdr_legs (user_id)`,
		`CREATE INDEX IF NOT EXISTS idx_cdr_legs_queue_attempt ON cdr_legs (queue_attempt_id)`,
		`CREATE INDEX IF NOT EXISTS idx_cdr_legs_recording ON cdr_legs (recording_id)`,
		`CREATE TABLE IF NOT EXISTS cdr_queue_attempts (
		id VARCHAR(36) NOT NULL,
		call_month INTEGER NOT NULL,
		domain VARCHAR(64) NOT NULL,
		node VARCHAR(64) NOT NULL,
		call_id VARCHAR(64) NOT NULL,
		queue_name VARCHAR(64) NOT NULL,
		enqueued_at TIMESTAMP(6) NOT NULL,
		dequeued_at TIMESTAMP(6) NULL,
		wait_seconds BIGINT NOT NULL DEFAULT 0,
		max_wait_seconds BIGINT NOT NULL DEFAULT 0,
		service_level_target_seconds BIGINT NOT NULL DEFAULT 0,
		result VARCHAR(32) NOT NULL,
		answered_leg_id VARCHAR(64) NULL,
		answered_device_number VARCHAR(64) NOT NULL DEFAULT '',
		answered_user_id BIGINT NOT NULL DEFAULT 0,
		finished BOOLEAN NOT NULL DEFAULT TRUE,
		finalized_at TIMESTAMP(6) NULL,
		created_at TIMESTAMP(6) NOT NULL,
		updated_at TIMESTAMP(6) NOT NULL,
		PRIMARY KEY (id, call_month)
	) PARTITION BY RANGE (call_month)`,
		`CREATE INDEX IF NOT EXISTS idx_cdr_queue_attempts_domain_queue_enqueued ON cdr_queue_attempts (domain, queue_name, enqueued_at)`,
		`CREATE INDEX IF NOT EXISTS idx_cdr_queue_attempts_domain_result ON cdr_queue_attempts (domain, result)`,
		`CREATE INDEX IF NOT EXISTS idx_cdr_queue_attempts_domain_enqueued ON cdr_queue_attempts (domain, enqueued_at)`,
		`CREATE INDEX IF NOT EXISTS idx_cdr_queue_attempts_node_call ON cdr_queue_attempts (node, call_id)`,
		`CREATE INDEX IF NOT EXISTS idx_cdr_queue_attempts_call_id ON cdr_queue_attempts (call_id)`,
		`CREATE INDEX IF NOT EXISTS idx_cdr_queue_attempts_answered_leg ON cdr_queue_attempts (answered_leg_id)`,
		`CREATE INDEX IF NOT EXISTS idx_cdr_queue_attempts_answered_user ON cdr_queue_attempts (answered_user_id)`,
		`CREATE INDEX IF NOT EXISTS idx_cdr_queue_attempts_finished ON cdr_queue_attempts (finished)`,
		`CREATE INDEX IF NOT EXISTS idx_cdr_queue_attempts_finalized ON cdr_queue_attempts (finalized_at)`,
		`CREATE TABLE IF NOT EXISTS flow_run_steps (
		id VARCHAR(36) NOT NULL,
		call_month INTEGER NOT NULL,
		run_id VARCHAR(36) NOT NULL,
		domain VARCHAR(64) NOT NULL DEFAULT '',
		node VARCHAR(64) NOT NULL DEFAULT '',
		call_id VARCHAR(64) NOT NULL DEFAULT '',
		seq INTEGER NOT NULL DEFAULT 0,
		flow_id VARCHAR(64) NOT NULL DEFAULT '',
		flow_version INTEGER NOT NULL DEFAULT 0,
		node_id VARCHAR(64) NOT NULL,
		title VARCHAR(128) NOT NULL,
		runnable VARCHAR(64) NOT NULL,
		arguments TEXT NOT NULL,
		result VARCHAR(128) NOT NULL,
		error VARCHAR(512) NOT NULL,
		started_at TIMESTAMP(6) NOT NULL,
		ended_at TIMESTAMP(6) NOT NULL,
		PRIMARY KEY (id, call_month)
	) PARTITION BY RANGE (call_month)`,
		`CREATE INDEX IF NOT EXISTS idx_flow_run_steps_run_seq ON flow_run_steps (run_id, seq)`,
		`CREATE INDEX IF NOT EXISTS idx_flow_run_steps_domain_call ON flow_run_steps (domain, call_id, started_at)`,
		`CREATE INDEX IF NOT EXISTS idx_flow_run_steps_node_call ON flow_run_steps (node, call_id, started_at)`,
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
