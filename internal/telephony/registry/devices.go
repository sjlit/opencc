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
	ErrAgentNotRegistered = errors.New("agent is not registered")
)

// AgentState is the business availability of a device used by ACD. It is
// deliberately separate from the telephony binding: an agent can be available
// while a direct (non-ACD) call is ringing, or paused while the extension is
// idle.
type AgentState string

const (
	AgentLoggedOut AgentState = "logged_out"
	AgentAvailable AgentState = "available"
	AgentPaused    AgentState = "paused"
	// AgentWrapUp is a derived state. The registry stores WrapUpUntil and
	// reports wrap_up until that time has passed; it is never assigned
	// directly as a persistent state.
	AgentWrapUp AgentState = "wrap_up"
)

type AgentStats struct {
	Answered    uint64 `json:"answered"`
	Missed      uint64 `json:"missed"`
	TalkSeconds int64  `json:"talk_seconds"`
}

type AgentAssignmentInfo struct {
	Queue       string     `json:"queue"`
	CallID      string     `json:"call_id"`
	Node        string     `json:"node,omitempty"`
	ConnectID   string     `json:"connect_id,omitempty"`
	OfferedAt   time.Time  `json:"offered_at"`
	ConnectedAt *time.Time `json:"connected_at,omitempty"`
}

type AgentInfo struct {
	Domain         string               `json:"domain"`
	Extension      string               `json:"extension"`
	State          AgentState           `json:"state"`
	Registered     bool                 `json:"registered"`
	Registrar      string               `json:"registrar,omitempty"`
	PauseReason    string               `json:"pause_reason,omitempty"`
	Since          time.Time            `json:"since"`
	WrapUpUntil    *time.Time           `json:"wrap_up_until,omitempty"`
	NextEligibleAt *time.Time           `json:"next_eligible_at,omitempty"`
	LastAssignedAt *time.Time           `json:"last_assigned_at,omitempty"`
	LastCallEnded  *time.Time           `json:"last_call_ended_at,omitempty"`
	Assignment     *AgentAssignmentInfo `json:"assignment,omitempty"`
	Stats          AgentStats           `json:"stats"`
}

type AgentAssignment struct {
	Queue       string
	CallKey     CallKey
	ConnectID   string
	OfferedAt   time.Time
	ConnectedAt time.Time
	WrapUp      time.Duration
}

type AcquireRequest struct {
	Queue   string
	CallKey CallKey
	WrapUp  time.Duration
}

type agentRuntime struct {
	state          AgentState
	pauseReason    string
	since          time.Time
	wrapUpUntil    time.Time
	nextEligibleAt time.Time
	lastAssignedAt time.Time
	lastCallEnded  time.Time
	assignment     *AgentAssignment
	stats          AgentStats
}

// defaultAgentRetryDelay is used when an unconnected offer disappears through
// a leg hangup before ACD can report the failure (for example, an agent leg
// hangs up while the caller leg stays up). It prevents an immediate re-offer.
const defaultAgentRetryDelay = 5 * time.Second

// DeviceRegistry is an alias for the expanded extension registry. The runtime
// state for a device is still owned by ExtensionRegistry; the alias makes the
// intended ownership explicit while existing call-control code keeps working.
type DeviceRegistry = ExtensionRegistry

func NewDeviceRegistry() *DeviceRegistry {
	return NewExtensionRegistry()
}

// Login marks a device as a logged-in ACD agent. Logging in while paused keeps
// the paused state; logging in during a direct call is allowed and the device
// becomes available when the call ends.
func (r *ExtensionRegistry) Login(domain, extension string) (AgentInfo, error) {
	key, err := agentKeyFor(domain, extension)
	if err != nil {
		return AgentInfo{}, err
	}
	now := time.Now()
	r.mutex.Lock()
	defer r.mutex.Unlock()
	agent := r.agents[key]
	if agent == nil {
		agent = &agentRuntime{}
		r.agents[key] = agent
	}
	if agent.state != AgentAvailable && agent.state != AgentPaused {
		agent.state = AgentAvailable
		agent.pauseReason = ""
		agent.since = now
	}
	if agent.since.IsZero() {
		agent.since = now
	}
	return r.agentInfoLocked(key, now), nil
}

