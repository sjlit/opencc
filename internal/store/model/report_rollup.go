package model

import "time"

// ReportCallRollup is the hourly call-volume aggregate for one domain and
// direction bucket. All bucket boundaries are system-time-zone hours.
type ReportCallRollup struct {
	ID                       uint64    `gorm:"column:id;primaryKey"`
	Domain                   string    `gorm:"column:domain;size:64;not null;uniqueIndex:uk_report_call_rollup_bucket,priority:1;index:idx_report_call_rollup_domain_bucket,priority:2"`
	BucketStart              time.Time `gorm:"column:bucket_start;precision:6;not null;uniqueIndex:uk_report_call_rollup_bucket,priority:2;index:idx_report_call_rollup_domain_bucket,priority:1"`
	Direction                string    `gorm:"column:direction;size:32;not null;default:'';uniqueIndex:uk_report_call_rollup_bucket,priority:3"`
	Total                    int64     `gorm:"column:total;not null;default:0"`
	SystemAnswered           int64     `gorm:"column:system_answered;not null;default:0"`
	Answered                 int64     `gorm:"column:answered;not null;default:0"`
	Unanswered               int64     `gorm:"column:unanswered;not null;default:0"`
	BillSeconds              int64     `gorm:"column:bill_seconds;not null;default:0"`
	AgentTalkSeconds         int64     `gorm:"column:agent_talk_seconds;not null;default:0"`
	AnsweredBillSeconds      int64     `gorm:"column:answered_bill_seconds;not null;default:0"`
	AnsweredAgentTalkSeconds int64     `gorm:"column:answered_agent_talk_seconds;not null;default:0"`
	UpdatedAt                time.Time `gorm:"column:updated_at;precision:6;not null"`
}

func (ReportCallRollup) TableName() string { return "report_call_rollups" }

// ReportQueueRollup is the hourly queue-attempt aggregate per queue/result.
type ReportQueueRollup struct {
	ID                     uint64    `gorm:"column:id;primaryKey"`
	Domain                 string    `gorm:"column:domain;size:64;not null;uniqueIndex:uk_report_queue_rollup_bucket,priority:1;index:idx_report_queue_rollup_domain_bucket,priority:2"`
	BucketStart            time.Time `gorm:"column:bucket_start;precision:6;not null;uniqueIndex:uk_report_queue_rollup_bucket,priority:2;index:idx_report_queue_rollup_domain_bucket,priority:1"`
	QueueName              string    `gorm:"column:queue_name;size:64;not null;default:'';uniqueIndex:uk_report_queue_rollup_bucket,priority:3"`
	Result                 string    `gorm:"column:result;size:32;not null;default:'';uniqueIndex:uk_report_queue_rollup_bucket,priority:4"`
	Count                  int64     `gorm:"column:count;not null;default:0"`
	Finished               int64     `gorm:"column:finished;not null;default:0"`
	WaitSumSeconds         int64     `gorm:"column:wait_sum_seconds;not null;default:0"`
	WaitCount              int64     `gorm:"column:wait_count;not null;default:0"`
	AnsweredWaitSumSeconds int64     `gorm:"column:answered_wait_sum_seconds;not null;default:0"`
	AnsweredCount          int64     `gorm:"column:answered_count;not null;default:0"`
	AnsweredWithinTarget   int64     `gorm:"column:answered_within_target;not null;default:0"`
	MaxWaitSeconds         int64     `gorm:"column:max_wait_seconds;not null;default:0"`
	UpdatedAt              time.Time `gorm:"column:updated_at;precision:6;not null"`
}

func (ReportQueueRollup) TableName() string { return "report_queue_rollups" }

// ReportAgentStateRollup is the hourly state-duration aggregate per agent.
type ReportAgentStateRollup struct {
	ID             uint64    `gorm:"column:id;primaryKey"`
	Domain         string    `gorm:"column:domain;size:64;not null;uniqueIndex:uk_report_agent_state_rollup_bucket,priority:1;index:idx_report_agent_state_rollup_domain_bucket,priority:2"`
	BucketStart    time.Time `gorm:"column:bucket_start;precision:6;not null;uniqueIndex:uk_report_agent_state_rollup_bucket,priority:2;index:idx_report_agent_state_rollup_domain_bucket,priority:1"`
	UserID         uint64    `gorm:"column:user_id;not null;uniqueIndex:uk_report_agent_state_rollup_bucket,priority:3"`
	State          string    `gorm:"column:state;size:32;not null;uniqueIndex:uk_report_agent_state_rollup_bucket,priority:4"`
	PauseReason    string    `gorm:"column:pause_reason;size:128;not null;default:'';uniqueIndex:uk_report_agent_state_rollup_bucket,priority:5"`
	DurationMillis int64     `gorm:"column:duration_millis;not null;default:0"`
	UpdatedAt      time.Time `gorm:"column:updated_at;precision:6;not null"`
}

func (ReportAgentStateRollup) TableName() string { return "report_agent_state_rollups" }

// ReportAgentActivityRollup is the hourly queue/agent activity aggregate.
type ReportAgentActivityRollup struct {
	ID            uint64    `gorm:"column:id;primaryKey"`
	Domain        string    `gorm:"column:domain;size:64;not null;uniqueIndex:uk_report_agent_activity_rollup_bucket,priority:1;index:idx_report_agent_activity_rollup_domain_bucket,priority:2"`
	BucketStart   time.Time `gorm:"column:bucket_start;precision:6;not null;uniqueIndex:uk_report_agent_activity_rollup_bucket,priority:2;index:idx_report_agent_activity_rollup_domain_bucket,priority:1"`
	UserID        uint64    `gorm:"column:user_id;not null;uniqueIndex:uk_report_agent_activity_rollup_bucket,priority:3"`
	Offered       int64     `gorm:"column:offered;not null;default:0"`
	Answered      int64     `gorm:"column:answered;not null;default:0"`
	AnsweredCalls int64     `gorm:"column:answered_calls;not null;default:0"`
	TalkSeconds   int64     `gorm:"column:talk_seconds;not null;default:0"`
	UpdatedAt     time.Time `gorm:"column:updated_at;precision:6;not null"`
}

func (ReportAgentActivityRollup) TableName() string { return "report_agent_activity_rollups" }
