package model

import "time"

// CDRCall is the persisted snapshot of one call.
type CDRCall struct {
	ID                      uint64    `gorm:"column:id;primaryKey"`
	Node                    string    `gorm:"column:node;size:64;not null;uniqueIndex:uk_cdr_calls_node_call_id,priority:1;index:idx_cdr_calls_domain_node_start,priority:2"`
	CallID                  string    `gorm:"column:call_id;size:64;not null;uniqueIndex:uk_cdr_calls_node_call_id,priority:2"`
	Domain                  string    `gorm:"column:domain;size:64;not null;index:idx_cdr_calls_domain_start,priority:1;index:idx_cdr_calls_domain_node_start,priority:1"`
	Direction               string    `gorm:"column:direction;size:32;not null"`
	Caller                  string    `gorm:"column:caller;size:64;not null;index:idx_cdr_calls_caller"`
	Callee                  string    `gorm:"column:callee;size:64;not null;index:idx_cdr_calls_callee"`
	CallerDeviceNumber      string    `gorm:"column:caller_device_number;size:64;not null;default:'';index:idx_cdr_calls_caller_device"`
	LastAgentUserID         uint64    `gorm:"column:last_agent_user_id;not null;default:0;index:idx_cdr_calls_last_agent_user"`
	LastAgentUsername       string    `gorm:"column:last_agent_username;size:64;not null;default:''"`
	LastAgentDeviceNumber   string    `gorm:"column:last_agent_device_number;size:64;not null;default:'';index:idx_cdr_calls_last_agent_device"`
	LastQueueName           string    `gorm:"column:last_queue_name;size:64;not null;default:''"`
	State                   string    `gorm:"column:state;size:32;not null;index:idx_cdr_calls_state"`
	EndReason               string    `gorm:"column:end_reason;size:32;not null;default:''"`
	StartedEpoch            int64     `gorm:"column:started_epoch;not null;index:idx_cdr_calls_domain_start,priority:2;index:idx_cdr_calls_domain_node_start,priority:3"`
	AnsweredEpoch           int64     `gorm:"column:answered_epoch;not null"`
	FirstAgentAnsweredEpoch int64     `gorm:"column:first_agent_answered_epoch;not null;default:0"`
	HangupEpoch             int64     `gorm:"column:hangup_epoch;not null"`
	BillSeconds             int64     `gorm:"column:bill_seconds;not null"`
	AgentTalkSeconds        int64     `gorm:"column:agent_talk_seconds;not null;default:0"`
	QueueWaitSeconds        int64     `gorm:"column:queue_wait_seconds;not null;default:0"`
	TransferCount           int       `gorm:"column:transfer_count;not null;default:0"`
	HangupCause             string    `gorm:"column:hangup_cause;size:64;not null"`
	CreatedAt               time.Time `gorm:"column:created_at;not null"`
	UpdatedAt               time.Time `gorm:"column:updated_at;not null"`
}

func (CDRCall) TableName() string { return "cdr_calls" }
