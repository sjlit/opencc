package model

import "time"

// User is an API login account. Extension is nullable so the unique
// (domain, extension) index allows multiple accounts without an extension on
// both MySQL and PostgreSQL.
type User struct {
	ID           uint64     `gorm:"column:id;primaryKey"`
	Domain       string     `gorm:"column:domain;size:64;not null;index:idx_users_domain;uniqueIndex:uk_users_domain_extension,priority:1"`
	Username     string     `gorm:"column:username;size:64;not null;uniqueIndex:uk_users_username"`
	DisplayName  string     `gorm:"column:display_name;size:128;not null"`
	PasswordHash string     `gorm:"column:password_hash;size:255;not null"`
	Role         string     `gorm:"column:role;size:32;not null"`
	Extension    *string    `gorm:"column:extension;size:64;uniqueIndex:uk_users_domain_extension,priority:2"`
	Enabled      bool       `gorm:"column:enabled;not null"`
	Version      uint64     `gorm:"column:version;not null"`
	LastLoginAt  *time.Time `gorm:"column:last_login_at"`
	CreatedAt    time.Time  `gorm:"column:created_at;not null"`
	UpdatedAt    time.Time  `gorm:"column:updated_at;not null"`
}

func (User) TableName() string { return "users" }
