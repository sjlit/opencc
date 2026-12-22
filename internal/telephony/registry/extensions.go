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
	domainPattern       = types.DomainPattern
	deviceNumberPattern = types.DeviceNumberPattern
)

type (
	CallKey = types.CallKey
	LegKey  = types.LegKey
)

func normalizeDomain(raw string) string { return domain.NormalizeDomain(raw) }

var (
	ErrDeviceBusy      = errors.New("device is busy")
	ErrDeviceInUse     = errors.New("device is already in use by another user")
	ErrUserBusy        = errors.New("user is busy")
	ErrInvalidArgument = types.ErrInvalidArgument
)

type DeviceState string

const (
	DeviceIdle     DeviceState = "idle"
	DeviceReserved DeviceState = "reserved"
	DeviceRinging  DeviceState = "ringing"
	DeviceTalking  DeviceState = "talking"
	DeviceHeld     DeviceState = "held"
)

const deviceReservationTTL = 60 * time.Second

// DeviceReservationTTL is the maximum time a reservation may exist before
// call control treats the device as free.
const DeviceReservationTTL = deviceReservationTTL

// DeviceKey scopes a device number to a domain. The same number may exist in
// different domains, including on the same FreeSWITCH node.
type DeviceKey struct {
	Domain string
	Number string
}

func NewDeviceKey(domain, number string) DeviceKey {
	return DeviceKey{
		Domain: normalizeDomain(domain),
		Number: strings.TrimSpace(number),
	}
}

// UserKey identifies one API user inside one domain.
type UserKey struct {
	Domain string
	UserID uint64
}

func NewUserKey(domain string, userID uint64) UserKey {
	return UserKey{Domain: normalizeDomain(domain), UserID: userID}
}

// DeviceCall is the active call currently associated with a device.
type DeviceCall struct {
	CallID    string    `json:"call_id"`
	Node      string    `json:"node"`
	Domain    string    `json:"domain,omitempty"`
	State     string    `json:"state"`
	Direction string    `json:"direction,omitempty"`
	Peer      string    `json:"peer,omitempty"`
	LegID     string    `json:"leg_id"`
	LegRole   string    `json:"leg_role,omitempty"`
	StartedAt time.Time `json:"started_at"`
}

// DeviceUser is the user currently logged into a device for ACD.
type DeviceUser struct {
	UserID   uint64   `json:"user_id"`
	ACDState AcdState `json:"acd_state"`
}

// Registration is the last SIP registration state reported by FreeSWITCH for
// one device. It is runtime state: it is not persisted and is rebuilt from
// sofia::register / sofia::unregister events after a restart.
type Registration struct {
	Registered   bool       `json:"registered"`
	Contact      string     `json:"contact,omitempty"`
	UserAgent    string     `json:"user_agent,omitempty"`
	Profile      string     `json:"profile,omitempty"`
	Registrar    string     `json:"registrar,omitempty"`
	NetworkIP    string     `json:"network_ip,omitempty"`
	NetworkPort  int        `json:"network_port,omitempty"`
	RegisteredAt *time.Time `json:"registered_at,omitempty"`
	ExpiresAt    *time.Time `json:"expires_at,omitempty"`

	lastSeen time.Time
}

// DeviceInfo is the public device state. A device has at most one active call.
type DeviceInfo struct {
	Domain       string       `json:"domain,omitempty"`
	Number       string       `json:"number"`
	State        string       `json:"state"`
	Registration Registration `json:"registration"`
	CurrentUser  *DeviceUser  `json:"current_user,omitempty"`
	Call         *DeviceCall  `json:"call,omitempty"`
}

// DeviceBinding links one device in one domain to one leg of a call.
type DeviceBinding struct {
	DeviceNumber string
	Domain       string
	CallKey      CallKey
	LegID        string
	LegIDs       map[LegKey]struct{}
	LegRole      string
	Direction    string
	Peer         string
	StartedAt    time.Time
	Reserved     bool
}

// DeviceRegistry is the internal device/agent state store owned by the
// telephony runtime Manager. External callers must go through Manager/DeviceAPI.
// device -> active call map, reservations, SIP registration, the device
// currently used by each ACD user, and the user's ACD availability.
type DeviceRegistry struct {
	mutex         sync.RWMutex
	byDevice      map[DeviceKey]DeviceBinding
	byLeg         map[LegKey]DeviceKey
	users         map[UserKey]*userRuntime
	registrations map[DeviceKey]Registration
	// deviceSessions and userSessions are kept in sync: a user is logged into
	// at most one device and a device hosts at most one user.
	deviceSessions map[DeviceKey]UserKey
	userSessions   map[UserKey]DeviceKey
	// registrationCleared keeps short-lived tombstones so a reconnect
	// reconciliation query that started before an unregister cannot resurrect
	// the registration with stale query data.
	registrationCleared map[DeviceKey]time.Time
	requireRegistration bool
}

