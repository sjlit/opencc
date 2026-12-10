package registry

import (
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/sjlit/opencc/internal/telephony/domain"
	"github.com/sjlit/opencc/internal/telephony/types"
)

var (
	domainPattern    = types.DomainPattern
	extensionPattern = types.ExtensionPattern
)

type (
	CallKey = types.CallKey
	LegKey  = types.LegKey
)

func normalizeDomain(raw string) string { return domain.NormalizeDomain(raw) }

var ErrExtensionBusy = errors.New("extension is busy")

var ErrInvalidArgument = types.ErrInvalidArgument

type ExtensionState string

const (
	ExtensionIdle     ExtensionState = "idle"
	ExtensionReserved ExtensionState = "reserved"
	ExtensionRinging  ExtensionState = "ringing"
	ExtensionTalking  ExtensionState = "talking"
	ExtensionHeld     ExtensionState = "held"
)

const extensionReservationTTL = 60 * time.Second

// ExtensionReservationTTL is the maximum time a reservation may exist before
// call control treats the extension as free.
const ExtensionReservationTTL = extensionReservationTTL

// ExtensionKey scopes an extension to a domain. The same extension number may
// exist in different domains, including on the same FreeSWITCH node.
type ExtensionKey struct {
	Domain    string
	Extension string
}

func NewExtensionKey(domain, extension string) ExtensionKey {
	return ExtensionKey{
		Domain:    normalizeDomain(domain),
		Extension: strings.TrimSpace(extension),
	}
}

// ExtensionCall is the active call currently associated with an extension.
type ExtensionCall struct {
	CallID    string    `json:"call_id"`
	Node      string    `json:"node"`
	Domain    string    `json:"domain,omitempty"`
	State     string    `json:"state"`
	Direction string    `json:"direction,omitempty"`
	Peer      string    `json:"peer,omitempty"`
	LegID     string    `json:"leg_id"`
	Role      string    `json:"role,omitempty"`
	StartedAt time.Time `json:"started_at"`
}

// Registration is the last SIP registration state reported by FreeSWITCH for
// one extension. It is runtime state: it is not persisted and is rebuilt from
// sofia::register / sofia::unregister events after a restart.
type Registration struct {
	Registered   bool       `json:"registered"`
	Contact      string     `json:"contact,omitempty"`
	UserAgent    string     `json:"user_agent,omitempty"`
	Profile      string     `json:"profile,omitempty"`
	Node         string     `json:"node,omitempty"`
	NetworkIP    string     `json:"network_ip,omitempty"`
	NetworkPort  int        `json:"network_port,omitempty"`
	RegisteredAt *time.Time `json:"registered_at,omitempty"`
	ExpiresAt    *time.Time `json:"expires_at,omitempty"`

	// lastSeen is updated on every event or reconciliation upsert. It is used
	// to avoid deleting a registration that a live event refreshed while a
	// reconnect reconciliation query was in flight.
	lastSeen time.Time
}

// ExtensionInfo is the public extension state. An extension can have at most
// one active call; Call is nil while the extension is idle.
type ExtensionInfo struct {
	Extension    string         `json:"extension"`
	Domain       string         `json:"domain,omitempty"`
	State        string         `json:"state"`
	Registration Registration   `json:"registration"`
	Agent        *AgentInfo     `json:"agent,omitempty"`
	Call         *ExtensionCall `json:"call,omitempty"`
}

// ExtensionBinding links one extension in one domain to one leg of a call.
// The leg belongs to the extension; the peer leg is the other party.
type ExtensionBinding struct {
	Extension string
	Domain    string
	CallKey   CallKey
	LegID     string
	LegIDs    map[LegKey]struct{}
	Role      string
	Direction string
	Peer      string
	StartedAt time.Time
	Reserved  bool
}

// ExtensionRegistry is the single owner of per-device runtime state: the
// extension -> active call map, reservations, ACD agent availability, the
// current queue assignment and SIP registration state. It is intentionally
// separate from the Call Actor:
// the registry answers "is this device free for this purpose?" atomically
// before a call is originated or queued. ACD must never keep a second copy of
// these fields.
type ExtensionRegistry struct {
	mutex         sync.RWMutex
	byExtension   map[ExtensionKey]ExtensionBinding
	byLeg         map[LegKey]ExtensionKey
	agents        map[ExtensionKey]*agentRuntime
	registrations map[ExtensionKey]Registration
	// registrationCleared keeps short-lived tombstones so a reconnect
	// reconciliation query that started before an unregister cannot resurrect
	// the registration with stale query data.
	registrationCleared map[ExtensionKey]time.Time
	requireRegistration bool
}

