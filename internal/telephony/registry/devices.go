package registry

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

var (
	ErrAgentNotFound      = errors.New("agent not found")
	ErrAgentNotLoggedIn   = errors.New("agent is not logged in")
	ErrAgentPaused        = errors.New("agent is paused")
	ErrAgentBusy          = errors.New("agent is busy")
	ErrAgentCooldown      = errors.New("agent is cooling down")
	ErrAgentWrapUp        = errors.New("agent is wrapping up")
	ErrAgentNotRegistered = errors.New("agent device is not registered")
	ErrAgentNodeMismatch  = errors.New("agent device is registered on another node")
	ErrAgentDeviceMissing = errors.New("agent has no current device")
)

// AcdState is the business availability of a user for ACD. It is separate
// from call binding: a user can be available while a direct (non-ACD) call is
// ringing on the device, or paused while the device is idle.
type AcdState string

const (
	AcdStateLoggedOut AcdState = "logged_out"
	AcdStateAvailable AcdState = "available"
	AcdStatePaused    AcdState = "paused"
	AcdStateWrapUp    AcdState = "wrap_up"
)

type AcdStats struct {
	Answered    uint64 `json:"answered"`
	Missed      uint64 `json:"missed"`
	TalkSeconds int64  `json:"talk_seconds"`
}

type AcdAssignmentInfo struct {
	QueueName    string     `json:"queue_name"`
	CallID       string     `json:"call_id"`
	Node         string     `json:"node,omitempty"`
	ConnectID    string     `json:"connect_id,omitempty"`
	DeviceNumber string     `json:"device_number,omitempty"`
	OfferedAt    time.Time  `json:"offered_at"`
	ConnectedAt  *time.Time `json:"connected_at,omitempty"`
}

// AgentView is a read-only projection of one user's ACD state. It is not a
// persisted entity: agent identity is user.role plus this runtime state.
type AgentView struct {
	UserID              uint64             `json:"user_id"`
	Domain              string             `json:"domain"`
	ACDState            AcdState           `json:"acd_state"`
	CurrentDeviceNumber string             `json:"current_device_number,omitempty"`
	Registered          bool               `json:"registered"`
	Registrar           string             `json:"registrar,omitempty"`
	PauseReason         string             `json:"pause_reason,omitempty"`
	StateSince          time.Time          `json:"state_since"`
	WrapUpUntil         *time.Time         `json:"wrap_up_until,omitempty"`
	NextEligibleAt      *time.Time         `json:"next_eligible_at,omitempty"`
	LastAssignedAt      *time.Time         `json:"last_assigned_at,omitempty"`
	LastCallEndedAt     *time.Time         `json:"last_call_ended_at,omitempty"`
	Assignment          *AcdAssignmentInfo `json:"assignment,omitempty"`
	Stats               AcdStats           `json:"stats"`
}

type AcdAssignment struct {
	QueueName    string
	CallKey      CallKey
	ConnectID    string
	DeviceNumber string
	OfferedAt    time.Time
	ConnectedAt  time.Time
	WrapUp       time.Duration
}

type AcquireRequest struct {
	QueueName string
	CallKey   CallKey
	WrapUp    time.Duration
}

type userRuntime struct {
	state          AcdState
	pauseReason    string
	since          time.Time
	wrapUpUntil    time.Time
	nextEligibleAt time.Time
	lastAssignedAt time.Time
	lastCallEnded  time.Time
	assignment     *AcdAssignment
	stats          AcdStats
}

const defaultAgentRetryDelay = 5 * time.Second

func agentKeyFor(domain string, userID uint64) (UserKey, error) {
	domain = normalizeDomain(domain)
	if domain == "" || userID == 0 {
		return UserKey{}, ErrInvalidArgument
	}
	return UserKey{Domain: domain, UserID: userID}, nil
}

