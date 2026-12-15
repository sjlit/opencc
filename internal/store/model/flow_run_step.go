package model

import "time"

// FlowRunStep is one node execution inside a FlowRun.
type FlowRunStep struct {
	ID        string    `gorm:"column:id;primaryKey;size:36"`
	RunID     string    `gorm:"column:run_id;size:36;not null;index:idx_flow_run_steps_run_seq,priority:1"`
	Seq       int       `gorm:"column:seq;not null;index:idx_flow_run_steps_run_seq,priority:2"`
	NodeID    string    `gorm:"column:node_id;size:64;not null"`
	Title     string    `gorm:"column:title;size:128;not null"`
	Runnable  string    `gorm:"column:runnable;size:64;not null"`
	Arguments string    `gorm:"column:arguments;type:text;not null"`
	Result    string    `gorm:"column:result;size:128;not null"`
	Error     string    `gorm:"column:error;size:512;not null"`
	StartedAt time.Time `gorm:"column:started_at;not null"`
	EndedAt   time.Time `gorm:"column:ended_at;not null"`
}

func (FlowRunStep) TableName() string { return "flow_run_steps" }