const registrationTombstoneTTL = 10 * time.Minute

func NewDeviceRegistry() *DeviceRegistry {
	return &DeviceRegistry{
		byDevice:            make(map[DeviceKey]DeviceBinding),
		byLeg:               make(map[LegKey]DeviceKey),
		users:               make(map[UserKey]*userRuntime),
		registrations:       make(map[DeviceKey]Registration),
		deviceSessions:      make(map[DeviceKey]UserKey),
		userSessions:        make(map[UserKey]DeviceKey),
		registrationCleared: make(map[DeviceKey]time.Time),
	}
}

// SetRequireRegistration makes ACD availability depend on a live SIP
// registration. It is enabled by the application when an external registrar
// or edge is configured, or when a domain is served by multiple nodes.
func (r *DeviceRegistry) SetRequireRegistration(required bool) {
	if r == nil {
		return
	}
	r.mutex.Lock()
	r.requireRegistration = required
	r.mutex.Unlock()
}

func (r *DeviceRegistry) RegistrationRequired() bool {
	if r == nil {
		return false
	}
	r.mutex.RLock()
	defer r.mutex.RUnlock()
	return r.requireRegistration
}

// Bind associates a device with a leg. Re-binding the same call and leg is
// idempotent. A second active call for the same domain/device is rejected.
func (r *DeviceRegistry) Bind(binding DeviceBinding) error {
	binding.DeviceNumber = strings.TrimSpace(binding.DeviceNumber)
	binding.Domain = normalizeDomain(binding.Domain)
	binding.LegID = strings.TrimSpace(binding.LegID)
	if binding.DeviceNumber == "" || binding.Domain == "" || binding.LegID == "" || binding.CallKey.ID == "" {
		return ErrInvalidArgument
	}
	legKey := LegKey{Node: binding.CallKey.Node, ID: binding.LegID}
	if binding.LegIDs == nil {
		binding.LegIDs = make(map[LegKey]struct{}, 1)
	}
	binding.LegIDs[legKey] = struct{}{}
	key := NewDeviceKey(binding.Domain, binding.DeviceNumber)

	now := time.Now()
	r.mutex.Lock()
	defer r.mutex.Unlock()

	existing, ok := r.byDevice[key]
	if ok && existing.Reserved && now.Sub(existing.StartedAt) >= deviceReservationTTL {
		r.dropExpiredReservationLocked(key, existing, now)
		ok = false
	}
	if ok {
		if existing.Reserved {
			if existing.CallKey.ID != binding.CallKey.ID {
				return ErrDeviceBusy
			}
			if existing.CallKey.Node != "" && binding.CallKey.Node != "" && existing.CallKey.Node != binding.CallKey.Node {
				return ErrDeviceBusy
			}
			binding.StartedAt = existing.StartedAt
		} else if existing.CallKey == binding.CallKey {
			if existing.LegIDs == nil {
				existing.LegIDs = make(map[LegKey]struct{}, 1)
				existing.LegIDs[LegKey{Node: existing.CallKey.Node, ID: existing.LegID}] = struct{}{}
			}
			existing.LegIDs[legKey] = struct{}{}
			if existing.LegID != binding.LegID {
				r.byDevice[key] = existing
				r.byLeg[legKey] = key
				return nil
			}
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
			if binding.LegRole == "" {
				binding.LegRole = existing.LegRole
			}
			if binding.Direction == "" {
				binding.Direction = existing.Direction
			}
		} else {
			return ErrDeviceBusy
		}
	}
	r.byDevice[key] = binding
	for id := range binding.LegIDs {
		r.byLeg[id] = key
	}
	return nil
}

func (r *DeviceRegistry) Get(domain, number string) (DeviceBinding, bool) {
	key := NewDeviceKey(domain, number)
	if key.Number == "" || key.Domain == "" {
		return DeviceBinding{}, false
	}
	now := time.Now()
	r.mutex.RLock()
	binding, ok := r.byDevice[key]
	r.mutex.RUnlock()
	if !ok {
		return DeviceBinding{}, false
	}
	if binding.Reserved && now.Sub(binding.StartedAt) >= deviceReservationTTL {
		r.mutex.Lock()
		current, found := r.byDevice[key]
		if !found {
			r.mutex.Unlock()
			return DeviceBinding{}, false
		}
		if current.Reserved && now.Sub(current.StartedAt) >= deviceReservationTTL {
			r.dropExpiredReservationLocked(key, current, now)
			r.mutex.Unlock()
			return DeviceBinding{}, false
		}
		result := cloneBinding(current)
		r.mutex.Unlock()
		return result, true
	}
	return cloneBinding(binding), true
}