func normalizeDeviceNumber(number string) (string, error) {
	number = strings.TrimSpace(number)
	if !deviceNumberPattern.MatchString(number) {
		return "", fmt.Errorf("%w: invalid device number", ErrInvalidArgument)
	}
	return number, nil
}

// AgentLogin logs a user into a device for ACD. If the user is already logged
// into another idle device, the session is moved. A device can host only one
// logged-in user at a time.
func (r *DeviceRegistry) AgentLogin(domain string, userID uint64, deviceNumber string) (AgentView, error) {
	userKey, err := agentKeyFor(domain, userID)
	if err != nil {
		return AgentView{}, err
	}
	number, err := normalizeDeviceNumber(deviceNumber)
	if err != nil {
		return AgentView{}, err
	}
	deviceKey := NewDeviceKey(userKey.Domain, number)
	now := time.Now()
	r.mutex.Lock()
	defer r.mutex.Unlock()

	if current, ok := r.deviceSessions[deviceKey]; ok && current != userKey {
		return AgentView{}, ErrDeviceInUse
	}
	if oldDevice, ok := r.userSessions[userKey]; ok && oldDevice != deviceKey {
		if binding, busy := r.byDevice[oldDevice]; busy {
			_ = binding
			return AgentView{}, ErrUserBusy
		}
		if agent := r.users[userKey]; agent != nil && agent.assignment != nil {
			return AgentView{}, ErrAgentBusy
		}
		delete(r.deviceSessions, oldDevice)
		delete(r.userSessions, userKey)
	}
	agent := r.users[userKey]
	if agent == nil {
		agent = &userRuntime{}
		r.users[userKey] = agent
	}
	if agent.state != AcdStateAvailable && agent.state != AcdStatePaused {
		agent.state = AcdStateAvailable
		agent.pauseReason = ""
		agent.since = now
	}
	if agent.since.IsZero() {
		agent.since = now
	}
	r.deviceSessions[deviceKey] = userKey
	r.userSessions[userKey] = deviceKey
	return r.agentViewLocked(userKey, agent, now), nil
}

// AgentLogout marks the user as unavailable for ACD. It refuses to change a
// user that still owns an assignment or an active call on the current device.
func (r *DeviceRegistry) AgentLogout(domain string, userID uint64) (AgentView, error) {
	userKey, err := agentKeyFor(domain, userID)
	if err != nil {
		return AgentView{}, err
	}
	now := time.Now()
	r.mutex.Lock()
	defer r.mutex.Unlock()
	agent := r.users[userKey]
	if agent == nil {
		return AgentView{}, ErrAgentNotFound
	}
	if agent.assignment != nil {
		return AgentView{}, ErrAgentBusy
	}
	if deviceKey, ok := r.userSessions[userKey]; ok {
		if _, busy := r.byDevice[deviceKey]; busy {
			return AgentView{}, ErrUserBusy
		}
		delete(r.deviceSessions, deviceKey)
		delete(r.userSessions, userKey)
	}
	agent.state = AcdStateLoggedOut
	agent.pauseReason = ""
	agent.wrapUpUntil = time.Time{}
	agent.nextEligibleAt = time.Time{}
	agent.since = now
	return r.agentViewLocked(userKey, agent, now), nil
}

// AgentPause stops ACD assignment without logging the user out.
func (r *DeviceRegistry) AgentPause(domain string, userID uint64, reason string) (AgentView, error) {
	userKey, err := agentKeyFor(domain, userID)
	if err != nil {
		return AgentView{}, err
	}
	reason = strings.TrimSpace(reason)
	if len(reason) > 128 {
		return AgentView{}, fmt.Errorf("%w: pause reason is too long", ErrInvalidArgument)
	}
	now := time.Now()
	r.mutex.Lock()
	defer r.mutex.Unlock()
	agent := r.users[userKey]
	if agent == nil || agent.state == AcdStateLoggedOut {
		return AgentView{}, ErrAgentNotLoggedIn
	}
	if agent.assignment != nil {
		return AgentView{}, ErrAgentBusy
	}
	if deviceKey, ok := r.userSessions[userKey]; ok {
		if _, busy := r.byDevice[deviceKey]; busy {
			return AgentView{}, ErrUserBusy
		}
	}
	agent.state = AcdStatePaused
	agent.pauseReason = reason
	agent.since = now
	return r.agentViewLocked(userKey, agent, now), nil
}

