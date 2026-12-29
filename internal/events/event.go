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

	"github.com/sjlit/opencc/internal/tenant"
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
	return tenant.Normalize(domain)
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