// Logout marks the agent as unavailable for ACD. It refuses to change an agent
// that still owns a reservation or an active call; the caller should cancel the
// offer or wait for the call to finish first.
func (r *ExtensionRegistry) Logout(domain, extension string) (AgentInfo, error) {
	key, err := agentKeyFor(domain, extension)
	if err != nil {
		return AgentInfo{}, err
	}
	now := time.Now()
	r.mutex.Lock()
	defer r.mutex.Unlock()
	agent := r.agents[key]
	if agent == nil {
		return AgentInfo{}, ErrAgentNotFound
	}
	if agent.assignment != nil {
		return AgentInfo{}, ErrAgentBusy
	}
	if _, busy := r.byExtension[key]; busy {
		return AgentInfo{}, ErrAgentBusy
	}
	agent.state = AgentLoggedOut
	agent.pauseReason = ""
	agent.wrapUpUntil = time.Time{}
	agent.nextEligibleAt = time.Time{}
	agent.since = now
	return r.agentInfoLocked(key, now), nil
}

// Pause stops ACD assignment without logging the agent out. It does not block
// direct transfers or inbound calls; use a separate DND flag for that policy.
func (r *ExtensionRegistry) Pause(domain, extension, reason string) (AgentInfo, error) {
	key, err := agentKeyFor(domain, extension)
	if err != nil {
		return AgentInfo{}, err
	}
	reason = strings.TrimSpace(reason)
	if len(reason) > 128 {
		return AgentInfo{}, fmt.Errorf("%w: pause reason is too long", ErrInvalidArgument)
	}
	now := time.Now()
	r.mutex.Lock()
	defer r.mutex.Unlock()
	agent := r.agents[key]
	if agent == nil || agent.state == AgentLoggedOut {
		return AgentInfo{}, ErrAgentNotLoggedIn
	}
	if agent.assignment != nil {
		return AgentInfo{}, ErrAgentBusy
	}
	if _, busy := r.byExtension[key]; busy {
		return AgentInfo{}, ErrAgentBusy
	}
	agent.state = AgentPaused
	agent.pauseReason = reason
	agent.since = now
	return r.agentInfoLocked(key, now), nil
}

func (r *ExtensionRegistry) Resume(domain, extension string) (AgentInfo, error) {
	key, err := agentKeyFor(domain, extension)
	if err != nil {
		return AgentInfo{}, err
	}
	now := time.Now()
	r.mutex.Lock()
	defer r.mutex.Unlock()
	agent := r.agents[key]
	if agent == nil {
		return AgentInfo{}, ErrAgentNotFound
	}
	if agent.state == AgentLoggedOut {
		return AgentInfo{}, ErrAgentNotLoggedIn
	}
	if agent.state != AgentAvailable {
		agent.state = AgentAvailable
		agent.pauseReason = ""
		agent.since = now
	}
	return r.agentInfoLocked(key, now), nil
}

func (r *ExtensionRegistry) AgentInfo(domain, extension string) (AgentInfo, bool) {
	key, err := agentKeyFor(domain, extension)
	if err != nil {
		return AgentInfo{}, false
	}
	now := time.Now()
	r.mutex.RLock()
	defer r.mutex.RUnlock()
	if r.agents[key] == nil {
		return AgentInfo{}, false
	}
	return r.agentInfoLocked(key, now), true
}

func (r *ExtensionRegistry) Agents(domain string) []AgentInfo {
	domain = normalizeDomain(domain)
	now := time.Now()
	r.mutex.RLock()
	defer r.mutex.RUnlock()
	result := make([]AgentInfo, 0, len(r.agents))
	for key := range r.agents {
		if key.Domain != domain {
			continue
		}
		result = append(result, r.agentInfoLocked(key, now))
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].Extension < result[j].Extension
	})
	return result
}

// AgentAvailable is a cheap read used by the queue selector before it tries an
// atomic acquire. Expired reservations are treated as free; TryAcquire prunes
// them under the write lock.
func (r *ExtensionRegistry) AgentAvailable(domain, extension string) bool {
	key, err := agentKeyFor(domain, extension)
	if err != nil {
		return false
	}
	now := time.Now()
	r.mutex.RLock()
	defer r.mutex.RUnlock()
	if !r.registrationValidLocked(key, now) {
		return false
	}
	agent := r.agents[key]
	if agent == nil || agent.state != AgentAvailable {
		return false
	}
	if agent.assignment != nil || now.Before(agent.wrapUpUntil) || now.Before(agent.nextEligibleAt) {
		return false
	}
	if binding, ok := r.byExtension[key]; ok {
		if !binding.Reserved || now.Sub(binding.StartedAt) < extensionReservationTTL {
			return false
		}
	}
	return true
}