const registrationTombstoneTTL = 10 * time.Minute

func NewExtensionRegistry() *ExtensionRegistry {
	return &ExtensionRegistry{
		byExtension:         make(map[ExtensionKey]ExtensionBinding),
		byLeg:               make(map[LegKey]ExtensionKey),
		agents:              make(map[ExtensionKey]*agentRuntime),
		registrations:       make(map[ExtensionKey]Registration),
		registrationCleared: make(map[ExtensionKey]time.Time),
	}
}

// SetRequireRegistration makes ACD availability depend on a live SIP
// registration. It is enabled by the application when an external registrar
// or edge is configured; the zero value keeps the legacy behavior for tests.
func (r *ExtensionRegistry) SetRequireRegistration(required bool) {
	if r == nil {
		return
	}
	r.mutex.Lock()
	r.requireRegistration = required
	r.mutex.Unlock()
}

// RegistrationRequired reports whether ACD availability requires a live SIP
// registration.
func (r *ExtensionRegistry) RegistrationRequired() bool {
	if r == nil {
		return false
	}
	r.mutex.RLock()
	defer r.mutex.RUnlock()
	return r.requireRegistration
}

// Bind associates an extension with a leg. Re-binding the same call and leg is
// idempotent. A second active call for the same domain/extension is rejected.
func (r *ExtensionRegistry) Bind(binding ExtensionBinding) error {
	binding.Extension = strings.TrimSpace(binding.Extension)
	binding.Domain = normalizeDomain(binding.Domain)
	binding.LegID = strings.TrimSpace(binding.LegID)
	if binding.Extension == "" || binding.Domain == "" || binding.LegID == "" || binding.CallKey.ID == "" {
		return ErrInvalidArgument
	}
	legKey := LegKey{Node: binding.CallKey.Node, ID: binding.LegID}
	if binding.LegIDs == nil {
		binding.LegIDs = make(map[LegKey]struct{}, 1)
	}
	binding.LegIDs[legKey] = struct{}{}
	key := NewExtensionKey(binding.Domain, binding.Extension)

	now := time.Now()
	r.mutex.Lock()
	defer r.mutex.Unlock()

	existing, ok := r.byExtension[key]
	if ok && existing.Reserved && now.Sub(existing.StartedAt) >= extensionReservationTTL {
		r.dropExpiredReservationLocked(key, existing, now)
		ok = false
	}
	if ok {
		if existing.Reserved {
			if existing.CallKey.ID != binding.CallKey.ID {
				return ErrExtensionBusy
			}
			if existing.CallKey.Node != "" && binding.CallKey.Node != "" && existing.CallKey.Node != binding.CallKey.Node {
				return ErrExtensionBusy
			}
			// Keep the reservation timestamp as the start of the allocation.
			binding.StartedAt = existing.StartedAt
		} else if existing.CallKey == binding.CallKey {
			// Some endpoints expose the same extension on more than one leg
			// of one call. Track every leg, but keep the first as the anchor.
			if existing.LegIDs == nil {
				existing.LegIDs = make(map[LegKey]struct{}, 1)
				existing.LegIDs[LegKey{Node: existing.CallKey.Node, ID: existing.LegID}] = struct{}{}
			}
			existing.LegIDs[legKey] = struct{}{}
			if existing.LegID != binding.LegID {
				r.byExtension[key] = existing
				r.byLeg[legKey] = key
				return nil
			}
			// The binding is refreshed by every call event; keep the original
			// start time and any metadata that a later event omitted.
			binding.StartedAt = existing.StartedAt
			for id := range existing.LegIDs {
				binding.LegIDs[id] = struct{}{}
			}
			if binding.Domain == "" {
				binding.Domain = existing.Domain
			}
			if binding.Peer == "" {
				binding.Peer = existing.Peer
			}
			if binding.Role == "" {
				binding.Role = existing.Role
			}
			if binding.Direction == "" {
				binding.Direction = existing.Direction
			}
		} else {
			return ErrExtensionBusy
		}
	}
	r.byExtension[key] = binding
	for id := range binding.LegIDs {
		r.byLeg[id] = key
	}
	return nil
}