func (r *DeviceRegistry) AgentResume(domain string, userID uint64) (AgentView, error) {
	userKey, err := agentKeyFor(domain, userID)
	if err != nil {
		return AgentView{}, err
	}
	now := time.Now()
	r.mutex.Lock()
	defer r.mutex.Unlock()
	agent := r.users[userKey]
	if agent == nil {
		return AgentView{}, ErrAgentNotFound
	}
	if agent.state == AcdStateLoggedOut {
		return AgentView{}, ErrAgentNotLoggedIn
	}
	if agent.state != AcdStateAvailable {
		agent.state = AcdStateAvailable
		agent.pauseReason = ""
		agent.since = now
	}
	return r.agentViewLocked(userKey, agent, now), nil
}

func (r *DeviceRegistry) AgentInfo(domain string, userID uint64) (AgentView, bool) {
	userKey, err := agentKeyFor(domain, userID)
	if err != nil {
		return AgentView{}, false
	}
	now := time.Now()
	r.mutex.RLock()
	agent := r.users[userKey]
	if agent == nil {
		r.mutex.RUnlock()
		return AgentView{}, false
	}
	view := r.agentViewLocked(userKey, agent, now)
	r.mutex.RUnlock()
	return view, true
}

func (r *DeviceRegistry) Agents(domain string) []AgentView {
	domain = normalizeDomain(domain)
	now := time.Now()
	r.mutex.RLock()
	defer r.mutex.RUnlock()
	result := make([]AgentView, 0, len(r.users))
	for key, agent := range r.users {
		if key.Domain != domain {
			continue
		}
		result = append(result, r.agentViewLocked(key, agent, now))
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].UserID < result[j].UserID
	})
	return result
}

// AgentAvailable reports whether the user can receive an ACD call on node.
// A user with no current device is never available. When node is non-empty,
// the device registration must match that node (if the registrar is known).
func (r *DeviceRegistry) AgentAvailable(domain string, userID uint64, node string) bool {
	userKey, err := agentKeyFor(domain, userID)
	if err != nil {
		return false
	}
	node = strings.TrimSpace(node)
	now := time.Now()
	r.mutex.RLock()
	defer r.mutex.RUnlock()
	return r.agentAvailableLocked(userKey, now, node)
}

func (r *DeviceRegistry) agentAvailableLocked(userKey UserKey, now time.Time, node string) bool {
	agent := r.users[userKey]
	if agent == nil || agent.state != AcdStateAvailable {
		return false
	}
	if agent.assignment != nil || now.Before(agent.wrapUpUntil) || now.Before(agent.nextEligibleAt) {
		return false
	}
	deviceKey, ok := r.userSessions[userKey]
	if !ok {
		return false
	}
	if _, busy := r.byDevice[deviceKey]; busy {
		return false
	}
	reg, ok := r.registrations[deviceKey]
	if !ok || !reg.Registered || (reg.ExpiresAt != nil && !now.Before(*reg.ExpiresAt)) {
		if r.requireRegistration {
			return false
		}
	} else if node != "" && reg.Registrar != "" && reg.Registrar != node {
		return false
	}
	return true
}

