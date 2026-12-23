package model

import "time"

// Flow is one immutable flow revision. Definition holds the JSON document.
type Flow struct {
	ID         uint64    `gorm:"column:id;primaryKey"`
	Domain     string    `gorm:"column:domain;size:64;not null;uniqueIndex:uk_flows_domain_flow_version,priority:1;index:idx_flows_domain_flow,priority:1"`
	FlowID     string    `gorm:"column:flow_id;size:64;not null;uniqueIndex:uk_flows_domain_flow_version,priority:2;index:idx_flows_domain_flow,priority:2"`
	Name       string    `gorm:"column:name;size:128;not null"`
	Version    int       `gorm:"column:version;not null;uniqueIndex:uk_flows_domain_flow_version,priority:3"`
	Definition string    `gorm:"column:definition;not null"`
	CreatedAt  time.Time `gorm:"column:created_at;not null"`
	UpdatedAt  time.Time `gorm:"column:updated_at;not null"`
	DomainRef  *Domain   `gorm:"foreignKey:Domain;references:Name;constraint:fk_flows_domain,OnUpdate:CASCADE,OnDelete:RESTRICT"`
}

func (Flow) TableName() string { return "flows" }
