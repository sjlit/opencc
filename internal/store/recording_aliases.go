package store

import "github.com/sjlit/opencc/internal/recording"

type Recording = recording.Recording

var ErrRecordingNotFound = recording.ErrRecordingNotFound

const (
	RecordingStatusRecording   = recording.StatusRecording
	RecordingStatusCompleted   = recording.StatusCompleted
	RecordingStatusFailed      = recording.StatusFailed
	RecordingStatusInterrupted = recording.StatusInterrupted
	RecordingStatusMissing     = recording.StatusMissing
	RecordingStatusPurged      = recording.StatusPurged
)
