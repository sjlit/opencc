package model

import "time"

// CDRFlow is one flow node execution. ExecID is nullable because older
// writers did not know it; NULL rows do not collide in the unique index.
type CDRFlow struct {
	ID         uint64    `gorm:"column:id;primaryKey"`
	Domain     string    `gorm:"column:domain;size:64;not null;index:idx_cdr_flows_domain_call_start,priority:1"`
	FSNode     string    `gorm:"column:fs_node;size:64;not null;uniqueIndex:uk_cdr_flows_node_exec,priority:1"`
	CallUUID   string    `gorm:"column:call_uuid;size:64;not null;index:idx_cdr_flows_call_uuid;index:idx_cdr_flows_domain_call_start,priority:2"`
	ExecID     *string   `gorm:"column:exec_id;size:64;uniqueIndex:uk_cdr_flows_node_exec,priority:2"`
	NodeID     string    `gorm:"column:node_id;size:64;not null"`
	Name       string    `gorm:"column:name;size:128;not null"`
	Type       string    `gorm:"column:type;size:64;not null"`
	Arguments  string    `gorm:"column:arguments;not null"`
	Result     string    `gorm:"column:result;size:64;not null"`
	Error      string    `gorm:"column:error;size:512;not null"`
	StartEpoch int64     `gorm:"column:start_epoch;not null;index:idx_cdr_flows_domain_call_start,priority:3"`
	EndEpoch   int64     `gorm:"column:end_epoch;not null"`
	CreatedAt  time.Time `gorm:"column:created_at;not null"`
}

func (CDRFlow) TableName() string { return "cdr_flows" }
