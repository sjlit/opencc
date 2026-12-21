package model

import "time"

// Recording is the metadata of one agent-conversation recording. FilePath is
// relative to the configured recording root.
type Recording struct {
	ID           uint64     `gorm:"column:id;primaryKey"`
	RecordingID  string     `gorm:"column:recording_id;size:64;not null;uniqueIndex:uk_recordings_recording_id"`
	Domain       string     `gorm:"column:domain;size:64;not null;index:idx_recordings_domain_started,priority:1"`
	Node         string     `gorm:"column:node;size:64;not null"`
	CallID       string     `gorm:"column:call_id;size:64;not null;index:idx_recordings_call_id"`
	LegID        string     `gorm:"column:leg_id;size:64;not null"`
	UserID       uint64     `gorm:"column:user_id;not null;default:0;index:idx_recordings_user"`
	DeviceNumber string     `gorm:"column:device_number;size:64;not null;default:''"`
	FilePath     string     `gorm:"column:file_path;size:512;not null;default:''"`
	Status       string     `gorm:"column:status;size:32;not null;index:idx_recordings_status_updated,priority:1"`
	StartedAt    time.Time  `gorm:"column:started_at;not null"`
	StoppedAt    *time.Time `gorm:"column:stopped_at"`
	SizeBytes    int64      `gorm:"column:size_bytes;not null;default:0"`
	Error        string     `gorm:"column:error;size:512;not null;default:''"`
	PurgedAt     *time.Time `gorm:"column:purged_at"`
	CreatedAt    time.Time  `gorm:"column:created_at;not null"`
	UpdatedAt    time.Time  `gorm:"column:updated_at;not null;index:idx_recordings_status_updated,priority:2"`
}

func (Recording) TableName() string { return "recordings" }
