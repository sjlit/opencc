package model

import "time"

// CDRCall is the immutable terminal fact of one call. Event timestamps are
// stored with microsecond precision in the process system time zone.
// CallMonth is the local-calendar YYYYMM of StartedAt and is part of the
// primary key so both SQL monthly partitions and ClickHouse share one
// retention/completion key.
type CDRCall struct {
	CallMonth             int        `gorm:"column:call_month;primaryKey;autoIncrement:false"`
	Node                  string     `gorm:"column:node;size:64;not null;primaryKey;index:idx_cdr_calls_domain_node_start,priority:2"`
	CallID                string     `gorm:"column:call_id;size:64;not null;primaryKey"`
	Domain                string     `gorm:"column:domain;size:64;not null;index:idx_cdr_calls_domain_start,priority:1;index:idx_cdr_calls_domain_node_start,priority:1"`
	Direction             string     `gorm:"column:direction;size:32;not null"`
	Caller                string     `gorm:"column:caller;size:64;not null;index:idx_cdr_calls_caller"`
	Callee                string     `gorm:"column:callee;size:64;not null;index:idx_cdr_calls_callee"`
	CallerDeviceNumber    string     `gorm:"column:caller_device_number;size:64;not null;default:'';index:idx_cdr_calls_caller_device"`
	LastAgentUserID       uint64     `gorm:"column:last_agent_user_id;not null;default:0;index:idx_cdr_calls_last_agent_user"`
	LastAgentUsername     string     `gorm:"column:last_agent_username;size:64;not null;default:''"`
	LastAgentDeviceNumber string     `gorm:"column:last_agent_device_number;size:64;not null;default:'';index:idx_cdr_calls_last_agent_device"`
	State                 string     `gorm:"column:state;size:32;not null;index:idx_cdr_calls_state"`
	EndReason             string     `gorm:"column:end_reason;size:32;not null;default:''"`
	StartedAt             time.Time  `gorm:"column:started_at;precision:6;not null;index:idx_cdr_calls_domain_start,priority:2;index:idx_cdr_calls_domain_node_start,priority:3"`
	AnsweredAt            *time.Time `gorm:"column:answered_at;precision:6"`
	FirstAgentAnsweredAt  *time.Time `gorm:"column:first_agent_answered_at;precision:6"`
	HangupAt              *time.Time `gorm:"column:hangup_at;precision:6"`
	FinalizedAt           *time.Time `gorm:"column:finalized_at;precision:6;index:idx_cdr_calls_finalized"`
	BillSeconds           int64      `gorm:"column:bill_seconds;not null;default:0"`
	AgentTalkSeconds      int64      `gorm:"column:agent_talk_seconds;not null;default:0"`
	TransferCount         int        `gorm:"column:transfer_count;not null;default:0"`
	HangupCause           string     `gorm:"column:hangup_cause;size:64;not null"`
	CreatedAt             time.Time  `gorm:"column:created_at;precision:6;not null"`
	UpdatedAt             time.Time  `gorm:"column:updated_at;precision:6;not null"`
}

func (CDRCall) TableName() string { return "cdr_calls" }
