package model

import "time"

// CDRQueueAttempt is one queue wait. A call can enter the same or different
// queues multiple times; each entry has its own row and lifecycle.
type CDRQueueAttempt struct {
	ID                  string    `gorm:"column:id;size:36;primaryKey"`
	Domain              string    `gorm:"column:domain;size:64;not null;index:idx_cdr_queue_attempts_domain_queue_enqueue,priority:1;index:idx_cdr_queue_attempts_domain_result,priority:1"`
	Node                string    `gorm:"column:node;size:64;not null;index:idx_cdr_queue_attempts_node_call,priority:1"`
	CallUUID            string    `gorm:"column:call_uuid;size:64;not null;index:idx_cdr_queue_attempts_node_call,priority:2;index:idx_cdr_queue_attempts_call_uuid"`
	Queue               string    `gorm:"column:queue;size:64;not null;index:idx_cdr_queue_attempts_domain_queue_enqueue,priority:2"`
	EnqueueEpoch        int64     `gorm:"column:enqueue_epoch;not null;index:idx_cdr_queue_attempts_domain_queue_enqueue,priority:3"`
	DequeueEpoch        int64     `gorm:"column:dequeue_epoch;not null"`
	WaitSeconds         int64     `gorm:"column:wait_seconds;not null"`
	MaxWaitSeconds      int64     `gorm:"column:max_wait_seconds;not null"`
	ServiceLevelSeconds int64     `gorm:"column:service_level_seconds;not null"`
	Result              string    `gorm:"column:result;size:32;not null;index:idx_cdr_queue_attempts_domain_result"`
	AnsweredLegUUID     *string   `gorm:"column:answered_leg_uuid;size:64;index:idx_cdr_queue_attempts_answered_leg"`
	Final               bool      `gorm:"column:final;not null;index:idx_cdr_queue_attempts_final"`
	CreatedAt           time.Time `gorm:"column:created_at;not null"`
	UpdatedAt           time.Time `gorm:"column:updated_at;not null"`
}

func (CDRQueueAttempt) TableName() string { return "cdr_queue_attempts" }
