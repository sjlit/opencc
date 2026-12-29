package schema

import (
	"encoding/json"
	"time"
)

// Event type names exposed to push clients and broker subscribers.
const (
	TypeCallAssigned  = "call.assigned"
	TypeCallAnswered  = "call.answered"
	TypeCallHungup    = "call.hungup"
	TypeDeviceState   = "device.state.changed"
	TypeQueueWaiting  = "queue.waiting.changed"
	TypeCallState     = "call.state.changed"
	TypeMonitorState  = "monitor.state.changed"
	ActionUpsert      = "upsert"
	ActionRemove      = "remove"
	StateSnapshotKind = "snapshot"
	StateDeltaKind    = "delta"
	StreamEventKind   = "event"
)

// Filter is the client supplied subscription filter. Empty fields do not
// restrict matching; fields that apply to an event type are combined with AND.
type Filter struct {
	UserIDs       []uint64 `json:"user_ids,omitempty"`
	DeviceNumbers []string `json:"device_numbers,omitempty"`
	QueueNames    []string `json:"queue_names,omitempty"`
	CallIDs       []string `json:"call_ids,omitempty"`
}

// MatchCall checks the call event fields (user, device, queue, call id).
func (f Filter) MatchCall(userID uint64, deviceNumber, queueName, callID string) bool {
	if !f.matchUser(userID) || !f.matchDevice(deviceNumber) {
		return false
	}
	if len(f.QueueNames) > 0 && !containsString(f.QueueNames, queueName) {
		return false
	}
	if len(f.CallIDs) > 0 && !containsString(f.CallIDs, callID) {
		return false
	}
	return true
}

// MatchAgent checks agent state event fields.
func (f Filter) MatchAgent(userID uint64, deviceNumber string) bool {
	return f.matchUser(userID) && f.matchDevice(deviceNumber)
}

// MatchCallState matches a full call snapshot against the filter fields. The
// call state carries the union of its legs' users/devices/queues.
func (f Filter) MatchCallState(callID string, userIDs []uint64, deviceNumbers, queueNames []string) bool {
	if len(f.CallIDs) > 0 && !containsString(f.CallIDs, callID) {
		return false
	}
	if len(f.UserIDs) > 0 && !containsUint64(f.UserIDs, userIDs) {
		return false
	}
	if len(f.DeviceNumbers) > 0 && !intersectsStrings(f.DeviceNumbers, deviceNumbers) {
		return false
	}
	if len(f.QueueNames) > 0 && !intersectsStrings(f.QueueNames, queueNames) {
		return false
	}
	return true
}

// MatchMonitorState matches a monitor session snapshot. Monitor filters can
// use call_ids (target call) and device_numbers (supervisor/target device).
func (f Filter) MatchMonitorState(callID string, deviceNumbers []string) bool {
	if len(f.CallIDs) > 0 && !containsString(f.CallIDs, callID) {
		return false
	}
	if len(f.DeviceNumbers) > 0 && !intersectsStrings(f.DeviceNumbers, deviceNumbers) {
		return false
	}
	return true
}

func containsUint64(values []uint64, candidates []uint64) bool {
	for _, want := range values {
		for _, candidate := range candidates {
			if want == candidate {
				return true
			}
		}
	}
	return false
}

func intersectsStrings(want, candidates []string) bool {
	for _, value := range want {
		for _, candidate := range candidates {
			if value != "" && value == candidate {
				return true
			}
		}
	}
	return false
}

// MatchQueue checks queue waiting event fields.
func (f Filter) MatchQueue(queueName string) bool {
	if len(f.QueueNames) == 0 {
		return true
	}
	return containsString(f.QueueNames, queueName)
}

func (f Filter) matchUser(userID uint64) bool {
	if len(f.UserIDs) == 0 {
		return true
	}
	for _, id := range f.UserIDs {
		if id == userID {
			return true
		}
	}
	return false
}

