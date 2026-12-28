// Package recording contains the pure recording metadata model shared by
// persistence, background metadata writers and HTTP handlers.
package recording

import (
	"errors"
	"time"
)

var ErrRecordingNotFound = errors.New("recording not found")

const (
	StatusRecording   = "recording"
	StatusCompleted   = "completed"
	StatusFailed      = "failed"
	StatusInterrupted = "interrupted"
	StatusMissing     = "missing"
	StatusPurged      = "purged"
)

type Recording struct {
	ID           uint64
	RecordingID  string
	Domain       string
	Node         string
	CallID       string
	LegID        string
	UserID       uint64
	DeviceNumber string
	FilePath     string
	Status       string
	StartedAt    time.Time
	StoppedAt    *time.Time
	SizeBytes    int64
	Error        string
	PurgedAt     *time.Time
	CreatedAt    time.Time
	UpdatedAt    time.Time
}
