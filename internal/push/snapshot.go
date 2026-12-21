package push

import (
	"context"
	"encoding/json"

	"github.com/sjlit/opencc/internal/events"
)

// Snapshot is the initial state of one state event type for a subscription.
type Snapshot struct {
	Items    []json.RawMessage
	Revision uint64
}

// SnapshotProvider returns the current matching items for a state event type.
// Implementations must be in-memory and non-blocking; they are called from the
// hub synchronization path when a client subscribes.
type SnapshotProvider interface {
	Snapshot(ctx context.Context, domain, eventType string, filter events.Filter) (Snapshot, error)
}

// SnapshotProviderFunc adapts a function to SnapshotProvider.
type SnapshotProviderFunc func(ctx context.Context, domain, eventType string, filter events.Filter) (Snapshot, error)

func (f SnapshotProviderFunc) Snapshot(ctx context.Context, domain, eventType string, filter events.Filter) (Snapshot, error) {
	return f(ctx, domain, eventType, filter)
}