// registrationValidLocked reports whether the ACD may treat the extension as
// reachable. Registration enforcement is opt-in so unit tests and the legacy
// FreeSWITCH-local mode keep their historical behavior until the application
// enables it.
func (r *ExtensionRegistry) registrationValidLocked(key ExtensionKey, now time.Time) bool {
	if !r.requireRegistration {
		return true
	}
	reg, ok := r.registrations[key]
	if !ok || !reg.Registered {
		return false
	}
	if reg.ExpiresAt != nil && !now.Before(*reg.ExpiresAt) {
		return false
	}
	return true
}

// TryAcquireForACD atomically checks the agent and telephony state and creates
// one reservation + assignment. ConnectManager must be told PreReserved so it
// does not create a second reservation for the same extension.
func (r *ExtensionRegistry) TryAcquireForACD(domain, extension string, req AcquireRequest) (AgentInfo, error) {
	key, err := agentKeyFor(domain, extension)
	if err != nil {
		return AgentInfo{}, err
	}
	if req.CallKey.ID == "" || req.CallKey.Node == "" {
		return AgentInfo{}, fmt.Errorf("%w: missing call", ErrInvalidArgument)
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
	if binding, ok := r.byExtension[key]; ok && binding.Reserved && now.Sub(binding.StartedAt) >= extensionReservationTTL {
		r.dropExpiredReservationLocked(key, binding, now)
	}
	agent := r.agents[key]
	switch {
	case agent == nil:
		return AgentInfo{}, ErrAgentNotFound
	case agent.state == AgentLoggedOut:
		return AgentInfo{}, ErrAgentNotLoggedIn
	case agent.state == AgentPaused:
		return AgentInfo{}, ErrAgentPaused
	}
	if !r.registrationValidLocked(key, now) {
		return AgentInfo{}, ErrAgentNotRegistered
	}
	if agent.assignment != nil {
		return AgentInfo{}, ErrAgentBusy
	}
	if now.Before(agent.wrapUpUntil) {
		return AgentInfo{}, ErrAgentWrapUp
	}
	if now.Before(agent.nextEligibleAt) {
		return AgentInfo{}, ErrAgentCooldown
	}
	if _, busy := r.byExtension[key]; busy {
		return AgentInfo{}, ErrExtensionBusy
	}
	r.byExtension[key] = ExtensionBinding{
		Extension: key.Extension,
		Domain:    key.Domain,
		CallKey:   req.CallKey,
		StartedAt: now,
		Reserved:  true,
	}
	agent.assignment = &AgentAssignment{
		Queue:     strings.TrimSpace(req.Queue),
		CallKey:   req.CallKey,
		OfferedAt: now,
		WrapUp:    req.WrapUp,
	}
	agent.lastAssignedAt = now
	return r.agentInfoLocked(key, now), nil
}

func (r *ExtensionRegistry) MarkConnected(domain, extension string, callKey CallKey) {
	key, err := agentKeyFor(domain, extension)
	if err != nil {
		return
	}
	now := time.Now()
	r.mutex.Lock()
	defer r.mutex.Unlock()
	agent := r.agents[key]
	if agent == nil || agent.assignment == nil || agent.assignment.CallKey != callKey {
		return
	}
	if agent.assignment.ConnectedAt.IsZero() {
		agent.assignment.ConnectedAt = now
		agent.stats.Answered++
		agent.nextEligibleAt = time.Time{}
	}
}

func (r *ExtensionRegistry) SetConnectID(domain, extension string, callKey CallKey, connectID string) {
	key, err := agentKeyFor(domain, extension)
	if err != nil {
		return
	}
	r.mutex.Lock()
	defer r.mutex.Unlock()
	agent := r.agents[key]
	if agent == nil || agent.assignment == nil || agent.assignment.CallKey != callKey {
		return
	}
	agent.assignment.ConnectID = strings.TrimSpace(connectID)
}

// ReleaseOffer releases an unconnected ACD offer. It is idempotent and also
// removes a matching reservation left behind by ConnectManager cleanup.
func (r *ExtensionRegistry) ReleaseOffer(domain, extension string, callKey CallKey, retryDelay time.Duration, missed bool) {
	key, err := agentKeyFor(domain, extension)
	if err != nil {
		return
	}
	now := time.Now()
	r.mutex.Lock()
	defer r.mutex.Unlock()
	r.releaseMatchingReservationLocked(key, callKey.ID)
	agent := r.agents[key]
	if agent == nil || agent.assignment == nil || agent.assignment.CallKey != callKey {
		return
	}
	if !agent.assignment.ConnectedAt.IsZero() {
		r.finishAssignmentLocked(key, agent, now, callKey)
		return
	}
	agent.assignment = nil
	if missed {
		agent.stats.Missed++
	}
	if retryDelay > 0 {
		agent.nextEligibleAt = now.Add(retryDelay)
	}
}

func (r *ExtensionRegistry) releaseMatchingReservationLocked(key ExtensionKey, callID string) {
	binding, ok := r.byExtension[key]
	if !ok || !binding.Reserved || binding.CallKey.ID != callID {
		return
	}
	delete(r.byExtension, key)
}

func (r *ExtensionRegistry) finishAssignmentLocked(key ExtensionKey, agent *agentRuntime, now time.Time, callKey CallKey) {
	if agent == nil || agent.assignment == nil || agent.assignment.CallKey != callKey {
		return
	}
	assignment := agent.assignment
	agent.assignment = nil
	if assignment.ConnectedAt.IsZero() {
		agent.stats.Missed++
		agent.nextEligibleAt = now.Add(defaultAgentRetryDelay)
		return
	}
	if talk := now.Sub(assignment.ConnectedAt); talk > 0 {
		agent.stats.TalkSeconds += int64(talk / time.Second)
	}
	agent.lastCallEnded = now
	if agent.state == AgentAvailable && assignment.WrapUp > 0 {
		agent.wrapUpUntil = now.Add(assignment.WrapUp)
	}
}

func (r *ExtensionRegistry) agentInfoLocked(key ExtensionKey, now time.Time) AgentInfo {
	agent := r.agents[key]
	if agent == nil {
		return AgentInfo{}
	}
	info := AgentInfo{
		Domain:    key.Domain,
		Extension: key.Extension,
		State:     agent.state,
		Since:     agent.since,
		Stats:     agent.stats,
	}
	if reg, ok := r.registrations[key]; ok && reg.Registered &&
		(reg.ExpiresAt == nil || now.Before(*reg.ExpiresAt)) {
		info.Registered = true
		info.Registrar = reg.Node
	}
	if agent.pauseReason != "" {
		info.PauseReason = agent.pauseReason
	}
	if agent.state == AgentAvailable && now.Before(agent.wrapUpUntil) {
		info.State = AgentWrapUp
		until := agent.wrapUpUntil
		info.WrapUpUntil = &until
	}
	if now.Before(agent.nextEligibleAt) {
		next := agent.nextEligibleAt
		info.NextEligibleAt = &next
	}
	if !agent.lastAssignedAt.IsZero() {
		last := agent.lastAssignedAt
		info.LastAssignedAt = &last
	}
	if !agent.lastCallEnded.IsZero() {
		last := agent.lastCallEnded
		info.LastCallEnded = &last
	}
	if agent.assignment != nil {
		assignment := &AgentAssignmentInfo{
			Queue:     agent.assignment.Queue,
			CallID:    agent.assignment.CallKey.ID,
			Node:      agent.assignment.CallKey.Node,
			ConnectID: agent.assignment.ConnectID,
			OfferedAt: agent.assignment.OfferedAt,
		}
		if !agent.assignment.ConnectedAt.IsZero() {
			connected := agent.assignment.ConnectedAt
			assignment.ConnectedAt = &connected
		}
		info.Assignment = assignment
	}
	return info
}

func agentKeyFor(domain, extension string) (ExtensionKey, error) {
	domain = normalizeDomain(domain)
	extension = strings.TrimSpace(extension)
	if domain == "" || extension == "" || !extensionPattern.MatchString(extension) {
		return ExtensionKey{}, fmt.Errorf("%w: invalid extension", ErrInvalidArgument)
	}
	return NewExtensionKey(domain, extension), nil
}
