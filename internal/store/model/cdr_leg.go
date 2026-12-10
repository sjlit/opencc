package model

import "time"

// CDRLeg is the persisted snapshot of one call leg.
type CDRLeg struct {
	ID             uint64    `gorm:"column:id;primaryKey"`
	Node           string    `gorm:"column:node;size:64;not null;uniqueIndex:uk_cdr_legs_node_leg_uuid,priority:1"`
	CallUUID       string    `gorm:"column:call_uuid;size:64;not null;index:idx_cdr_legs_call_uuid"`
	LegUUID        string    `gorm:"column:leg_uuid;size:64;not null;uniqueIndex:uk_cdr_legs_node_leg_uuid,priority:2"`
	Domain         string    `gorm:"column:domain;size:64;not null;index:idx_cdr_legs_domain_call,priority:1;index:idx_cdr_legs_domain_role_device,priority:1"`
	Device         string    `gorm:"column:device;size:128;not null;index:idx_cdr_legs_domain_role_device,priority:3"`
	Role           string    `gorm:"column:role;size:32;not null;default:'';index:idx_cdr_legs_domain_role_device,priority:2"`
	Trunk          string    `gorm:"column:trunk;size:64;not null;default:''"`
	Gateway        string    `gorm:"column:gateway;size:64;not null;default:''"`
	Direction      string    `gorm:"column:direction;size:32;not null"`
	Status         string    `gorm:"column:status;size:32;not null"`
	QueueAttemptID *string   `gorm:"column:queue_attempt_id;size:36;index:idx_cdr_legs_queue_attempt"`
	Queue          string    `gorm:"column:queue;size:64;not null;default:''"`
	RecordingID    *string   `gorm:"column:recording_id;size:64;index:idx_cdr_legs_recording"`
	Primary        bool      `gorm:"column:primary;not null;default:false"`
	StartEpoch     int64     `gorm:"column:start_epoch;not null"`
	AnswerEpoch    int64     `gorm:"column:answer_epoch;not null"`
	BridgedEpoch   int64     `gorm:"column:bridged_epoch;not null;default:0"`
	HangupEpoch    int64     `gorm:"column:hangup_epoch;not null"`
	BillSeconds    int64     `gorm:"column:bill_seconds;not null;default:0"`
	HangupCause    string    `gorm:"column:hangup_cause;size:64;not null"`
	CreatedAt      time.Time `gorm:"column:created_at;not null"`
	UpdatedAt      time.Time `gorm:"column:updated_at;not null"`
}

func (CDRLeg) TableName() string { return "cdr_legs" }
