// Package types contains the value types and shared errors used by the
// telephony subpackages. The root telephony package re-exports them so callers
// keep a single stable import path.
package types

import (
	"errors"
	"regexp"
	"time"

	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/queue"
	"github.com/sjlit/opencc/internal/tenant"
)

var (
	ErrInvalidArgument    = queue.ErrInvalidArgument
	ErrCallNotFound       = errors.New("call not found")
	ErrCallNotActive      = errors.New("call has no active legs")
	ErrNodeUnavailable    = errors.New("esl node is not available")
	ErrNoActiveCall       = errors.New("device has no active call")
	ErrLegNotFound        = errors.New("leg not found")
	ErrLegNotActive       = errors.New("leg is not active")
	ErrCallNotBridged     = errors.New("call leg is not bridged")
	ErrDeviceStateChanged = errors.New("device binding changed during command")
)

// Shared validation patterns. They are exported so the registry, control and
// call packages validate the same SIP/domain shapes.
var (
	DomainPattern       = tenant.Pattern
	DeviceNumberPattern = regexp.MustCompile(`^[A-Za-z0-9_+*#.\-]{1,64}$`)
	LegIDPattern        = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	TargetPattern       = regexp.MustCompile(`^[A-Za-z0-9_+*#@.\-]+$`)
	ContextPattern      = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	HangupCausePattern  = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	VarKeyPattern       = regexp.MustCompile(`^[A-Za-z0-9_]+$`)
	CallerIDPattern     = regexp.MustCompile(`^[A-Za-z0-9_+.\-]+$`)
	// CallerNamePattern is the caller name accepted on originate commands. The
	// name travels inside the comma-separated variable list, so separators,
	// braces and control characters are rejected.
	CallerNamePattern = regexp.MustCompile(`^[^\x00-\x1f\x7f,{}=]{1,128}$`)
	EndpointPattern   = regexp.MustCompile(`^[A-Za-z0-9_./:@+\-*#]+$`)
	// DTMFDigitsPattern is what uuid_send_dtmf accepts as a digit string.
	DTMFDigitsPattern = regexp.MustCompile(`^[0-9A-D*#]{1,32}$`)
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
// they are called after a Runtime state transaction commits.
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

// CallClosedReasonSink is an optional extension for sinks that need the final
// Call end reason. It lets ACD distinguish a node reconnect from a caller
// hangup without changing the base CallEventSink contract.
type CallClosedReasonSink interface {
	CallEventSink
	CallClosedWithReason(key CallKey, reason string)
}

// LegInfo is the snapshot of one call leg. DeviceNumber and UserID are empty
// for legs that do not belong to an internal device (trunks, IVR legs, etc.).
type LegInfo struct {
	LegID          string     `json:"leg_id"`
	State          string     `json:"state"`
	Direction      string     `json:"direction,omitempty"`
	Domain         string     `json:"domain,omitempty"`
	DeviceNumber   string     `json:"device_number,omitempty"`
	UserID         uint64     `json:"user_id,omitempty"`
	Username       string     `json:"username,omitempty"`
	LegRole        string     `json:"leg_role,omitempty"`
	TrunkName      string     `json:"trunk_name,omitempty"`
	GatewayName    string     `json:"gateway_name,omitempty"`
	QueueAttemptID string     `json:"queue_attempt_id,omitempty"`
	QueueName      string     `json:"queue_name,omitempty"`
	RecordingID    string     `json:"recording_id,omitempty"`
	Primary        bool       `json:"primary,omitempty"`
	Held           bool       `json:"held,omitempty"`
	Muted          bool       `json:"muted,omitempty"`
	BridgedToLegID string     `json:"bridged_to_leg_id,omitempty"`
	ForceClosed    bool       `json:"force_closed,omitempty"`
	StartedAt      time.Time  `json:"started_at"`
	AnsweredAt     *time.Time `json:"answered_at,omitempty"`
	BridgedAt      *time.Time `json:"bridged_at,omitempty"`
	HangupAt       *time.Time `json:"hangup_at,omitempty"`
	DestroyedAt    *time.Time `json:"destroyed_at,omitempty"`
	HangupCause    string     `json:"hangup_cause,omitempty"`
}

// CallInfo is an immutable point-in-time snapshot of a Call.
type CallInfo struct {
	CallID         string     `json:"call_id"`
	Node           string     `json:"node"`
	State          string     `json:"state"`
	Caller         string     `json:"caller"`
	Callee         string     `json:"callee"`
	Domain         string     `json:"domain"`
	Direction      string     `json:"direction"`
	LegCount       int32      `json:"leg_count"`
	ActiveLegCount int32      `json:"active_leg_count"`
	Legs           []LegInfo  `json:"legs,omitempty"`
	StartedAt      time.Time  `json:"started_at"`
	AnsweredAt     *time.Time `json:"answered_at,omitempty"`
	HangupAt       *time.Time `json:"hangup_at,omitempty"`
	HangupCause    string     `json:"hangup_cause,omitempty"`
	EndReason      string     `json:"end_reason,omitempty"`
}

// Leg returns the leg with the given ID from the snapshot.
func (info CallInfo) Leg(legID string) (*LegInfo, bool) {
	if legID == "" {
		return nil, false
	}
	for i := range info.Legs {
		if info.Legs[i].LegID == legID {
			return &info.Legs[i], true
		}
	}
	return nil, false
}

// BridgePeer returns the leg currently paired with legID, if any.
func (info CallInfo) BridgePeer(legID string) (*LegInfo, bool) {
	leg, ok := info.Leg(legID)
	if !ok || leg.BridgedToLegID == "" {
		return nil, false
	}
	return info.Leg(leg.BridgedToLegID)
}

// HasBridgedLeg reports whether legID is in the bridged state in this
// snapshot. It is used to confirm that this specific connect target reached
// bridge, rather than relying on the whole Call being bridged.
func (info CallInfo) HasBridgedLeg(legID string) bool {
	if legID == "" {
		return false
	}
	for i := range info.Legs {
		if info.Legs[i].LegID == legID {
			return info.Legs[i].State == string(LegBridged)
		}
	}
	return false
}
