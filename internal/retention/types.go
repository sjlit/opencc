// Package retention removes expired CDR rows, recording files and agent state
// intervals according to configured retention windows.
package retention

import (
	"context"
	"time"
)

// RecordingCandidate is one recording eligible for retention cleanup.
type RecordingCandidate struct {
	ID          uint64
	RecordingID string
	FilePath    string
}

// CDRStore removes one batch of CDR rows older than the cutoff.
type CDRStore interface {
	// PurgeCDRBefore deletes up to batch calls and their attached rows older
	// than cutoff. When node is non-empty it only touches that FreeSWITCH node.
	PurgeCDRBefore(ctx context.Context, cutoff time.Time, batch int, node string) (int64, error)
}

// RecordingStore lists purgeable recordings and marks rows purged after the
// file has been removed.
type RecordingStore interface {
	ListPurgeableRecordings(ctx context.Context, cutoff time.Time, limit int) ([]RecordingCandidate, error)
	MarkRecordingPurged(ctx context.Context, id uint64, at time.Time) error
}

// AgentHistoryStore removes closed intervals older than the cutoff.
type AgentHistoryStore interface {
	DeleteClosedIntervalsBefore(ctx context.Context, cutoff time.Time, limit int) (int64, error)
}
