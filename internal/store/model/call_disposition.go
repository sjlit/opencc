package model

import "time"

// CallDisposition is the wrap-up outcome an agent filed for one call. Code and
// Label are snapshots so history stays readable after the code is renamed or
// deleted.
type CallDisposition struct {
	ID        uint64    `gorm:"column:id;primaryKey"`
	Domain    string    `gorm:"column:domain;size:64;not null;uniqueIndex:uk_call_dispositions_call,priority:1;index:idx_call_dispositions_domain_created,priority:1"`
	Node      string    `gorm:"column:node;size:64;not null;uniqueIndex:uk_call_dispositions_call,priority:2"`
	CallID    string    `gorm:"column:call_id;size:64;not null;uniqueIndex:uk_call_dispositions_call,priority:3;index:idx_call_dispositions_domain_code,priority:2"`
	UserID    uint64    `gorm:"column:user_id;not null"`
	QueueName string    `gorm:"column:queue_name;size:64;not null;default:''"`
	Code      string    `gorm:"column:code;size:64;not null;default:'';index:idx_call_dispositions_domain_code,priority:1"`
	Label     string    `gorm:"column:label;size:128;not null;default:''"`
	Note      string    `gorm:"column:note;type:text"`
	CreatedAt time.Time `gorm:"column:created_at;precision:6;not null;index:idx_call_dispositions_domain_created,priority:2"`
	UpdatedAt time.Time `gorm:"column:updated_at;precision:6;not null"`
	DomainRef *Domain   `gorm:"foreignKey:Domain;references:Name;constraint:fk_call_dispositions_domain,OnUpdate:CASCADE,OnDelete:RESTRICT"`
}

func (CallDisposition) TableName() string { return "call_dispositions" }
