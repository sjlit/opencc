package model

import "time"

// QueueMember binds one extension to a queue.
type QueueMember struct {
	ID        uint64    `gorm:"column:id;primaryKey"`
	QueueID   uint64    `gorm:"column:queue_id;not null;uniqueIndex:uk_queue_members_queue_extension,priority:1"`
	Extension string    `gorm:"column:extension;size:64;not null;uniqueIndex:uk_queue_members_queue_extension,priority:2;index:idx_queue_members_extension"`
	Penalty   int       `gorm:"column:penalty;not null"`
	Enabled   bool      `gorm:"column:enabled;not null"`
	CreatedAt time.Time `gorm:"column:created_at;not null"`
	UpdatedAt time.Time `gorm:"column:updated_at;not null"`
}

func (QueueMember) TableName() string { return "queue_members" }
