package model

import "time"

// CDRCallCheckpoint is the short-lived control-plane checkpoint of an active
// call. It is never part of CDR history; it lets startup recover a call that
// was interrupted before its final fact reached the durable spool.
type CDRCallCheckpoint struct {
	Node      string    `gorm:"column:node;size:64;not null;primaryKey"`
	CallID    string    `gorm:"column:call_id;size:64;not null;primaryKey"`
	Domain    string    `gorm:"column:domain;size:64;not null;index:idx_cdr_call_checkpoints_updated"`
	CallMonth int       `gorm:"column:call_month;not null;default:0"`
	StartedAt time.Time `gorm:"column:started_at;precision:6;not null"`
	Snapshot  string    `gorm:"column:snapshot;type:text;not null"`
	UpdatedAt time.Time `gorm:"column:updated_at;precision:6;not null;index:idx_cdr_call_checkpoints_updated,priority:2"`
}

func (CDRCallCheckpoint) TableName() string { return "cdr_call_checkpoints" }

// CDRQueueAttemptCheckpoint is the short-lived active state of one queue wait.
type CDRQueueAttemptCheckpoint struct {
	ID         string    `gorm:"column:id;size:36;not null;primaryKey"`
	Domain     string    `gorm:"column:domain;size:64;not null"`
	Node       string    `gorm:"column:node;size:64;not null;index:idx_cdr_queue_checkpoints_node"`
	CallID     string    `gorm:"column:call_id;size:64;not null"`
	QueueName  string    `gorm:"column:queue_name;size:64;not null"`
	CallMonth  int       `gorm:"column:call_month;not null;default:0"`
	EnqueuedAt time.Time `gorm:"column:enqueued_at;precision:6;not null"`
	Snapshot   string    `gorm:"column:snapshot;type:text;not null"`
	UpdatedAt  time.Time `gorm:"column:updated_at;precision:6;not null;index:idx_cdr_queue_checkpoints_updated"`
}

func (CDRQueueAttemptCheckpoint) TableName() string { return "cdr_queue_attempt_checkpoints" }
