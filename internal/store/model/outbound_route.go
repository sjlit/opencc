package model

import "time"

// OutboundRoute selects a trunk for an outbound dialed number.
type OutboundRoute struct {
	ID             uint64    `gorm:"column:id;primaryKey"`
	Domain         string    `gorm:"column:domain;size:64;not null;uniqueIndex:uk_outbound_routes_domain_name,priority:1;index:idx_outbound_routes_lookup,priority:1"`
	Name           string    `gorm:"column:name;size:64;not null;uniqueIndex:uk_outbound_routes_domain_name,priority:2"`
	Priority       int       `gorm:"column:priority;not null;index:idx_outbound_routes_lookup,priority:3"`
	MatchPrefix    string    `gorm:"column:match_prefix;size:32;not null"`
	StripDigits    int       `gorm:"column:strip_digits;not null"`
	Prepend        string    `gorm:"column:prepend;size:32;not null"`
	TrunkName      string    `gorm:"column:trunk_name;size:64;not null"`
	CallerIDMode   string    `gorm:"column:caller_id_mode;size:16;not null"`
	CallerIDNumber string    `gorm:"column:caller_id_number;size:64;not null"`
	Enabled        bool      `gorm:"column:enabled;not null;index:idx_outbound_routes_lookup,priority:2"`
	Revision       uint64    `gorm:"column:revision;not null"`
	CreatedAt      time.Time `gorm:"column:created_at;not null"`
	UpdatedAt      time.Time `gorm:"column:updated_at;not null"`
	DomainRef      *Domain   `gorm:"foreignKey:Domain;references:Name;constraint:fk_outbound_routes_domain,OnUpdate:CASCADE,OnDelete:RESTRICT"`
	TrunkRef       *Trunk    `gorm:"foreignKey:Domain,TrunkName;references:Domain,Name;constraint:fk_outbound_routes_trunk,OnUpdate:CASCADE,OnDelete:RESTRICT"`
}

func (OutboundRoute) TableName() string { return "outbound_routes" }
