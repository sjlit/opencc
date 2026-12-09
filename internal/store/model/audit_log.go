package model

import "time"

// AuditLog is one mutating API request. Request bodies are deliberately not
// stored.
type AuditLog struct {
	ID         uint64    `gorm:"column:id;primaryKey"`
	RequestID  string    `gorm:"column:request_id;size:64;not null"`
	UserID     uint64    `gorm:"column:user_id;not null;index:idx_audit_logs_user_created,priority:1"`
	Username   string    `gorm:"column:username;size:64;not null"`
	Domain     string    `gorm:"column:domain;size:64;not null;index:idx_audit_logs_domain_created,priority:1"`
	Method     string    `gorm:"column:method;size:16;not null"`
	Path       string    `gorm:"column:path;size:512;not null"`
	Status     int       `gorm:"column:status;not null"`
	RemoteAddr string    `gorm:"column:remote_addr;size:64;not null"`
	UserAgent  string    `gorm:"column:user_agent;size:255;not null"`
	DurationMS int       `gorm:"column:duration_ms;not null"`
	CreatedAt  time.Time `gorm:"column:created_at;not null;index:idx_audit_logs_created;index:idx_audit_logs_domain_created,priority:2;index:idx_audit_logs_user_created,priority:2"`
}

func (AuditLog) TableName() string { return "audit_logs" }
