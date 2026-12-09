package model

import "time"

// AuthSession is one login session. Refresh tokens are stored as SHA-256
// hashes only.
type AuthSession struct {
	ID                string     `gorm:"column:id;size:36;primaryKey"`
	UserID            uint64     `gorm:"column:user_id;not null;index:idx_auth_sessions_user"`
	User              *User      `gorm:"foreignKey:UserID;references:ID;constraint:OnUpdate:CASCADE,OnDelete:CASCADE"`
	TokenHash         string     `gorm:"column:token_hash;size:64;not null;uniqueIndex:uk_auth_sessions_token_hash"`
	PreviousTokenHash string     `gorm:"column:previous_token_hash;size:64;not null;index:idx_auth_sessions_previous_hash"`
	UserAgent         string     `gorm:"column:user_agent;size:255;not null"`
	RemoteAddr        string     `gorm:"column:remote_addr;size:64;not null"`
	ExpiresAt         time.Time  `gorm:"column:expires_at;not null;index:idx_auth_sessions_expires"`
	RevokedAt         *time.Time `gorm:"column:revoked_at;index:idx_auth_sessions_revoked"`
	LastUsedAt        *time.Time `gorm:"column:last_used_at"`
	CreatedAt         time.Time  `gorm:"column:created_at;not null"`
}

func (AuthSession) TableName() string { return "auth_sessions" }
