// Package events defines the transport-neutral event contract published by
// opencc core modules and consumed by the push hub. It does not depend on
// telephony, ACD or store packages so it can be imported by producers and
// broker adapters alike.
package events

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"

	tenantdomain "github.com/sjlit/opencc/internal/domain"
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

var (
	ErrBrokerClosed = errors.New("events broker closed")
	ErrInvalidEvent = errors.New("invalid event")
)

// Event is the immutable envelope published to a Broker and delivered to push
// clients. Data holds the JSON encoded payload.
type Event struct {
	ID     string          `json:"id"`
	Type   string          `json:"type"`
	Time   time.Time       `json:"ts"`
	Domain string          `json:"domain"`
	Data   json.RawMessage `json:"data"`
}

// NewEvent builds an event with a fresh ID and UTC timestamp.
func NewEvent(eventType, domain string, payload any) (Event, error) {
	if strings.TrimSpace(eventType) == "" {
		return Event{}, ErrInvalidEvent
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return Event{}, err
	}
	return Event{
		ID:     uuid.NewString(),
		Type:   eventType,
		Time:   time.Now().UTC(),
		Domain: NormalizeDomain(domain),
		Data:   data,
	}, nil
}

// NormalizeDomain applies the same minimal normalization used by the HTTP
// API: trim whitespace and lowercase. It intentionally does not validate the
// domain syntax; producers and tickets already carry validated domains.
func NormalizeDomain(domain string) string {
	return tenantdomain.Normalize(domain)
}

// Selector restricts the events delivered to a Broker subscription. Empty
// Domain or Types values mean "match all".
type Selector struct {
	Domain string
	Types  []string
}

func (s Selector) match(event Event) bool {
	if s.Domain != "" && NormalizeDomain(s.Domain) != NormalizeDomain(event.Domain) {
		return false
	}
	if len(s.Types) == 0 {
		return true
	}
	for _, pattern := range s.Types {
		if MatchType(pattern, event.Type) {
			return true
		}
	}
	return false
}

// MatchType reports whether an event type matches a subscription pattern.
// Patterns may be exact names or a trailing ".*" / bare "*" wildcard.
func MatchType(pattern, eventType string) bool {
	pattern = strings.TrimSpace(pattern)
	eventType = strings.TrimSpace(eventType)
	if pattern == "" || eventType == "" {
		return false
	}
	if pattern == "*" {
		return true
	}
	if strings.HasSuffix(pattern, ".*") {
		return strings.HasPrefix(eventType, strings.TrimSuffix(pattern, "*"))
	}
	return pattern == eventType
}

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

// Subscription is a Broker subscription handle.
type Subscription interface {
	Close() error
}

// Handler receives events from a Broker. The Broker invokes handlers
// sequentially from its dispatch goroutine; handlers must not block.
type Handler func(Event)

// Publisher is the producer-side subset of Broker.
type Publisher interface {
	Publish(ctx context.Context, event Event) error
}

// Broker is the event bus abstraction. Business producers publish here and
// the push hub consumes events. The first implementation is in-memory; future
// Redis/NATS adapters implement the same interface without changing callers.
type Broker interface {
	Publisher
	Subscribe(ctx context.Context, selector Selector, handler Handler) (Subscription, error)
	Close() error
}
