package model

import "time"

// CDRFlow is one flow node execution. ExecID is nullable because older
// writers did not know it; NULL rows do not collide in the unique index.
type CDRFlow struct {
	ID           uint64    `gorm:"column:id;primaryKey"`
	Domain       string    `gorm:"column:domain;size:64;not null;index:idx_cdr_flows_domain_call_start,priority:1;index:idx_cdr_flows_domain_flow_started,priority:1"`
	Node         string    `gorm:"column:node;size:64;not null;uniqueIndex:uk_cdr_flows_node_exec,priority:1"`
	CallID       string    `gorm:"column:call_id;size:64;not null;index:idx_cdr_flows_call_id;index:idx_cdr_flows_domain_call_start,priority:2"`
	RunID        string    `gorm:"column:run_id;size:36;not null;default:'';index:idx_cdr_flows_run_id"`
	ExecID       *string   `gorm:"column:exec_id;size:64;uniqueIndex:uk_cdr_flows_node_exec,priority:2"`
	FlowID       string    `gorm:"column:flow_id;size:64;not null;default:'';index:idx_cdr_flows_domain_flow_started,priority:2"`
	FlowVersion  int       `gorm:"column:flow_version;not null;default:0"`
	FlowNodeID   string    `gorm:"column:flow_node_id;size:64;not null"`
	Title        string    `gorm:"column:title;size:128;not null"`
	Runnable     string    `gorm:"column:runnable;size:64;not null"`
	Arguments    string    `gorm:"column:arguments;not null"`
	Result       string    `gorm:"column:result;size:64;not null"`
	Error        string    `gorm:"column:error;size:512;not null"`
	StartedEpoch int64     `gorm:"column:started_epoch;not null;index:idx_cdr_flows_domain_call_start,priority:3;index:idx_cdr_flows_domain_flow_started,priority:3"`
	EndedEpoch   int64     `gorm:"column:ended_epoch;not null"`
	CreatedAt    time.Time `gorm:"column:created_at;not null"`
}

func (CDRFlow) TableName() string { return "cdr_flows" }
