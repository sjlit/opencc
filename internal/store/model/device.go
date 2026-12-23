package model

import "time"

// Device is the persisted directory configuration for one device number.
type Device struct {
	ID             uint64    `gorm:"column:id;primaryKey"`
	Domain         string    `gorm:"column:domain;size:64;not null;uniqueIndex:uk_devices_domain_number,priority:1"`
	Number         string    `gorm:"column:number;size:64;not null;uniqueIndex:uk_devices_domain_number,priority:2"`
	DisplayName    string    `gorm:"column:display_name;size:128;not null"`
	Password       string    `gorm:"column:password;size:128;not null"`
	CallTimeout    int       `gorm:"column:call_timeout;not null"`
	UserContext    string    `gorm:"column:user_context;size:64;not null"`
	CallerIDName   string    `gorm:"column:caller_id_name;size:128;not null"`
	CallerIDNumber string    `gorm:"column:caller_id_number;size:64;not null"`
	Enabled        bool      `gorm:"column:enabled;not null"`
	Revision       uint64    `gorm:"column:revision;not null"`
	CreatedAt      time.Time `gorm:"column:created_at;not null"`
	UpdatedAt      time.Time `gorm:"column:updated_at;not null"`
	DomainRef      *Domain   `gorm:"foreignKey:Domain;references:Name;constraint:fk_devices_domain,OnUpdate:CASCADE,OnDelete:RESTRICT"`
}

func (Device) TableName() string { return "devices" }
