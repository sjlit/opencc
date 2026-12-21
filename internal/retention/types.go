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

// CDRStore removes one batch of CDR rows older than the cutoff epoch.
type CDRStore interface {
	// PurgeCDRBefore deletes up to batch rows per CDR table older than the
	// cutoff. When node is non-empty it only touches that FreeSWITCH node.
	PurgeCDRBefore(ctx context.Context, cutoffEpoch int64, batch int, node string) (int64, error)
}

// RecordingStore lists purgeable recordings and marks rows purged after the
// file has been removed.
type RecordingStore interface {
	ListPurgeableRecordings(ctx context.Context, cutoff time.Time, limit int) ([]RecordingCandidate, error)
	MarkRecordingPurged(ctx context.Context, id uint64, at time.Time) error
}

// AgentHistoryStore removes closed intervals older than the cutoff epoch.
type AgentHistoryStore interface {
	DeleteClosedIntervalsBefore(ctx context.Context, cutoffEpoch int64, limit int) (int64, error)
}