// TryAcquireForACD atomically checks the user and device state and creates one
// device reservation plus one user assignment.
func (r *DeviceRegistry) TryAcquireForACD(domain string, userID uint64, req AcquireRequest) (AgentView, error) {
	userKey, err := agentKeyFor(domain, userID)
	if err != nil {
		return AgentView{}, err
	}
	if req.CallKey.ID == "" || req.CallKey.Node == "" {
		return AgentView{}, fmt.Errorf("%w: missing call", ErrInvalidArgument)
	}
	if req.WrapUp < 0 {
		req.WrapUp = 0
	}
	if req.WrapUp > 5*time.Minute {
		req.WrapUp = 5 * time.Minute
	}
	now := time.Now()
	r.mutex.Lock()
	defer r.mutex.Unlock()
	if binding, ok := r.byDevice[NewDeviceKey(userKey.Domain, deviceNumberOf(userKey, r))]; ok && binding.Reserved && now.Sub(binding.StartedAt) >= deviceReservationTTL {
		r.dropExpiredReservationLocked(NewDeviceKey(userKey.Domain, deviceNumberOf(userKey, r)), binding, now)
	}
	agent := r.users[userKey]
	if agent == nil {
		return AgentView{}, ErrAgentNotFound
	}
	switch agent.state {
	case AcdStateLoggedOut:
		return AgentView{}, ErrAgentNotLoggedIn
	case AcdStatePaused:
		return AgentView{}, ErrAgentPaused
	}
	deviceKey, ok := r.userSessions[userKey]
	if !ok {
		return AgentView{}, ErrAgentDeviceMissing
	}
	if agent.assignment != nil {
		return AgentView{}, ErrAgentBusy
	}
	if now.Before(agent.wrapUpUntil) {
		return AgentView{}, ErrAgentWrapUp
	}
	if now.Before(agent.nextEligibleAt) {
		return AgentView{}, ErrAgentCooldown
	}
	if _, busy := r.byDevice[deviceKey]; busy {
		return AgentView{}, ErrDeviceBusy
	}
	if !r.registrationValidLocked(deviceKey, now, req.CallKey.Node) {
		return AgentView{}, ErrAgentNotRegistered
	}
	r.byDevice[deviceKey] = DeviceBinding{
		DeviceNumber: deviceKey.Number,
		Domain:       deviceKey.Domain,
		CallKey:      req.CallKey,
		StartedAt:    now,
		Reserved:     true,
	}
	agent.assignment = &AcdAssignment{
		QueueName:    strings.TrimSpace(req.QueueName),
		CallKey:      req.CallKey,
		DeviceNumber: deviceKey.Number,
		OfferedAt:    now,
		WrapUp:       req.WrapUp,
	}
	agent.lastAssignedAt = now
	return r.agentViewLocked(userKey, agent, now), nil
}

func deviceNumberOf(key UserKey, r *DeviceRegistry) string {
	if deviceKey, ok := r.userSessions[key]; ok {
		return deviceKey.Number
	}
	return ""
}

func (r *DeviceRegistry) registrationValidLocked(deviceKey DeviceKey, now time.Time, node string) bool {
	reg, ok := r.registrations[deviceKey]
	if !ok || !reg.Registered || (reg.ExpiresAt != nil && !now.Before(*reg.ExpiresAt)) {
		return !r.requireRegistration
	}
	if node != "" && reg.Registrar != "" && reg.Registrar != node {
		return false
	}
	return true
}

func (r *DeviceRegistry) MarkConnected(domain string, userID uint64, callKey CallKey) {
	userKey, err := agentKeyFor(domain, userID)
	if err != nil {
		return
	}
	now := time.Now()
	r.mutex.Lock()
	defer r.mutex.Unlock()
	agent := r.users[userKey]
	if agent == nil || agent.assignment == nil || agent.assignment.CallKey != callKey {
		return
	}
	if agent.assignment.ConnectedAt.IsZero() {
		agent.assignment.ConnectedAt = now
		agent.stats.Answered++
		agent.nextEligibleAt = time.Time{}
	}
}

func (r *DeviceRegistry) SetConnectID(domain string, userID uint64, callKey CallKey, connectID string) {
	userKey, err := agentKeyFor(domain, userID)
	if err != nil {
		return
	}
	r.mutex.Lock()
	defer r.mutex.Unlock()
	agent := r.users[userKey]
	if agent == nil || agent.assignment == nil || agent.assignment.CallKey != callKey {
		return
	}
	agent.assignment.ConnectID = strings.TrimSpace(connectID)
}

