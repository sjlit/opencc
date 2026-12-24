package model

import "time"

// User is an API login account. PrimaryDeviceNumber and ACDEnabled decide
// whether the user can act as an ACD agent on a device.
type User struct {
	ID                  uint64      `gorm:"column:id;primaryKey;uniqueIndex:uk_users_domain_id,priority:2"`
	Domain              string      `gorm:"column:domain;size:64;not null;index:idx_users_domain;uniqueIndex:uk_users_domain_primary_device,priority:1;uniqueIndex:uk_users_domain_id,priority:1"`
	Username            string      `gorm:"column:username;size:64;not null;uniqueIndex:uk_users_username;check:chk_users_username_lower,username = lower(username)"`
	DisplayName         string      `gorm:"column:display_name;size:128;not null"`
	PasswordHash        string      `gorm:"column:password_hash;size:255;not null"`
	RoleID              uint64      `gorm:"column:role_id;not null;index:idx_users_role"`
	DepartmentID        *uint64     `gorm:"column:department_id;index:idx_users_department"`
	PrimaryDeviceNumber *string     `gorm:"column:primary_device_number;size:64;uniqueIndex:uk_users_domain_primary_device,priority:2"`
	ACDEnabled          bool        `gorm:"column:acd_enabled;not null"`
	Enabled             bool        `gorm:"column:enabled;not null"`
	Revision            uint64      `gorm:"column:revision;not null"`
	LastLoginAt         *time.Time  `gorm:"column:last_login_at"`
	CreatedAt           time.Time   `gorm:"column:created_at;not null"`
	UpdatedAt           time.Time   `gorm:"column:updated_at;not null"`
	DomainRef           *Domain     `gorm:"foreignKey:Domain;references:Name;constraint:fk_users_domain,OnUpdate:CASCADE,OnDelete:RESTRICT"`
	PrimaryDeviceRef    *Device     `gorm:"foreignKey:Domain,PrimaryDeviceNumber;references:Domain,Number;constraint:fk_users_primary_device,OnUpdate:CASCADE,OnDelete:RESTRICT"`
	RoleRef             *Role       `gorm:"foreignKey:Domain,RoleID;references:Domain,ID;constraint:fk_users_role,OnUpdate:CASCADE,OnDelete:RESTRICT"`
	DepartmentRef       *Department `gorm:"foreignKey:Domain,DepartmentID;references:Domain,ID;constraint:fk_users_department,OnUpdate:CASCADE,OnDelete:RESTRICT"`
}

func (User) TableName() string { return "users" }
