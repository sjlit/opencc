package model

import "time"

// Department is a tenant-scoped tree node used only for user ownership and
// filtering. It never participates in authorization decisions.
type Department struct {
	ID        uint64      `gorm:"column:id;primaryKey;uniqueIndex:uk_departments_domain_id,priority:2"`
	Domain    string      `gorm:"column:domain;size:64;not null;index:idx_departments_domain;uniqueIndex:uk_departments_domain_id,priority:1"`
	ParentID  *uint64     `gorm:"column:parent_id;index:idx_departments_parent"`
	Name      string      `gorm:"column:name;size:128;not null"`
	Path      string      `gorm:"column:path;size:512;not null;index:idx_departments_path"`
	Sort      int         `gorm:"column:sort;not null"`
	Revision  uint64      `gorm:"column:revision;not null"`
	CreatedAt time.Time   `gorm:"column:created_at;not null"`
	UpdatedAt time.Time   `gorm:"column:updated_at;not null"`
	DomainRef *Domain     `gorm:"foreignKey:Domain;references:Name;constraint:fk_departments_domain,OnUpdate:CASCADE,OnDelete:RESTRICT"`
	ParentRef *Department `gorm:"foreignKey:Domain,ParentID;references:Domain,ID;constraint:fk_departments_parent,OnUpdate:CASCADE,OnDelete:RESTRICT"`
}

func (Department) TableName() string { return "departments" }
