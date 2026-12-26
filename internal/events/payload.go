package events

import (
	"encoding/json"
	"time"
)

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
