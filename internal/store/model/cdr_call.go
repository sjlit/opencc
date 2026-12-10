package model

import "time"

// CDRCall is the persisted snapshot of one call.
type CDRCall struct {
	ID                    uint64    `gorm:"column:id;primaryKey"`
	Node                  string    `gorm:"column:node;size:64;not null;uniqueIndex:uk_cdr_calls_node_call_uuid,priority:1;index:idx_cdr_calls_domain_node_start,priority:2"`
	CallUUID              string    `gorm:"column:call_uuid;size:64;not null;uniqueIndex:uk_cdr_calls_node_call_uuid,priority:2"`
	Domain                string    `gorm:"column:domain;size:64;not null;index:idx_cdr_calls_domain_start,priority:1;index:idx_cdr_calls_domain_node_start,priority:1"`
	Direction             string    `gorm:"column:direction;size:32;not null"`
	Caller                string    `gorm:"column:caller;size:64;not null;index:idx_cdr_calls_caller"`
	Callee                string    `gorm:"column:callee;size:64;not null;index:idx_cdr_calls_callee"`
	Device                string    `gorm:"column:device;size:128;not null;index:idx_cdr_calls_device"`
	LastAgent             string    `gorm:"column:last_agent;size:64;not null;default:'';index:idx_cdr_calls_last_agent"`
	LastQueue             string    `gorm:"column:last_queue;size:64;not null;default:''"`
	Status                string    `gorm:"column:status;size:32;not null;index:idx_cdr_calls_status"`
	EndReason             string    `gorm:"column:end_reason;size:32;not null;default:''"`
	StartEpoch            int64     `gorm:"column:start_epoch;not null;index:idx_cdr_calls_domain_start,priority:2;index:idx_cdr_calls_domain_node_start,priority:3"`
	AnswerEpoch           int64     `gorm:"column:answer_epoch;not null"`
	FirstAgentAnswerEpoch int64     `gorm:"column:first_agent_answer_epoch;not null;default:0"`
	HangupEpoch           int64     `gorm:"column:hangup_epoch;not null"`
	BillSeconds           int64     `gorm:"column:bill_seconds;not null"`
	AgentTalkSeconds      int64     `gorm:"column:agent_talk_seconds;not null;default:0"`
	QueueWaitSeconds      int64     `gorm:"column:queue_wait_seconds;not null;default:0"`
	TransferCount         int       `gorm:"column:transfer_count;not null;default:0"`
	HangupCause           string    `gorm:"column:hangup_cause;size:64;not null"`
	Interrupted           bool      `gorm:"column:interrupted;not null"`
	CreatedAt             time.Time `gorm:"column:created_at;not null"`
	UpdatedAt             time.Time `gorm:"column:updated_at;not null"`
}

func (CDRCall) TableName() string { return "cdr_calls" }
