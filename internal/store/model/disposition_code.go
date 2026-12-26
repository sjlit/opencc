package model

import "time"

// DispositionCode is one selectable call outcome for agent wrap-up. An empty
// QueueName makes the code available to every queue of the domain.
type DispositionCode struct {
	ID          uint64    `gorm:"column:id;primaryKey"`
	Domain      string    `gorm:"column:domain;size:64;not null;uniqueIndex:uk_disposition_codes_domain_queue_code,priority:1;index:idx_disposition_codes_domain_sort,priority:1"`
	QueueName   string    `gorm:"column:queue_name;size:64;not null;default:'';uniqueIndex:uk_disposition_codes_domain_queue_code,priority:2"`
	Code        string    `gorm:"column:code;size:64;not null;uniqueIndex:uk_disposition_codes_domain_queue_code,priority:3"`
	Label       string    `gorm:"column:label;size:128;not null"`
	RequireNote bool      `gorm:"column:require_note;not null;default:false"`
	Enabled     bool      `gorm:"column:enabled;not null;index:idx_disposition_codes_domain_sort,priority:2"`
	Sort        int       `gorm:"column:sort;not null;default:0"`
	Revision    uint64    `gorm:"column:revision;not null"`
	CreatedAt   time.Time `gorm:"column:created_at;not null"`
	UpdatedAt   time.Time `gorm:"column:updated_at;not null"`
	DomainRef   *Domain   `gorm:"foreignKey:Domain;references:Name;constraint:fk_disposition_codes_domain,OnUpdate:CASCADE,OnDelete:RESTRICT"`
}

func (DispositionCode) TableName() string { return "disposition_codes" }
