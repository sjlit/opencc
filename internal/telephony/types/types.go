// Package types contains the value types and shared errors used by the
// telephony subpackages. The root telephony package re-exports them so callers
// keep a single stable import path.
package types

import (
	"errors"
	"regexp"
	"time"

	"github.com/sjlit/opencc/internal/esl"
)

var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrCallNotFound    = errors.New("call not found")
	ErrCallNotActive   = errors.New("call has no active legs")
	ErrNodeUnavailable = errors.New("esl node is not available")
	ErrNoActiveCall    = errors.New("extension has no active call")
)

// Shared validation patterns. They are exported so the registry, control and
// call packages validate the same SIP/domain shapes.
var (
	DomainPattern      = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9.-]{0,253}[a-z0-9])?$`)
	ExtensionPattern   = regexp.MustCompile(`^[A-Za-z0-9_+*#.\-]{1,64}$`)
	LegIDPattern       = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	TargetPattern      = regexp.MustCompile(`^[A-Za-z0-9_+*#@.\-]+$`)
	ContextPattern     = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	HangupCausePattern = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	VarKeyPattern      = regexp.MustCompile(`^[A-Za-z0-9_]+$`)
	CallerIDPattern    = regexp.MustCompile(`^[A-Za-z0-9_+.\-]+$`)
	EndpointPattern    = regexp.MustCompile(`^[A-Za-z0-9_./:@+\-*#]+$`)
)

type State int32

const (
	StateInitiated State = iota
	StateRinging
	StateAnswered
	StateBridged
	StateEnding
	StateEnded
)

func (s State) String() string {
	switch s {
	case StateInitiated:
		return "initiated"
	case StateRinging:
		return "ringing"
	case StateAnswered:
		return "answered"
	case StateBridged:
		return "bridged"
	case StateEnding:
		return "ending"
	case StateEnded:
		return "ended"
	default:
		return "unknown"
	}
}

type LegState string

const (
	LegNew      LegState = "new"
	LegRinging  LegState = "ringing"
	LegAnswered LegState = "answered"
	LegBridged  LegState = "bridged"
	LegEnded    LegState = "ended"
)

// CallKey identifies a call within one FreeSWITCH node. cc_call_id is chosen by
// the dialplan and is not guaranteed to be unique across nodes.
type CallKey struct {
	Node string
	ID   string
}

// LegKey identifies a FreeSWITCH channel. The node is part of the key because
// channel UUIDs are only guaranteed to be unique within one FreeSWITCH node.
type LegKey struct {
	Node string
	ID   string
}

// CallSink receives immutable call snapshots. Implementations must not block:
// they are called from the call actor goroutine.
type CallSink interface {
	CallUpdated(info CallInfo)
	CallClosed(info CallInfo)
}

// CallEventSink receives raw events after the Manager has routed them. The sink
// must never block the event loop; implementations enqueue into per-call
// mailboxes and fail the flow on overflow.
type CallEventSink interface {
	CallEvent(key CallKey, event *esl.Event)
	CallClosed(key CallKey)
}

type LegInfo struct {
	ID             string     `json:"id"`
	State          string     `json:"state"`
	Direction      string     `json:"direction,omitempty"`
	Domain         string     `json:"domain,omitempty"`
	Extension      string     `json:"extension,omitempty"`
	Role           string     `json:"role,omitempty"`
	Trunk          string     `json:"trunk,omitempty"`
	Gateway        string     `json:"gateway,omitempty"`
	QueueAttemptID string     `json:"queue_attempt_id,omitempty"`
	QueueName      string     `json:"queue_name,omitempty"`
	RecordingID    string     `json:"recording_id,omitempty"`
	Primary        bool       `json:"primary,omitempty"`
	Held           bool       `json:"held,omitempty"`
	ForceClose     bool       `json:"force_close,omitempty"`
	StartedAt      time.Time  `json:"started_at"`
	AnsweredAt     *time.Time `json:"answered_at,omitempty"`
	BridgedAt      *time.Time `json:"bridged_at,omitempty"`
	HangupAt       *time.Time `json:"hangup_at,omitempty"`
	DestroyedAt    *time.Time `json:"destroyed_at,omitempty"`
	HangupCause    string     `json:"hangup_cause,omitempty"`
}

// CallInfo is an immutable point-in-time snapshot of a Call.
type CallInfo struct {
	ID          string     `json:"id"`
	Node        string     `json:"node"`
	State       string     `json:"state"`
	Caller      string     `json:"caller"`
	Callee      string     `json:"callee"`
	Domain      string     `json:"domain"`
	Direction   string     `json:"direction"`
	Legs        int32      `json:"legs"`
	ActiveLegs  int32      `json:"active_legs"`
	LegDetails  []LegInfo  `json:"leg_details,omitempty"`
	StartedAt   time.Time  `json:"started_at"`
	AnsweredAt  *time.Time `json:"answered_at,omitempty"`
	HangupAt    *time.Time `json:"hangup_at,omitempty"`
	HangupCause string     `json:"hangup_cause,omitempty"`
	EndReason   string     `json:"end_reason,omitempty"`
}

// HasBridgedLeg reports whether legID is in the bridged state in this
// snapshot. It is used to confirm that this specific connect target reached
// bridge, rather than relying on the whole Call being bridged.
func (info CallInfo) HasBridgedLeg(legID string) bool {
	if legID == "" {
		return false
	}
	for i := range info.LegDetails {
		if info.LegDetails[i].ID == legID {
			return info.LegDetails[i].State == string(LegBridged)
		}
	}
	return false
}
