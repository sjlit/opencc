// Package audit contains the pure API audit-log model.
package audit

import "time"

// Log is one mutating API request. Request bodies are deliberately not stored
// so passwords and trunk credentials never reach the audit table.
type Log struct {
	ID         uint64
	RequestID  string
	UserID     uint64
	Username   string
	Domain     string
	Method     string
	Path       string
	Status     int
	RemoteAddr string
	UserAgent  string
	DurationMS int
	CreatedAt  time.Time
}

type Filter struct {
	Domain   string
	Username string
	Method   string
	Path     string
	From     time.Time
	To       time.Time
	Limit    int
	Offset   int
}
