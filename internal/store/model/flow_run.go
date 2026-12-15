package model

import "time"

// FlowRun is one persisted flow execution instance.
type FlowRun struct {
	ID          string     `gorm:"column:id;primaryKey;size:36"`
	Domain      string     `gorm:"column:domain;size:64;not null;index:idx_flow_runs_domain_started,priority:1"`
	Node        string     `gorm:"column:node;size:64;not null;index:idx_flow_runs_call,priority:1"`
	CallID      string     `gorm:"column:call_id;size:64;not null;index:idx_flow_runs_call,priority:2"`
	LegID       string     `gorm:"column:leg_id;size:64;not null"`
	FlowID      string     `gorm:"column:flow_id;size:64;not null;index:idx_flow_runs_domain_flow,priority:2"`
	FlowVersion int        `gorm:"column:flow_version;not null"`
	Status      string     `gorm:"column:status;size:32;not null;index:idx_flow_runs_status"`
	CurrentNode string     `gorm:"column:current_node;size:64;not null"`
	WaitKind    string     `gorm:"column:wait_kind;size:32;not null;default:''"`
	WaitData    string     `gorm:"column:wait_data;type:text;not null"`
	DeadlineAt  *time.Time `gorm:"column:deadline_at"`
	Variables   string     `gorm:"column:variables;type:text;not null"`
	Frames      string     `gorm:"column:frames;type:text"`
	EndReason   string     `gorm:"column:end_reason;size:64;not null;default:''"`
	DurationMs  int64      `gorm:"column:duration_ms;not null;default:0"`
	StartedAt   time.Time  `gorm:"column:started_at;not null;index:idx_flow_runs_domain_started,priority:2"`
	UpdatedAt   time.Time  `gorm:"column:updated_at;not null"`
	EndedAt     *time.Time `gorm:"column:ended_at;index:idx_flow_runs_ended_at"`
}

func (FlowRun) TableName() string { return "flow_runs" }