func (f Filter) matchDevice(deviceNumber string) bool {
	if len(f.DeviceNumbers) == 0 {
		return true
	}
	return containsString(f.DeviceNumbers, deviceNumber)
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

// CallAssigned is published once an ACD offer has successfully started
// ringing an agent device.
type CallAssigned struct {
	CallID         string     `json:"call_id"`
	Node           string     `json:"node,omitempty"`
	QueueName      string     `json:"queue_name"`
	QueueAttemptID string     `json:"queue_attempt_id,omitempty"`
	ConnectID      string     `json:"connect_id,omitempty"`
	UserID         uint64     `json:"user_id"`
	DeviceNumber   string     `json:"device_number,omitempty"`
	Caller         string     `json:"caller,omitempty"`
	Callee         string     `json:"callee,omitempty"`
	Direction      string     `json:"direction,omitempty"`
	OfferedAt      time.Time  `json:"offered_at"`
	Attempt        uint64     `json:"attempt"`
	EnqueuedAt     *time.Time `json:"enqueued_at,omitempty"`
	WaitSeconds    int64      `json:"wait_seconds,omitempty"`
}

// CallAnswered is published when an agent leg first records an answer.
type CallAnswered struct {
	CallID         string    `json:"call_id"`
	Node           string    `json:"node,omitempty"`
	QueueName      string    `json:"queue_name,omitempty"`
	QueueAttemptID string    `json:"queue_attempt_id,omitempty"`
	UserID         uint64    `json:"user_id"`
	DeviceNumber   string    `json:"device_number,omitempty"`
	LegID          string    `json:"leg_id,omitempty"`
	Caller         string    `json:"caller,omitempty"`
	Callee         string    `json:"callee,omitempty"`
	Direction      string    `json:"direction,omitempty"`
	AnsweredAt     time.Time `json:"answered_at"`
}

// CallHungup is published once a specific agent leg ends, even if the overall
// call continues (for example a failed offer, transfer or requeue).
type CallHungup struct {
	CallID         string     `json:"call_id"`
	Node           string     `json:"node,omitempty"`
	QueueName      string     `json:"queue_name,omitempty"`
	QueueAttemptID string     `json:"queue_attempt_id,omitempty"`
	UserID         uint64     `json:"user_id"`
	DeviceNumber   string     `json:"device_number,omitempty"`
	LegID          string     `json:"leg_id,omitempty"`
	Caller         string     `json:"caller,omitempty"`
	Callee         string     `json:"callee,omitempty"`
	Direction      string     `json:"direction,omitempty"`
	AssignedAt     *time.Time `json:"assigned_at,omitempty"`
	AnsweredAt     *time.Time `json:"answered_at,omitempty"`
	HangupAt       *time.Time `json:"hangup_at,omitempty"`
	TalkSeconds    int64      `json:"talk_seconds"`
	Answered       bool       `json:"answered"`
	EndReason      string     `json:"end_reason,omitempty"`
	HangupCause    string     `json:"hangup_cause,omitempty"`
}

// AgentAssignment is the assignment portion of an AgentState snapshot.
type AgentAssignment struct {
	QueueName    string     `json:"queue_name"`
	CallID       string     `json:"call_id"`
	Node         string     `json:"node,omitempty"`
	ConnectID    string     `json:"connect_id,omitempty"`
	DeviceNumber string     `json:"device_number,omitempty"`
	OfferedAt    time.Time  `json:"offered_at"`
	AnsweredAt   *time.Time `json:"answered_at,omitempty"`
	ConnectedAt  *time.Time `json:"connected_at,omitempty"`
	// Caller identity and queue wait for the agent's screen-pop.
	Caller      string     `json:"caller,omitempty"`
	Callee      string     `json:"callee,omitempty"`
	Direction   string     `json:"direction,omitempty"`
	EnqueuedAt  *time.Time `json:"enqueued_at,omitempty"`
	WaitSeconds int64      `json:"wait_seconds,omitempty"`
}

// AgentStats mirrors the runtime ACD counters of one agent.
type AgentStats struct {
	Answered    uint64 `json:"answered"`
	Missed      uint64 `json:"missed"`
	TalkSeconds int64  `json:"talk_seconds"`
}

// AgentState is a complete state snapshot for one agent/device. State events
// always carry the full item so clients can replace cached state by user_id.
type AgentState struct {
	UserID              uint64           `json:"user_id"`
	Domain              string           `json:"domain"`
	Username            string           `json:"username,omitempty"`
	DisplayName         string           `json:"display_name,omitempty"`
	ACDState            string           `json:"acd_state"`
	CurrentDeviceNumber string           `json:"current_device_number,omitempty"`
	Registered          bool             `json:"registered"`
	Registrar           string           `json:"registrar,omitempty"`
	PauseReason         string           `json:"pause_reason,omitempty"`
	StateSince          time.Time        `json:"state_since"`
	WrapUpUntil         *time.Time       `json:"wrap_up_until,omitempty"`
	NextEligibleAt      *time.Time       `json:"next_eligible_at,omitempty"`
	LastAssignedAt      *time.Time       `json:"last_assigned_at,omitempty"`
	LastCallEndedAt     *time.Time       `json:"last_call_ended_at,omitempty"`
	IdleSince           *time.Time       `json:"idle_since,omitempty"`
	Assignment          *AgentAssignment `json:"assignment,omitempty"`
	Stats               AgentStats       `json:"stats"`
	// WrapUpCallID/WrapUpQueueName identify the call a wrap-up belongs to;
	// LastCallID/LastQueueName stay until the next call ends so a disposition
	// can still be filed for it.
	WrapUpCallID    string `json:"wrap_up_call_id,omitempty"`
	WrapUpQueueName string `json:"wrap_up_queue_name,omitempty"`
	LastCallID      string `json:"last_call_id,omitempty"`
	LastCallNode    string `json:"last_call_node,omitempty"`
	LastQueueName   string `json:"last_queue_name,omitempty"`
	Revision        uint64 `json:"revision,omitempty"`
}

// QueueWaitingCall is one caller currently waiting in a queue.
type QueueWaitingCall struct {
	CallID         string    `json:"call_id"`
	Node           string    `json:"node,omitempty"`
	QueueAttemptID string    `json:"queue_attempt_id,omitempty"`
	QueueName      string    `json:"queue_name"`
	Caller         string    `json:"caller,omitempty"`
	Callee         string    `json:"callee,omitempty"`
	Direction      string    `json:"direction,omitempty"`
	EnqueuedAt     time.Time `json:"enqueued_at"`
	MaxWaitSeconds int64     `json:"max_wait_seconds"`
}

// AgentStateChange is the payload of a device.state.changed broker event. A
// producer publishes one change per affected agent.
type AgentStateChange struct {
	Action       string      `json:"action"`
	Key          string      `json:"key"`
	UserID       uint64      `json:"user_id"`
	DeviceNumber string      `json:"device_number,omitempty"`
	Revision     uint64      `json:"revision"`
	State        *AgentState `json:"state,omitempty"`
}

// QueueWaitingChange is the payload of a queue.waiting.changed broker event.
type QueueWaitingChange struct {
	Action    string            `json:"action"`
	Key       string            `json:"key"`
	CallID    string            `json:"call_id"`
	QueueName string            `json:"queue_name"`
	Revision  uint64            `json:"revision"`
	Item      *QueueWaitingCall `json:"item,omitempty"`
}

// Delta is the wire payload of a push delta frame. Keys are stable ids within
// the event type (user id for agent state, call id for queue waiting).
type Delta struct {
	Upsert []json.RawMessage `json:"upsert,omitempty"`
	Remove []string          `json:"remove,omitempty"`
}

// CallStateChange is the payload of a call.state.changed broker event. State
// is the JSON-encoded CallInfo snapshot. Meta fields are repeated at the top
// level so remove events can still match subscription filters.
type CallStateChange struct {
	Action        string          `json:"action"`
	Key           string          `json:"key"`
	CallID        string          `json:"call_id"`
	Node          string          `json:"node,omitempty"`
	Revision      uint64          `json:"revision"`
	UserIDs       []uint64        `json:"user_ids,omitempty"`
	DeviceNumbers []string        `json:"device_numbers,omitempty"`
	QueueNames    []string        `json:"queue_names,omitempty"`
	State         json.RawMessage `json:"state,omitempty"`
}

// MonitorStateChange is the payload of a monitor.state.changed broker event.
// State is the JSON-encoded MonitorState snapshot.
type MonitorStateChange struct {
	Action        string          `json:"action"`
	Key           string          `json:"key"`
	CallID        string          `json:"call_id,omitempty"`
	DeviceNumbers []string        `json:"device_numbers,omitempty"`
	Revision      uint64          `json:"revision"`
	State         json.RawMessage `json:"state,omitempty"`
}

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