func (r *DeviceRegistry) ReleaseOffer(domain string, userID uint64, callKey CallKey, retryDelay time.Duration, missed bool) {
	userKey, err := agentKeyFor(domain, userID)
	if err != nil {
		return
	}
	now := time.Now()
	if retryDelay <= 0 {
		retryDelay = defaultAgentRetryDelay
	}
	r.mutex.Lock()
	defer r.mutex.Unlock()
	agent := r.users[userKey]
	if agent == nil || agent.assignment == nil || agent.assignment.CallKey != callKey {
		return
	}
	if !agent.assignment.ConnectedAt.IsZero() {
		return
	}
	agent.assignment = nil
	if missed {
		agent.stats.Missed++
		agent.nextEligibleAt = now.Add(retryDelay)
	}
	if deviceKey, ok := r.userSessions[userKey]; ok {
		if binding, busy := r.byDevice[deviceKey]; busy && binding.Reserved && binding.CallKey == callKey {
			delete(r.byDevice, deviceKey)
		}
	}
}

func (r *DeviceRegistry) finishAssignmentLocked(userKey UserKey, agent *userRuntime, now time.Time, key CallKey, connected bool) {
	if agent.assignment == nil || agent.assignment.CallKey != key {
		return
	}
	if !agent.assignment.ConnectedAt.IsZero() {
		agent.stats.TalkSeconds += int64(now.Sub(agent.assignment.ConnectedAt) / time.Second)
		agent.lastCallEnded = now
		if agent.assignment.WrapUp > 0 {
			agent.wrapUpUntil = now.Add(agent.assignment.WrapUp)
		}
		_ = connected
	} else if connected {
		agent.stats.Missed++
	}
	agent.assignment = nil
}

func (r *DeviceRegistry) agentViewLocked(userKey UserKey, agent *userRuntime, now time.Time) AgentView {
	view := AgentView{
		UserID:     userKey.UserID,
		Domain:     userKey.Domain,
		ACDState:   agent.state,
		StateSince: agent.since,
		Stats:      agent.stats,
	}
	if deviceKey, ok := r.userSessions[userKey]; ok {
		view.CurrentDeviceNumber = deviceKey.Number
		if reg, ok := r.registrations[deviceKey]; ok && reg.Registered &&
			(reg.ExpiresAt == nil || now.Before(*reg.ExpiresAt)) {
			view.Registered = true
			view.Registrar = reg.Registrar
		}
	}
	if agent.pauseReason != "" {
		view.PauseReason = agent.pauseReason
	}
	if agent.state == AcdStateAvailable && now.Before(agent.wrapUpUntil) {
		view.ACDState = AcdStateWrapUp
		until := agent.wrapUpUntil
		view.WrapUpUntil = &until
	}
	if now.Before(agent.nextEligibleAt) {
		next := agent.nextEligibleAt
		view.NextEligibleAt = &next
	}
	if !agent.lastAssignedAt.IsZero() {
		last := agent.lastAssignedAt
		view.LastAssignedAt = &last
	}
	if !agent.lastCallEnded.IsZero() {
		last := agent.lastCallEnded
		view.LastCallEndedAt = &last
	}
	if agent.assignment != nil {
		assignment := &AcdAssignmentInfo{
			QueueName:    agent.assignment.QueueName,
			CallID:       agent.assignment.CallKey.ID,
			Node:         agent.assignment.CallKey.Node,
			ConnectID:    agent.assignment.ConnectID,
			DeviceNumber: agent.assignment.DeviceNumber,
			OfferedAt:    agent.assignment.OfferedAt,
		}
		if !agent.assignment.ConnectedAt.IsZero() {
			connected := agent.assignment.ConnectedAt
			assignment.ConnectedAt = &connected
		}
		view.Assignment = assignment
	}
	return view
}
