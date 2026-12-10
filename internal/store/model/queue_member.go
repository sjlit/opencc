package model

import "time"

// QueueMember binds one user to a queue.
type QueueMember struct {
	ID        uint64    `gorm:"column:id;primaryKey"`
	QueueID   uint64    `gorm:"column:queue_id;not null;uniqueIndex:uk_queue_members_queue_user,priority:1"`
	UserID    uint64    `gorm:"column:user_id;not null;uniqueIndex:uk_queue_members_queue_user,priority:2;index:idx_queue_members_user"`
	Penalty   int       `gorm:"column:penalty;not null"`
	Enabled   bool      `gorm:"column:enabled;not null"`
	CreatedAt time.Time `gorm:"column:created_at;not null"`
	UpdatedAt time.Time `gorm:"column:updated_at;not null"`
}

func (QueueMember) TableName() string { return "queue_members" }
