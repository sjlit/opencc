package model

import "time"

// FlowRunStep is one immutable node execution inside a FlowRun. It is the
// single source of truth for flow step facts used by both flow-run and CDR
// queries.
type FlowRunStep struct {
	ID          string    `gorm:"column:id;primaryKey;size:36"`
	CallMonth   int       `gorm:"column:call_month;primaryKey;autoIncrement:false"`
	RunID       string    `gorm:"column:run_id;size:36;not null;index:idx_flow_run_steps_run_seq,priority:1"`
	Domain      string    `gorm:"column:domain;size:64;not null;default:'';index:idx_flow_run_steps_domain_call,priority:1"`
	Node        string    `gorm:"column:node;size:64;not null;default:'';index:idx_flow_run_steps_node_call,priority:1"`
	CallID      string    `gorm:"column:call_id;size:64;not null;default:'';index:idx_flow_run_steps_domain_call,priority:2;index:idx_flow_run_steps_node_call,priority:2"`
	Seq         int       `gorm:"column:seq;not null;index:idx_flow_run_steps_run_seq,priority:2"`
	FlowID      string    `gorm:"column:flow_id;size:64;not null;default:''"`
	FlowVersion int       `gorm:"column:flow_version;not null;default:0"`
	NodeID      string    `gorm:"column:node_id;size:64;not null"`
	Title       string    `gorm:"column:title;size:128;not null"`
	Runnable    string    `gorm:"column:runnable;size:64;not null"`
	Arguments   string    `gorm:"column:arguments;type:text;not null"`
	Result      string    `gorm:"column:result;size:128;not null"`
	Error       string    `gorm:"column:error;size:512;not null"`
	StartedAt   time.Time `gorm:"column:started_at;precision:6;not null;index:idx_flow_run_steps_domain_call,priority:3;index:idx_flow_run_steps_node_call,priority:3"`
	EndedAt     time.Time `gorm:"column:ended_at;precision:6;not null"`
}

func (FlowRunStep) TableName() string { return "flow_run_steps" }
