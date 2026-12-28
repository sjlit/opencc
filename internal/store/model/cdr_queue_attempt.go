package model

import "time"

// CDRQueueAttempt is one queue wait. A call can enter the same or different
// queues multiple times; each entry has its own row and lifecycle.
type CDRQueueAttempt struct {
	ID                        string     `gorm:"column:id;size:36;primaryKey"`
	CallMonth                 int        `gorm:"column:call_month;primaryKey;autoIncrement:false"`
	Domain                    string     `gorm:"column:domain;size:64;not null;index:idx_cdr_queue_attempts_domain_queue_enqueued,priority:1;index:idx_cdr_queue_attempts_domain_result,priority:1;index:idx_cdr_queue_attempts_domain_enqueued,priority:1"`
	Node                      string     `gorm:"column:node;size:64;not null;index:idx_cdr_queue_attempts_node_call,priority:1"`
	CallID                    string     `gorm:"column:call_id;size:64;not null;index:idx_cdr_queue_attempts_node_call,priority:2;index:idx_cdr_queue_attempts_call_id"`
	QueueName                 string     `gorm:"column:queue_name;size:64;not null;index:idx_cdr_queue_attempts_domain_queue_enqueued,priority:2"`
	EnqueuedAt                time.Time  `gorm:"column:enqueued_at;precision:6;not null;index:idx_cdr_queue_attempts_domain_queue_enqueued,priority:3;index:idx_cdr_queue_attempts_domain_enqueued,priority:2"`
	DequeuedAt                *time.Time `gorm:"column:dequeued_at;precision:6"`
	WaitSeconds               int64      `gorm:"column:wait_seconds;not null;default:0"`
	MaxWaitSeconds            int64      `gorm:"column:max_wait_seconds;not null"`
	ServiceLevelTargetSeconds int64      `gorm:"column:service_level_target_seconds;not null"`
	Result                    string     `gorm:"column:result;size:32;not null;index:idx_cdr_queue_attempts_domain_result"`
	AnsweredLegID             *string    `gorm:"column:answered_leg_id;size:64;index:idx_cdr_queue_attempts_answered_leg"`
	AnsweredDeviceNumber      string     `gorm:"column:answered_device_number;size:64;not null;default:''"`
	AnsweredUserID            uint64     `gorm:"column:answered_user_id;not null;default:0;index:idx_cdr_queue_attempts_answered_user"`
	Finished                  bool       `gorm:"column:finished;not null;index:idx_cdr_queue_attempts_finished"`
	FinalizedAt               *time.Time `gorm:"column:finalized_at;precision:6;index:idx_cdr_queue_attempts_finalized"`
	CreatedAt                 time.Time  `gorm:"column:created_at;precision:6;not null"`
	UpdatedAt                 time.Time  `gorm:"column:updated_at;precision:6;not null"`
}

func (CDRQueueAttempt) TableName() string { return "cdr_queue_attempts" }
