package model

import "time"

// CallerList is one named phone-number set used by in_list in flows.
type CallerList struct {
	ID          uint64    `gorm:"column:id;primaryKey"`
	Domain      string    `gorm:"column:domain;size:64;not null;uniqueIndex:uk_caller_lists_domain_name,priority:1;index:idx_caller_lists_domain_enabled,priority:1"`
	Name        string    `gorm:"column:name;size:64;not null;uniqueIndex:uk_caller_lists_domain_name,priority:2"`
	Kind        string    `gorm:"column:kind;size:32;not null"`
	Description string    `gorm:"column:description;size:255;not null"`
	Enabled     bool      `gorm:"column:enabled;not null;index:idx_caller_lists_domain_enabled,priority:2"`
	Revision    uint64    `gorm:"column:revision;not null"`
	CreatedAt   time.Time `gorm:"column:created_at;not null"`
	UpdatedAt   time.Time `gorm:"column:updated_at;not null"`
	DomainRef   *Domain   `gorm:"foreignKey:Domain;references:Name;constraint:fk_caller_lists_domain,OnUpdate:CASCADE,OnDelete:RESTRICT"`
}

func (CallerList) TableName() string { return "caller_lists" }

// CallerEntry is one number in a caller list. (list_id, number) is unique.
type CallerEntry struct {
	ID        uint64      `gorm:"column:id;primaryKey"`
	ListID    uint64      `gorm:"column:list_id;not null;uniqueIndex:uk_caller_entries_list_number,priority:1"`
	Number    string      `gorm:"column:number;size:64;not null;uniqueIndex:uk_caller_entries_list_number,priority:2"`
	Note      string      `gorm:"column:note;size:255;not null"`
	CreatedAt time.Time   `gorm:"column:created_at;not null"`
	UpdatedAt time.Time   `gorm:"column:updated_at;not null"`
	ListRef   *CallerList `gorm:"foreignKey:ListID;references:ID;constraint:fk_caller_entries_list,OnUpdate:CASCADE,OnDelete:CASCADE"`
}

func (CallerEntry) TableName() string { return "caller_entries" }
