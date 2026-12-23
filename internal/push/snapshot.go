package push

import "encoding/json"

// Snapshot is the initial state of one state event type for a subscription.
// It is built atomically from the Hub's versioned state collection.
type Snapshot struct {
	Items    []json.RawMessage
	Revision uint64
}
