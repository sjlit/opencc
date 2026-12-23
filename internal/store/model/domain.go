package model

import "time"

// Domain is one tenant boundary. The canonical lower-case name is the primary
// key so configuration and identity tables can reference it directly.
type Domain struct {
	Name      string    `gorm:"column:name;size:64;primaryKey"`
	CreatedAt time.Time `gorm:"column:created_at;not null"`
	UpdatedAt time.Time `gorm:"column:updated_at;not null"`
}

func (Domain) TableName() string { return "domains" }
