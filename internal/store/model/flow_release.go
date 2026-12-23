package model

import "time"

// FlowRelease points at the active immutable revision of one flow.
type FlowRelease struct {
	ID            uint64    `gorm:"column:id;primaryKey"`
	Domain        string    `gorm:"column:domain;size:64;not null;uniqueIndex:uk_flow_releases_domain_flow,priority:1"`
	FlowID        string    `gorm:"column:flow_id;size:64;not null;uniqueIndex:uk_flow_releases_domain_flow,priority:2"`
	ActiveVersion int       `gorm:"column:active_version;not null"`
	Revision      uint64    `gorm:"column:revision;not null"`
	UpdatedAt     time.Time `gorm:"column:updated_at;not null"`
	DomainRef     *Domain   `gorm:"foreignKey:Domain;references:Name;constraint:fk_flow_releases_domain,OnUpdate:CASCADE,OnDelete:RESTRICT"`
	FlowRef       *Flow     `gorm:"foreignKey:Domain,FlowID,ActiveVersion;references:Domain,FlowID,Version;constraint:fk_flow_releases_version,OnUpdate:CASCADE,OnDelete:RESTRICT"`
}

func (FlowRelease) TableName() string { return "flow_releases" }