func (r *ExtensionRegistry) Get(domain, extension string) (ExtensionBinding, bool) {
	key := NewExtensionKey(domain, extension)
	if key.Extension == "" || key.Domain == "" {
		return ExtensionBinding{}, false
	}
	now := time.Now()
	r.mutex.RLock()
	binding, ok := r.byExtension[key]
	r.mutex.RUnlock()
	if !ok {
		return ExtensionBinding{}, false
	}
	if binding.Reserved && now.Sub(binding.StartedAt) >= extensionReservationTTL {
		// Expired reservations are treated as free. Re-check under the write
		// lock: another goroutine may have rebound the extension between the
		// read lock and this point.
		r.mutex.Lock()
		current, found := r.byExtension[key]
		if !found {
			r.mutex.Unlock()
			return ExtensionBinding{}, false
		}
		if current.Reserved && now.Sub(current.StartedAt) >= extensionReservationTTL {
			r.dropExpiredReservationLocked(key, current, now)
			r.mutex.Unlock()
			return ExtensionBinding{}, false
		}
		result := cloneBinding(current)
		r.mutex.Unlock()
		return result, true
	}
	return cloneBinding(binding), true
}

// cloneBinding copies the leg set so callers cannot mutate registry state.
func cloneBinding(binding ExtensionBinding) ExtensionBinding {
	if binding.LegIDs == nil {
		return binding
	}
	legs := make(map[LegKey]struct{}, len(binding.LegIDs))
	for legID := range binding.LegIDs {
		legs[legID] = struct{}{}
	}
	binding.LegIDs = legs
	return binding
}

// SetRegistration records the latest SIP registration for an extension. The
// caller is responsible for filtering unregister/expire events first.
func (r *ExtensionRegistry) SetRegistration(domain, extension string, reg Registration) {
	key := NewExtensionKey(domain, extension)
	if !domainPattern.MatchString(key.Domain) || !extensionPattern.MatchString(key.Extension) {
		return
	}
	now := time.Now()
	reg.Registered = true
	if reg.RegisteredAt == nil {
		reg.RegisteredAt = &now
	}
	reg.lastSeen = now
	r.mutex.Lock()
	delete(r.registrationCleared, key)
	r.registrations[key] = reg
	r.mutex.Unlock()
}

// SetRegistrationFromSync applies one registration read from
// `show registrations as json`. It refuses to overwrite state that changed
// after the query started, so a concurrent unregister cannot be resurrected
// and a concurrent live registration keeps its fresher contact data.
func (r *ExtensionRegistry) SetRegistrationFromSync(domain, extension string, reg Registration, queryStarted time.Time) bool {
	key := NewExtensionKey(domain, extension)
	if !domainPattern.MatchString(key.Domain) || !extensionPattern.MatchString(key.Extension) {
		return false
	}
	now := time.Now()
	r.mutex.Lock()
	defer r.mutex.Unlock()
	if clearedAt, ok := r.registrationCleared[key]; ok {
		if clearedAt.After(queryStarted) {
			return false
		}
		delete(r.registrationCleared, key)
	}
	if existing, ok := r.registrations[key]; ok && existing.lastSeen.After(queryStarted) {
		return false
	}
	reg.Registered = true
	if reg.RegisteredAt == nil {
		reg.RegisteredAt = &now
	}
	reg.lastSeen = now
	r.registrations[key] = reg
	return true
}

// ReconcileNodeRegistrations removes registrations for node that are absent
// from seen. Entries refreshed after startedAt are left alone so a live
// registration event that races with the reconciliation query is not lost.
// It returns the number of removed entries.
func (r *ExtensionRegistry) ReconcileNodeRegistrations(node string, seen map[ExtensionKey]struct{}, startedAt time.Time) int {
	node = strings.TrimSpace(node)
	if node == "" {
		return 0
	}
	now := time.Now()
	removed := 0
	r.mutex.Lock()
	defer r.mutex.Unlock()
	for key, reg := range r.registrations {
		if reg.Node != node {
			continue
		}
		if _, ok := seen[key]; ok {
			continue
		}
		if !reg.lastSeen.IsZero() && reg.lastSeen.After(startedAt) {
			continue
		}
		if reg.ExpiresAt != nil && !now.Before(*reg.ExpiresAt) {
			delete(r.registrations, key)
			removed++
			continue
		}
		delete(r.registrations, key)
		removed++
	}
	return removed
}

