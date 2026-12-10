package model

import "time"

// InboundRoute maps a called destination to a flow version.
type InboundRoute struct {
	ID          uint64    `gorm:"column:id;primaryKey"`
	Domain      string    `gorm:"column:domain;size:64;not null;uniqueIndex:uk_inbound_routes_domain_destination,priority:1;index:idx_inbound_routes_domain_enabled,priority:1"`
	Destination string    `gorm:"column:destination;size:64;not null;uniqueIndex:uk_inbound_routes_domain_destination,priority:2"`
	FlowID      string    `gorm:"column:flow_id;size:64;not null"`
	FlowVersion int       `gorm:"column:flow_version;not null"`
	Enabled     bool      `gorm:"column:enabled;not null;index:idx_inbound_routes_domain_enabled,priority:2"`
	Revision    uint64    `gorm:"column:revision;not null"`
	CreatedAt   time.Time `gorm:"column:created_at;not null"`
	UpdatedAt   time.Time `gorm:"column:updated_at;not null"`
}

func (InboundRoute) TableName() string { return "inbound_routes" }
