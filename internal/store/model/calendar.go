package model

import "time"

// Calendar stores a named weekly/time-exception schedule for route nodes.
// The rules JSON is validated and evaluated by the store package.
type Calendar struct {
	ID          uint64    `gorm:"column:id;primaryKey"`
	Domain      string    `gorm:"column:domain;size:64;not null;uniqueIndex:uk_calendars_domain_name,priority:1;index:idx_calendars_domain_enabled,priority:1"`
	Name        string    `gorm:"column:name;size:64;not null;uniqueIndex:uk_calendars_domain_name,priority:2"`
	DisplayName string    `gorm:"column:display_name;size:128;not null"`
	Rules       string    `gorm:"column:rules;type:text;not null"`
	Enabled     bool      `gorm:"column:enabled;not null;index:idx_calendars_domain_enabled,priority:2"`
	Revision    uint64    `gorm:"column:revision;not null"`
	CreatedAt   time.Time `gorm:"column:created_at;not null"`
	UpdatedAt   time.Time `gorm:"column:updated_at;not null"`
	DomainRef   *Domain   `gorm:"foreignKey:Domain;references:Name;constraint:fk_calendars_domain,OnUpdate:CASCADE,OnDelete:RESTRICT"`
}

func (Calendar) TableName() string { return "calendars" }