// ClearRegistration removes the SIP registration state for an extension.
func (r *ExtensionRegistry) ClearRegistration(domain, extension string) {
	key := NewExtensionKey(domain, extension)
	if !domainPattern.MatchString(key.Domain) || !extensionPattern.MatchString(key.Extension) {
		return
	}
	now := time.Now()
	r.mutex.Lock()
	delete(r.registrations, key)
	if r.registrationCleared == nil {
		r.registrationCleared = make(map[ExtensionKey]time.Time)
	}
	r.registrationCleared[key] = now
	r.pruneRegistrationClearedLocked(now)
	r.mutex.Unlock()
}

// SweepExpiredRegistrations removes registrations whose expiry has passed.
// Agent availability already checks expiry lazily; the sweep keeps the
// registry from retaining dead entries indefinitely.
func (r *ExtensionRegistry) SweepExpiredRegistrations(now time.Time) int {
	if r == nil {
		return 0
	}
	removed := 0
	r.mutex.Lock()
	for key, reg := range r.registrations {
		if reg.ExpiresAt != nil && !now.Before(*reg.ExpiresAt) {
			delete(r.registrations, key)
			removed++
		}
	}
	r.mutex.Unlock()
	return removed
}

func (r *ExtensionRegistry) pruneRegistrationClearedLocked(now time.Time) {
	for key, clearedAt := range r.registrationCleared {
		if now.Sub(clearedAt) > registrationTombstoneTTL {
			delete(r.registrationCleared, key)
		}
	}
}

// Registration returns the current registration. Expired registrations are
// removed lazily on read, so a missed sofia::expire event cannot leave an
// extension permanently "registered".
func (r *ExtensionRegistry) Registration(domain, extension string) (Registration, bool) {
	key := NewExtensionKey(domain, extension)
	if !domainPattern.MatchString(key.Domain) || !extensionPattern.MatchString(key.Extension) {
		return Registration{}, false
	}
	now := time.Now()
	r.mutex.Lock()
	defer r.mutex.Unlock()
	reg, ok := r.registrations[key]
	if !ok {
		return Registration{}, false
	}
	if reg.ExpiresAt != nil && !now.Before(*reg.ExpiresAt) {
		delete(r.registrations, key)
		return Registration{}, false
	}
	return reg, true
}

func (r *ExtensionRegistry) Busy(domain, extension string) bool {
	_, ok := r.Get(domain, extension)
	return ok
}

// TryReserve marks an extension busy before the corresponding call exists.
// This closes the check-then-originate race for ACD and outbound originate.
// node is the intended FreeSWITCH node; a later CHANNEL_CREATE on another
// node must not consume the reservation.
func (r *ExtensionRegistry) TryReserve(domain, extension, callID, node string) error {
	domain = normalizeDomain(domain)
	extension = strings.TrimSpace(extension)
	callID = strings.TrimSpace(callID)
	node = strings.TrimSpace(node)
	if domain == "" || extension == "" || callID == "" || node == "" {
		return ErrInvalidArgument
	}
	key := NewExtensionKey(domain, extension)
	now := time.Now()
	r.mutex.Lock()
	defer r.mutex.Unlock()
	if binding, ok := r.byExtension[key]; ok {
		if binding.Reserved && now.Sub(binding.StartedAt) >= extensionReservationTTL {
			r.dropExpiredReservationLocked(key, binding, now)
		} else {
			return ErrExtensionBusy
		}
	}
	r.byExtension[key] = ExtensionBinding{
		Extension: extension,
		Domain:    domain,
		CallKey:   CallKey{Node: node, ID: callID},
		StartedAt: now,
		Reserved:  true,
	}
	return nil
}

func (r *ExtensionRegistry) ReleaseReservation(domain, extension, callID string) {
	key := NewExtensionKey(domain, extension)
	callID = strings.TrimSpace(callID)
	r.mutex.Lock()
	defer r.mutex.Unlock()
	binding, ok := r.byExtension[key]
	if ok && binding.Reserved && binding.CallKey.ID == callID {
		delete(r.byExtension, key)
	}
}