func cloneBinding(binding DeviceBinding) DeviceBinding {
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

// SetRegistration records the latest SIP registration for a device.
func (r *DeviceRegistry) SetRegistration(domain, number string, reg Registration) {
	key := NewDeviceKey(domain, number)
	if !domainPattern.MatchString(key.Domain) || !deviceNumberPattern.MatchString(key.Number) {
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
// `show registrations as json`.
func (r *DeviceRegistry) SetRegistrationFromSync(domain, number string, reg Registration, queryStarted time.Time) bool {
	key := NewDeviceKey(domain, number)
	if !domainPattern.MatchString(key.Domain) || !deviceNumberPattern.MatchString(key.Number) {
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

// ReconcileNodeRegistrations removes registrations for registrar that are
// absent from seen.
func (r *DeviceRegistry) ReconcileNodeRegistrations(registrar string, seen map[DeviceKey]struct{}, startedAt time.Time) int {
	registrar = strings.TrimSpace(registrar)
	if registrar == "" {
		return 0
	}
	now := time.Now()
	removed := 0
	r.mutex.Lock()
	defer r.mutex.Unlock()
	for key, reg := range r.registrations {
		if reg.Registrar != registrar {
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

func (r *DeviceRegistry) ClearRegistration(domain, number string) {
	key := NewDeviceKey(domain, number)
	if !domainPattern.MatchString(key.Domain) || !deviceNumberPattern.MatchString(key.Number) {
		return
	}
	now := time.Now()
	r.mutex.Lock()
	delete(r.registrations, key)
	if r.registrationCleared == nil {
		r.registrationCleared = make(map[DeviceKey]time.Time)
	}
	r.registrationCleared[key] = now
	r.pruneRegistrationClearedLocked(now)
	r.mutex.Unlock()
}

func (r *DeviceRegistry) SweepExpiredRegistrations(now time.Time) int {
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

func (r *DeviceRegistry) pruneRegistrationClearedLocked(now time.Time) {
	for key, clearedAt := range r.registrationCleared {
		if now.Sub(clearedAt) > registrationTombstoneTTL {
			delete(r.registrationCleared, key)
		}
	}
}

func (r *DeviceRegistry) Registration(domain, number string) (Registration, bool) {
	key := NewDeviceKey(domain, number)
	if !domainPattern.MatchString(key.Domain) || !deviceNumberPattern.MatchString(key.Number) {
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

func (r *DeviceRegistry) Busy(domain, number string) bool {
	_, ok := r.Get(domain, number)
	return ok
}

// TryReserve marks a device busy before the corresponding call exists.
func (r *DeviceRegistry) TryReserve(domain, number, callID, node string) error {
	domain = normalizeDomain(domain)
	number = strings.TrimSpace(number)
	callID = strings.TrimSpace(callID)
	node = strings.TrimSpace(node)
	if domain == "" || number == "" || callID == "" || node == "" {
		return ErrInvalidArgument
	}
	key := NewDeviceKey(domain, number)
	now := time.Now()
	r.mutex.Lock()
	defer r.mutex.Unlock()
	if binding, ok := r.byDevice[key]; ok {
		if binding.Reserved && now.Sub(binding.StartedAt) >= deviceReservationTTL {
			r.dropExpiredReservationLocked(key, binding, now)
		} else {
			return ErrDeviceBusy
		}
	}
	r.byDevice[key] = DeviceBinding{
		DeviceNumber: number,
		Domain:       domain,
		CallKey:      CallKey{Node: node, ID: callID},
		StartedAt:    now,
		Reserved:     true,
	}
	return nil
}

func (r *DeviceRegistry) ReleaseReservation(domain, number, callID string) {
	key := NewDeviceKey(domain, number)
	callID = strings.TrimSpace(callID)
	r.mutex.Lock()
	defer r.mutex.Unlock()
	binding, ok := r.byDevice[key]
	if ok && binding.Reserved && binding.CallKey.ID == callID {
		delete(r.byDevice, key)
	}
}

func (r *DeviceRegistry) pruneReservationsLockedAt(now time.Time) {
	for key, binding := range r.byDevice {
		if !binding.Reserved || now.Sub(binding.StartedAt) < deviceReservationTTL {
			continue
		}
		r.dropExpiredReservationLocked(key, binding, now)
	}
}

func (r *DeviceRegistry) dropExpiredReservationLocked(key DeviceKey, binding DeviceBinding, now time.Time) {
	current, ok := r.byDevice[key]
	if !ok || !current.Reserved || current.CallKey != binding.CallKey {
		return
	}
	delete(r.byDevice, key)
	for leg := range binding.LegIDs {
		if r.byLeg[leg] == key {
			delete(r.byLeg, leg)
		}
	}
	r.finishAssignmentForDeviceLocked(key, now, binding.CallKey, false)
}

func (r *DeviceRegistry) SweepExpiredReservations() int {
	now := time.Now()
	r.mutex.Lock()
	defer r.mutex.Unlock()
	before := len(r.byDevice)
	r.pruneReservationsLockedAt(now)
	return before - len(r.byDevice)
}

func (r *DeviceRegistry) ReleaseLeg(leg LegKey) {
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
	binding, ok := r.byDevice[key]
	if !ok {
		return
	}
	anchor := LegKey{Node: binding.CallKey.Node, ID: binding.LegID}
	removed := false
	if binding.LegIDs == nil {
		if anchor == leg {
			delete(r.byDevice, key)
			removed = true
		}
	} else {
		delete(binding.LegIDs, leg)
		if len(binding.LegIDs) == 0 {
			delete(r.byDevice, key)
			removed = true
		} else {
			if anchor == leg {
				for id := range binding.LegIDs {
					binding.LegID = id.ID
					break
				}
			}
			r.byDevice[key] = binding
		}
	}
	if removed {
		r.finishAssignmentForDeviceLocked(key, time.Now(), binding.CallKey, true)
	}
}

func (r *DeviceRegistry) ReleaseCall(key CallKey) {
	now := time.Now()
	r.mutex.Lock()
	defer r.mutex.Unlock()
	for deviceKey, binding := range r.byDevice {
		if binding.CallKey != key {
			continue
		}
		if binding.LegIDs == nil {
			legKey := LegKey{Node: binding.CallKey.Node, ID: binding.LegID}
			if r.byLeg[legKey] == deviceKey {
				delete(r.byLeg, legKey)
			}
		} else {
			for legKey := range binding.LegIDs {
				if r.byLeg[legKey] == deviceKey {
					delete(r.byLeg, legKey)
				}
			}
		}
		delete(r.byDevice, deviceKey)
		// Only count a missed call when an agent leg actually existed; a
		// still-reserved (not yet originated) offer does not count.
		r.finishAssignmentForDeviceLocked(deviceKey, now, key, !binding.Reserved)
	}
	// Fallback: assignments with no device binding have no leg-release
	// evidence, so they never count as missed here.
	for userKey, agent := range r.users {
		if agent.assignment != nil && agent.assignment.CallKey == key {
			r.finishAssignmentLocked(userKey, agent, now, key, false)
		}
	}
}

// ReleaseNode removes every call binding, reservation and assignment that
// belongs to node. It is used after all calls on the node have been closed by
// recovery; leftover reservations must not keep a device busy after cleanup.
func (r *DeviceRegistry) ReleaseNode(node string) {
	if r == nil || strings.TrimSpace(node) == "" {
		return
	}
	now := time.Now()
	r.mutex.Lock()
	defer r.mutex.Unlock()
	for deviceKey, binding := range r.byDevice {
		if binding.CallKey.Node != node {
			continue
		}
		if binding.LegIDs == nil {
			legKey := LegKey{Node: binding.CallKey.Node, ID: binding.LegID}
			if r.byLeg[legKey] == deviceKey {
				delete(r.byLeg, legKey)
			}
		} else {
			for legKey := range binding.LegIDs {
				if r.byLeg[legKey] == deviceKey {
					delete(r.byLeg, legKey)
				}
			}
		}
		delete(r.byDevice, deviceKey)
		r.finishAssignmentForDeviceLocked(deviceKey, now, binding.CallKey, false)
	}
	for legKey := range r.byLeg {
		if legKey.Node == node {
			delete(r.byLeg, legKey)
		}
	}
	for userKey, agent := range r.users {
		if agent.assignment != nil && agent.assignment.CallKey.Node == node {
			r.finishAssignmentLocked(userKey, agent, now, agent.assignment.CallKey, false)
		}
	}
}

// ClearNodeRegistrations drops registrations reported by node while the node
// is recovering. A fresh registration sync after cleanup repopulates only the
// devices that are still registered. The tombstones prevent an in-flight
// stale sync query from resurrecting them.
func (r *DeviceRegistry) ClearNodeRegistrations(node string) {
	if r == nil || strings.TrimSpace(node) == "" {
		return
	}
	now := time.Now()
	r.mutex.Lock()
	defer r.mutex.Unlock()
	for key, reg := range r.registrations {
		if reg.Registrar != node {
			continue
		}
		delete(r.registrations, key)
		if r.registrationCleared == nil {
			r.registrationCleared = make(map[DeviceKey]time.Time)
		}
		r.registrationCleared[key] = now
	}
	r.pruneRegistrationClearedLocked(now)
}

// ClearAllRegistrations drops every registration and records tombstones so an
// in-flight stale sync query cannot resurrect them. It is used during
// single-node recovery where the node is the only registrar.
func (r *DeviceRegistry) ClearAllRegistrations() {
	if r == nil {
		return
	}
	now := time.Now()
	r.mutex.Lock()
	defer r.mutex.Unlock()
	if r.registrationCleared == nil {
		r.registrationCleared = make(map[DeviceKey]time.Time)
	}
	for key := range r.registrations {
		delete(r.registrations, key)
		r.registrationCleared[key] = now
	}
	r.pruneRegistrationClearedLocked(now)
}

func (r *DeviceRegistry) finishAssignmentForDeviceLocked(deviceKey DeviceKey, now time.Time, key CallKey, legReleased bool) {
	userKey, ok := r.deviceSessions[deviceKey]
	if !ok {
		return
	}
	agent := r.users[userKey]
	if agent == nil || agent.assignment == nil || agent.assignment.CallKey != key {
		return
	}
	r.finishAssignmentLocked(userKey, agent, now, key, legReleased)
}

// DeviceInfo returns a runtime snapshot for one device.
func (r *DeviceRegistry) DeviceInfo(domain, number string) (DeviceInfo, bool) {
	domain = normalizeDomain(domain)
	number = strings.TrimSpace(number)
	key := NewDeviceKey(domain, number)
	now := time.Now()
	r.mutex.RLock()
	binding, bound := r.byDevice[key]
	reg, registered := r.registrations[key]
	userKey, hasUser := r.deviceSessions[key]
	r.mutex.RUnlock()
	if !bound && !registered && !hasUser {
		return DeviceInfo{}, false
	}
	info := DeviceInfo{Domain: domain, Number: number, State: string(DeviceIdle), Registration: reg}
	if hasUser {
		state := AcdStateLoggedOut
		r.mutex.RLock()
		if agent := r.users[userKey]; agent != nil {
			state = agent.state
		}
		r.mutex.RUnlock()
		info.CurrentUser = &DeviceUser{UserID: userKey.UserID, ACDState: state}
	}
	if bound {
		if binding.Reserved {
			info.State = string(DeviceReserved)
		} else {
			info.State = string(DeviceTalking)
			if r.bindingHeldLocked(binding) {
				info.State = string(DeviceHeld)
			}
		}
		call := &DeviceCall{
			CallID:    binding.CallKey.ID,
			Node:      binding.CallKey.Node,
			Domain:    binding.Domain,
			State:     info.State,
			Direction: binding.Direction,
			Peer:      binding.Peer,
			LegID:     binding.LegID,
			LegRole:   binding.LegRole,
			StartedAt: binding.StartedAt,
		}
		if call.State == string(DeviceReserved) {
			call.State = string(DeviceReserved)
		}
		info.Call = call
	}
	_ = now
	return info, true
}

func (r *DeviceRegistry) bindingHeldLocked(binding DeviceBinding) bool {
	return false
}

// DeviceByUser returns the device currently used by one user.
func (r *DeviceRegistry) DeviceByUser(domain string, userID uint64) (string, bool) {
	key := NewUserKey(domain, userID)
	r.mutex.RLock()
	defer r.mutex.RUnlock()
	deviceKey, ok := r.userSessions[key]
	return deviceKey.Number, ok
}

// UserByDevice returns the user currently logged into one device.
func (r *DeviceRegistry) UserByDevice(domain, number string) (DeviceUser, bool) {
	key := NewDeviceKey(domain, number)
	r.mutex.RLock()
	userKey, ok := r.deviceSessions[key]
	if !ok {
		r.mutex.RUnlock()
		return DeviceUser{}, false
	}
	state := AcdStateLoggedOut
	if agent := r.users[userKey]; agent != nil {
		state = agent.state
	}
	r.mutex.RUnlock()
	return DeviceUser{UserID: userKey.UserID, ACDState: state}, true
}
