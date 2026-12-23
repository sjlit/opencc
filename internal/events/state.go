package events

import "encoding/json"

// StateChange is one item change in a versioned state batch. State producers
// submit complete batches via StateSink; the sink assigns one revision to the
// whole batch and turns it into a single delta per subscription.
type StateChange struct {
	Action string
	Key    string
	Item   json.RawMessage

	// Filter metadata. Only the fields relevant to the state type are used.
	UserID        uint64
	CallID        string
	UserIDs       []uint64
	DeviceNumbers []string
	QueueNames    []string
}

// StateSink consumes atomic batches of state changes for one domain and state
// event type. Implementations must be non-blocking and safe to call from
// runtime callbacks.
type StateSink interface {
	ApplyState(domain, eventType string, changes []StateChange)
}