func (r *ExtensionRegistry) pruneReservationsLockedAt(now time.Time) {
	for key, binding := range r.byExtension {
		if !binding.Reserved || now.Sub(binding.StartedAt) < extensionReservationTTL {
			continue
		}
		r.dropExpiredReservationLocked(key, binding, now)
	}
}

// dropExpiredReservationLocked removes one expired reservation and finishes a
// matching ACD assignment. Callers must hold the write lock.
func (r *ExtensionRegistry) dropExpiredReservationLocked(key ExtensionKey, binding ExtensionBinding, now time.Time) {
	current, ok := r.byExtension[key]
	if !ok || !current.Reserved || current.CallKey != binding.CallKey {
		return
	}
	delete(r.byExtension, key)
	for leg := range binding.LegIDs {
		if r.byLeg[leg] == key {
			delete(r.byLeg, leg)
		}
	}
	agent := r.agents[key]
	if agent == nil || agent.assignment == nil || agent.assignment.CallKey.ID != binding.CallKey.ID {
		return
	}
	if agent.assignment.ConnectedAt.IsZero() {
		agent.assignment = nil
		agent.stats.Missed++
		agent.nextEligibleAt = now.Add(defaultAgentRetryDelay)
	}
}

// SweepExpiredReservations removes every expired reservation. It runs from a
// background loop so the event path never has to scan the whole registry.
func (r *ExtensionRegistry) SweepExpiredReservations() int {
	now := time.Now()
	r.mutex.Lock()
	defer r.mutex.Unlock()
	before := len(r.byExtension)
	r.pruneReservationsLockedAt(now)
	return before - len(r.byExtension)
}

// ReleaseLeg removes the binding for a leg. It is safe to call for legs that
// are not associated with an extension.
func (r *ExtensionRegistry) ReleaseLeg(leg LegKey) {
	leg.Node = strings.TrimSpace(leg.Node)
	leg.ID = strings.TrimSpace(leg.ID)
	if leg.ID == "" {
		return
	}
	r.mutex.Lock()
	defer r.mutex.Unlock()
	key, ok := r.byLeg[leg]
	if !ok {
		return
	}
	delete(r.byLeg, leg)
	binding, ok := r.byExtension[key]
	if !ok {
		return
	}
	anchor := LegKey{Node: binding.CallKey.Node, ID: binding.LegID}
	removed := false
	if binding.LegIDs == nil {
		if anchor == leg {
			delete(r.byExtension, key)
			removed = true
		}
	} else {
		delete(binding.LegIDs, leg)
		if len(binding.LegIDs) == 0 {
			delete(r.byExtension, key)
			removed = true
		} else {
			if anchor == leg {
				for id := range binding.LegIDs {
					binding.LegID = id.ID
					break
				}
			}
			r.byExtension[key] = binding
		}
	}
	if removed {
		if agent := r.agents[key]; agent != nil {
			r.finishAssignmentLocked(key, agent, time.Now(), binding.CallKey)
		}
	}
}

// ReleaseCall removes every extension binding for a closed call. It is a
// safety net for missed hangup/destroy events.
func (r *ExtensionRegistry) ReleaseCall(key CallKey) {
	now := time.Now()
	r.mutex.Lock()
	defer r.mutex.Unlock()
	for extKey, binding := range r.byExtension {
		if binding.CallKey != key {
			continue
		}
		if binding.LegIDs == nil {
			legKey := LegKey{Node: binding.CallKey.Node, ID: binding.LegID}
			if r.byLeg[legKey] == extKey {
				delete(r.byLeg, legKey)
			}
		} else {
			for legKey := range binding.LegIDs {
				if r.byLeg[legKey] == extKey {
					delete(r.byLeg, legKey)
				}
			}
		}
		delete(r.byExtension, extKey)
		if agent := r.agents[extKey]; agent != nil {
			r.finishAssignmentLocked(extKey, agent, now, key)
		}
	}
	// A reservation can disappear before the call is materialised; make sure
	// no agent assignment is left behind for a closed call.
	for extKey, agent := range r.agents {
		if agent.assignment != nil && agent.assignment.CallKey == key {
			r.finishAssignmentLocked(extKey, agent, now, key)
		}
	}
}
