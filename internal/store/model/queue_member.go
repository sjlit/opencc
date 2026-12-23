package model

import "time"

// QueueMember binds one user to a queue.
type QueueMember struct {
	ID        uint64    `gorm:"column:id;primaryKey"`
	Domain    string    `gorm:"column:domain;size:64;not null;uniqueIndex:uk_queue_members_domain_queue_user,priority:1"`
	QueueID   uint64    `gorm:"column:queue_id;not null;uniqueIndex:uk_queue_members_queue_user,priority:1;uniqueIndex:uk_queue_members_domain_queue_user,priority:2"`
	UserID    uint64    `gorm:"column:user_id;not null;uniqueIndex:uk_queue_members_queue_user,priority:2;index:idx_queue_members_user;uniqueIndex:uk_queue_members_domain_queue_user,priority:3"`
	Penalty   int       `gorm:"column:penalty;not null"`
	Enabled   bool      `gorm:"column:enabled;not null"`
	CreatedAt time.Time `gorm:"column:created_at;not null"`
	UpdatedAt time.Time `gorm:"column:updated_at;not null"`
	QueueRef  *Queue    `gorm:"foreignKey:Domain,QueueID;references:Domain,ID;constraint:fk_queue_members_queue,OnUpdate:CASCADE,OnDelete:CASCADE"`
	UserRef   *User     `gorm:"foreignKey:Domain,UserID;references:Domain,ID;constraint:fk_queue_members_user,OnUpdate:CASCADE,OnDelete:CASCADE"`
}

func (QueueMember) TableName() string { return "queue_members" }
