package model

import "time"

// Role is a tenant-scoped set of permission codes. There are no code-level
// privileged roles: authorization depends only on role_permissions.
type Role struct {
	ID          uint64    `gorm:"column:id;primaryKey;uniqueIndex:uk_roles_domain_id,priority:2"`
	Domain      string    `gorm:"column:domain;size:64;not null;uniqueIndex:uk_roles_domain_code,priority:1;uniqueIndex:uk_roles_domain_id,priority:1"`
	Code        string    `gorm:"column:code;size:64;not null;uniqueIndex:uk_roles_domain_code,priority:2"`
	Name        string    `gorm:"column:name;size:128;not null"`
	Description string    `gorm:"column:description;size:512;not null"`
	Revision    uint64    `gorm:"column:revision;not null"`
	CreatedAt   time.Time `gorm:"column:created_at;not null"`
	UpdatedAt   time.Time `gorm:"column:updated_at;not null"`
	DomainRef   *Domain   `gorm:"foreignKey:Domain;references:Name;constraint:fk_roles_domain,OnUpdate:CASCADE,OnDelete:RESTRICT"`
}

func (Role) TableName() string { return "roles" }

// RolePermission grants one permission code to a role. Codes are validated
// against the embedded authz catalog by the application layer.
type RolePermission struct {
	RoleID         uint64 `gorm:"column:role_id;primaryKey"`
	PermissionCode string `gorm:"column:permission_code;size:128;primaryKey"`
	RoleRef        *Role  `gorm:"foreignKey:RoleID;references:ID;constraint:fk_role_permissions_role,OnUpdate:CASCADE,OnDelete:CASCADE"`
}

func (RolePermission) TableName() string { return "role_permissions" }
