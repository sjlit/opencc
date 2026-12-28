package model

import "time"

// CDRLeg is the immutable terminal fact of one call leg. CallMonth is the
// owning call's local-calendar month.
type CDRLeg struct {
	CallMonth      int        `gorm:"column:call_month;primaryKey;autoIncrement:false"`
	Node           string     `gorm:"column:node;size:64;not null;primaryKey;index:idx_cdr_legs_call_id,priority:1"`
	CallID         string     `gorm:"column:call_id;size:64;not null;index:idx_cdr_legs_call_id,priority:2"`
	LegID          string     `gorm:"column:leg_id;size:64;not null;primaryKey;index:idx_cdr_legs_domain_call,priority:2"`
	Domain         string     `gorm:"column:domain;size:64;not null;index:idx_cdr_legs_domain_call,priority:1;index:idx_cdr_legs_domain_role_device,priority:1"`
	DeviceNumber   string     `gorm:"column:device_number;size:64;not null;default:'';index:idx_cdr_legs_domain_role_device,priority:3"`
	UserID         uint64     `gorm:"column:user_id;not null;default:0;index:idx_cdr_legs_user"`
	LegRole        string     `gorm:"column:leg_role;size:32;not null;default:'';index:idx_cdr_legs_domain_role_device,priority:2"`
	TrunkName      string     `gorm:"column:trunk_name;size:64;not null;default:''"`
	GatewayName    string     `gorm:"column:gateway_name;size:64;not null;default:''"`
	Direction      string     `gorm:"column:direction;size:32;not null"`
	State          string     `gorm:"column:state;size:32;not null"`
	QueueAttemptID *string    `gorm:"column:queue_attempt_id;size:36;index:idx_cdr_legs_queue_attempt"`
	QueueName      string     `gorm:"column:queue_name;size:64;not null;default:''"`
	RecordingID    *string    `gorm:"column:recording_id;size:64;index:idx_cdr_legs_recording"`
	Primary        bool       `gorm:"column:is_primary;not null;default:false"`
	StartedAt      time.Time  `gorm:"column:started_at;precision:6;not null"`
	AnsweredAt     *time.Time `gorm:"column:answered_at;precision:6"`
	BridgedAt      *time.Time `gorm:"column:bridged_at;precision:6"`
	HangupAt       *time.Time `gorm:"column:hangup_at;precision:6"`
	BillSeconds    int64      `gorm:"column:bill_seconds;not null;default:0"`
	HangupCause    string     `gorm:"column:hangup_cause;size:64;not null"`
	CreatedAt      time.Time  `gorm:"column:created_at;precision:6;not null"`
	UpdatedAt      time.Time  `gorm:"column:updated_at;precision:6;not null"`
}

func (CDRLeg) TableName() string { return "cdr_legs" }
