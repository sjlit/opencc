package clickhouse

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"gorm.io/gorm"
)

// FactTables lists every ClickHouse CDR fact table managed by this package.
var FactTables = []string{
	"cdr_calls",
	"cdr_legs",
	"cdr_queue_attempts",
	"flow_run_steps",
	"cdr_call_annotations",
	"report_bucket_rollups",
}

var (
	identifierPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	partitionPattern  = regexp.MustCompile(`^[0-9]{6}$`)
)

// ErrNotConfigured is returned when ClickHouse is not active.
var ErrNotConfigured = errors.New("clickhouse is not configured")

// Migrate creates all ClickHouse fact tables when they are missing. Fact table
// DDL is intentionally explicit: ReplacingMergeTree engines, partitions,
// ordering keys and skip indexes cannot be represented by GORM AutoMigrate.
//
// Every fact table is partitioned by the owning call's local-calendar
// call_month. Retention drops the same month across all tables at once.
func Migrate(ctx context.Context, db *gorm.DB, database, timezone string) error {
	if db == nil {
		return ErrNotConfigured
	}
	if !identifierPattern.MatchString(database) {
		return fmt.Errorf("invalid clickhouse database %q", database)
	}
	if _, err := checkTimezone(timezone); err != nil {
		return err
	}
	statements := schemaStatements(database, timezone)
	for _, statement := range statements {
		if err := db.WithContext(ctx).Exec(statement).Error; err != nil {
			return fmt.Errorf("migrate clickhouse schema: %w", err)
		}
	}
	return nil
}

func schemaStatements(database, timezone string) []string {
	tz := strings.ReplaceAll(timezone, "'", "''")
	dt := fmt.Sprintf("DateTime64(6, '%s')", tz)
	db := quoteIdentifier(database)
	return []string{
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s.cdr_calls (
	call_month UInt32,
	domain String,
	node String,
	call_id String,
	direction String,
	caller String,
	callee String,
	caller_device_number String,
	last_agent_user_id UInt64,
	last_agent_username String,
	last_agent_device_number String,
	state String,
	end_reason String,
	started_at %s,
	answered_at %s,
	first_agent_answered_at %s,
	hangup_at %s,
	finalized_at %s,
	bill_seconds Int64,
	agent_talk_seconds Int64,
	transfer_count Int32,
	hangup_cause String,
	created_at %s,
	updated_at %s,
	version UInt64,
	INDEX idx_cdr_calls_call_id call_id TYPE bloom_filter(0.01) GRANULARITY 4,
	INDEX idx_cdr_calls_caller caller TYPE bloom_filter(0.01) GRANULARITY 4,
	INDEX idx_cdr_calls_callee callee TYPE bloom_filter(0.01) GRANULARITY 4
) ENGINE = ReplacingMergeTree(version)
PARTITION BY call_month
ORDER BY (domain, started_at, node, call_id)`, db, dt, dt, dt, dt, dt, dt, dt),

		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s.cdr_legs (
	call_month UInt32,
	call_started_at %s,
	domain String,
	node String,
	call_id String,
	leg_id String,
	device_number String,
	user_id UInt64,
	leg_role String,
	trunk_name String,
	gateway_name String,
	direction String,
	state String,
	queue_attempt_id String,
	queue_name String,
	recording_id String,
	is_primary UInt8,
	started_at %s,
	answered_at %s,
	bridged_at %s,
	hangup_at %s,
	bill_seconds Int64,
	hangup_cause String,
	created_at %s,
	updated_at %s,
	version UInt64,
	INDEX idx_cdr_legs_call_id call_id TYPE bloom_filter(0.01) GRANULARITY 4,
	INDEX idx_cdr_legs_leg_id leg_id TYPE bloom_filter(0.01) GRANULARITY 4,
	INDEX idx_cdr_legs_device device_number TYPE bloom_filter(0.01) GRANULARITY 4,
	INDEX idx_cdr_legs_user user_id TYPE bloom_filter(0.01) GRANULARITY 4
) ENGINE = ReplacingMergeTree(version)
PARTITION BY call_month
ORDER BY (domain, call_started_at, node, call_id, leg_id)`, db, dt, dt, dt, dt, dt, dt, dt),

		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s.cdr_queue_attempts (
	call_month UInt32,
	call_started_at %s,
	id String,
	domain String,
	node String,
	call_id String,
	queue_name String,
	enqueued_at %s,
	dequeued_at %s,
	wait_seconds Int64,
	max_wait_seconds Int64,
	service_level_target_seconds Int64,
	result String,
	answered_leg_id String,
	answered_device_number String,
	answered_user_id UInt64,
	finished UInt8,
	finalized_at %s,
	created_at %s,
	updated_at %s,
	version UInt64,
	INDEX idx_cdr_queue_attempts_call_id call_id TYPE bloom_filter(0.01) GRANULARITY 4,
	INDEX idx_cdr_queue_attempts_queue queue_name TYPE bloom_filter(0.01) GRANULARITY 4
) ENGINE = ReplacingMergeTree(version)
PARTITION BY call_month
ORDER BY (domain, enqueued_at, call_month, id)`, db, dt, dt, dt, dt, dt, dt),

		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s.flow_run_steps (
	call_month UInt32,
	call_started_at %s,
	id String,
	run_id String,
	domain String,
	node String,
	call_id String,
	seq Int32,
	flow_id String,
	flow_version Int32,
	node_id String,
	title String,
	runnable String,
	arguments String,
	result String,
	error String,
	started_at %s,
	ended_at %s,
	version UInt64,
	INDEX idx_flow_run_steps_call_id call_id TYPE bloom_filter(0.01) GRANULARITY 4,
	INDEX idx_flow_run_steps_run_id run_id TYPE bloom_filter(0.01) GRANULARITY 4
) ENGINE = ReplacingMergeTree(version)
PARTITION BY call_month
ORDER BY (domain, call_started_at, call_month, node, call_id, run_id, seq, id)`, db, dt, dt, dt),

		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s.cdr_call_annotations (
	call_month UInt32,
	domain String,
	node String,
	call_id String,
	user_id UInt64,
	queue_name String,
	code String,
	label String,
	note String,
	created_at %s,
	updated_at %s,
	version UInt64,
	INDEX idx_cdr_call_annotations_code code TYPE bloom_filter(0.01) GRANULARITY 4
 ) ENGINE = ReplacingMergeTree(version)
PARTITION BY call_month
ORDER BY (domain, node, call_id)`, db, dt, dt),

		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s.report_bucket_rollups (
	bucket_month UInt32,
	domain String,
	kind String,
	bucket_start %s,
	version UInt64,
	payload String,
	updated_at %s
) ENGINE = ReplacingMergeTree(version)
PARTITION BY bucket_month
ORDER BY (domain, kind, bucket_start)`, db, dt, dt),
	}
}

func quoteIdentifier(value string) string {
	return `"` + strings.ReplaceAll(value, `"`, `""`) + `"`
}

func qualifiedTable(database, table string) string {
	return quoteIdentifier(database) + "." + quoteIdentifier(table)
}

func checkTimezone(timezone string) (*time.Location, error) {
	if timezone == "" {
		timezone = "Asia/Shanghai"
	}
	return time.LoadLocation(timezone)
}
