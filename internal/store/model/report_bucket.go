package model

import "time"

const (
	ReportKindCalls         = "calls"
	ReportKindQueues        = "queues"
	ReportKindAgentState    = "agent_state"
	ReportKindAgentActivity = "agent_activity"
)

// ReportBucket is the authoritative readiness record for one report kind's
// closed hourly bucket. Fact writers increment revision and mark the bucket
// dirty in the same transaction as the fact write. The rollup worker rebuilds
// the rollup rows and records built_revision.
type ReportBucket struct {
	Kind          string     `gorm:"column:kind;size:32;not null;primaryKey;index:idx_report_buckets_bucket,priority:2"`
	Domain        string     `gorm:"column:domain;size:64;not null;primaryKey;index:idx_report_buckets_bucket,priority:3"`
	BucketStart   time.Time  `gorm:"column:bucket_start;precision:6;not null;primaryKey;index:idx_report_buckets_bucket,priority:1"`
	Status        string     `gorm:"column:status;size:16;not null;index:idx_report_buckets_claim,priority:1"`
	Revision      uint64     `gorm:"column:revision;not null;default:0"`
	BuiltRevision uint64     `gorm:"column:built_revision;not null;default:0"`
	AttemptCount  int        `gorm:"column:attempt_count;not null;default:0"`
	NextAttemptAt *time.Time `gorm:"column:next_attempt_at;precision:6;index:idx_report_buckets_claim,priority:2"`
	ClaimedBy     string     `gorm:"column:claimed_by;size:64;not null;default:''"`
	ClaimedAt     *time.Time `gorm:"column:claimed_at;precision:6;index:idx_report_buckets_claim,priority:3"`
	BuiltAt       *time.Time `gorm:"column:built_at;precision:6"`
	LastError     string     `gorm:"column:last_error;size:512;not null;default:''"`
	UpdatedAt     time.Time  `gorm:"column:updated_at;precision:6;not null"`
}

func (ReportBucket) TableName() string { return "report_buckets" }

// ReportWatermark is the per-domain, per-kind contiguous publication state.
// DataUntil is exclusive: all closed buckets in [StartAt, DataUntil) are ready.
type ReportWatermark struct {
	Kind         string    `gorm:"column:kind;size:32;not null;primaryKey"`
	Domain       string    `gorm:"column:domain;size:64;not null;primaryKey"`
	StartAt      time.Time `gorm:"column:start_at;precision:6;not null"`
	DataUntil    time.Time `gorm:"column:data_until;precision:6;not null"`
	EnsuredUntil time.Time `gorm:"column:ensured_until;precision:6;not null"`
	UpdatedAt    time.Time `gorm:"column:updated_at;precision:6;not null"`
}

func (ReportWatermark) TableName() string { return "report_watermarks" }

// ReportAnsweredCall attributes one answered call to exactly one hourly bucket
// per (domain,user,call) so multi-bucket reports can sum distinct answered
// call counts without double counting.
type ReportAnsweredCall struct {
	Domain      string    `gorm:"column:domain;size:64;not null;primaryKey;index:idx_report_answered_calls_domain_call,priority:1"`
	UserID      uint64    `gorm:"column:user_id;not null;primaryKey"`
	CallID      string    `gorm:"column:call_id;size:64;not null;primaryKey;index:idx_report_answered_calls_domain_call,priority:2"`
	BucketStart time.Time `gorm:"column:bucket_start;precision:6;not null;index:idx_report_answered_calls_bucket"`
	UpdatedAt   time.Time `gorm:"column:updated_at;precision:6;not null"`
}

func (ReportAnsweredCall) TableName() string { return "report_answered_calls" }
