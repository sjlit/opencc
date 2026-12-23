package model

import "time"

// Trunk is one outbound SIP line.
type Trunk struct {
	ID               uint64    `gorm:"column:id;primaryKey"`
	Domain           string    `gorm:"column:domain;size:64;not null;uniqueIndex:uk_trunks_domain_name,priority:1;index:idx_trunks_register_user,priority:1"`
	Name             string    `gorm:"column:name;size:64;not null;uniqueIndex:uk_trunks_domain_name,priority:2"`
	TrunkMode        string    `gorm:"column:trunk_mode;size:32;not null;index:idx_trunks_mode,priority:1"`
	Profile          string    `gorm:"column:profile;size:64;not null"`
	GatewayName      string    `gorm:"column:gateway_name;size:64;not null"`
	Proxy            string    `gorm:"column:proxy;size:255;not null"`
	Transport        string    `gorm:"column:transport;size:16;not null"`
	Username         string    `gorm:"column:username;size:128;not null"`
	Password         string    `gorm:"column:password;size:128;not null"`
	FromDomain       string    `gorm:"column:from_domain;size:128;not null"`
	FromUser         string    `gorm:"column:from_user;size:128;not null"`
	RegisterUser     string    `gorm:"column:register_user;size:64;not null;index:idx_trunks_register_user,priority:2"`
	RegisterPassword string    `gorm:"column:register_password;size:128;not null"`
	CallerIDName     string    `gorm:"column:caller_id_name;size:128;not null"`
	CallerIDNumber   string    `gorm:"column:caller_id_number;size:64;not null"`
	ExpireSeconds    int       `gorm:"column:expire_seconds;not null"`
	RetrySeconds     int       `gorm:"column:retry_seconds;not null"`
	CodecPrefs       string    `gorm:"column:codec_prefs;size:255;not null"`
	Enabled          bool      `gorm:"column:enabled;not null;index:idx_trunks_mode,priority:2"`
	Revision         uint64    `gorm:"column:revision;not null"`
	CreatedAt        time.Time `gorm:"column:created_at;not null"`
	UpdatedAt        time.Time `gorm:"column:updated_at;not null"`
	DomainRef        *Domain   `gorm:"foreignKey:Domain;references:Name;constraint:fk_trunks_domain,OnUpdate:CASCADE,OnDelete:RESTRICT"`
}

func (Trunk) TableName() string { return "trunks" }
