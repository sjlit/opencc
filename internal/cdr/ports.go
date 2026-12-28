package cdr

import (
	"context"
	"errors"
	"time"
)

// ErrPermanent marks a record that can never be persisted and should be
// dropped instead of retried. Storage adapters translate driver-specific
// permanent errors into this sentinel so the pipeline stays driver-agnostic.
var ErrPermanent = errors.New("cdr: permanent record error")

// CheckpointStore persists short-lived active-call checkpoints in the
// control-plane database. Checkpoints are not CDR history: they exist only to
// recover calls interrupted by a process or node failure.
type CheckpointStore interface {
	SaveCallCheckpoint(ctx context.Context, record Record) error
	DeleteCallCheckpoint(ctx context.Context, node, callID string) error
	SaveQueueAttemptCheckpoint(ctx context.Context, record QueueAttemptRecord) error
	DeleteQueueAttemptCheckpoint(ctx context.Context, id string) error
}

// CheckpointRepository is the control-plane persistence used by the CDR
// janitor. It only reads and removes short-lived active-call checkpoints.
type CheckpointRepository interface {
	StaleCallCheckpoints(ctx context.Context, before time.Time, limit int) ([]Record, error)
	DeleteCallCheckpoint(ctx context.Context, node, callID string) error
	StaleQueueAttemptCheckpoints(ctx context.Context, before time.Time) ([]QueueAttemptRecord, error)
	DeleteQueueAttemptCheckpoint(ctx context.Context, id string) error
}

// ChannelLister returns live channel UUIDs for a FreeSWITCH node. ok is false
// when the node is unknown or currently unavailable, in which case the janitor
// must not guess whether its calls are still alive.
type ChannelLister interface {
	Channels(ctx context.Context, node string) (uuids []string, ok bool)
}

// FlowRepository stores one immutable flow execution step.
type FlowRepository interface {
	InsertFlow(ctx context.Context, record FlowRecord) error
}

// FlowBatchRepository is an optional capability for repositories that can
// persist several flow steps in one round trip.
type FlowBatchRepository interface {
	InsertFlows(ctx context.Context, records []FlowRecord) error
}

// FlowRecord is one node execution in the flow engine.
type FlowRecord struct {
	Domain        string
	CallStartedAt time.Time
	Node          string
	CallID        string
	RunID         string
	ExecID        string
	Seq           int
	FlowID        string
	FlowVersion   int
	FlowNodeID    string
	Title         string
	Runnable      string
	Arguments     string
	Result        string
	Error         string
	StartedAt     time.Time
	EndedAt       time.Time
}
