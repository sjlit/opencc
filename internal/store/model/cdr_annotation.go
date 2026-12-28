package model

import "time"

// CDRAnnotationOutbox carries primary-database disposition changes to a
// remote CDR archive (ClickHouse). SQL CDR deployments do not use it because
// the annotation filter can join call_dispositions in the same database.
type CDRAnnotationOutbox struct {
	Domain    string    `gorm:"column:domain;size:64;not null;primaryKey"`
	Node      string    `gorm:"column:node;size:64;not null;primaryKey"`
	CallID    string    `gorm:"column:call_id;size:64;not null;primaryKey"`
	Revision  uint64    `gorm:"column:revision;not null"`
	Payload   string    `gorm:"column:payload;type:text;not null"`
	UpdatedAt time.Time `gorm:"column:updated_at;precision:6;not null;index:idx_cdr_annotation_outbox_updated"`
}

func (CDRAnnotationOutbox) TableName() string { return "cdr_annotation_outbox" }
