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
	ErrAgentNotInWrapUp   = errors.New("agent is not wrapping up")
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
	AnsweredAt   *time.Time `json:"answered_at,omitempty"`
	ConnectedAt  *time.Time `json:"connected_at,omitempty"`
	// Caller identity and queue wait let an agent screen-pop before answering.
	Caller      string     `json:"caller,omitempty"`
	Callee      string     `json:"callee,omitempty"`
	Direction   string     `json:"direction,omitempty"`
	EnqueuedAt  *time.Time `json:"enqueued_at,omitempty"`
	WaitSeconds int64      `json:"wait_seconds,omitempty"`
}

// AgentView is a read-only projection of one user's ACD state. It is not a
// persisted entity: agent identity is user.role plus this runtime state.
type AgentView struct {
	UserID                uint64             `json:"user_id"`
	Domain                string             `json:"domain"`
	ACDState              AcdState           `json:"acd_state"`
	CurrentDeviceNumber   string             `json:"current_device_number,omitempty"`
	Registered            bool               `json:"registered"`
	Registrar             string             `json:"registrar,omitempty"`
	RegistrationSource    RegistrationSource `json:"registration_source,omitempty"`
	RegistrationScope     string             `json:"registration_scope,omitempty"`
	RegistrationNode      string             `json:"registration_node,omitempty"`
	RegistrationExpiresAt *time.Time         `json:"registration_expires_at,omitempty"`
	PauseReason           string             `json:"pause_reason,omitempty"`
	StateSince            time.Time          `json:"state_since"`
	WrapUpUntil           *time.Time         `json:"wrap_up_until,omitempty"`
	NextEligibleAt        *time.Time         `json:"next_eligible_at,omitempty"`
	LastAssignedAt        *time.Time         `json:"last_assigned_at,omitempty"`
	LastCallEndedAt       *time.Time         `json:"last_call_ended_at,omitempty"`
	IdleSince             *time.Time         `json:"idle_since,omitempty"`
	Assignment            *AcdAssignmentInfo `json:"assignment,omitempty"`
	Stats                 AcdStats           `json:"stats"`
	// WrapUpCallID/WrapUpQueueName identify the call the current wrap-up belongs
	// to. LastCallID/LastQueueName stay until the next call ends, so a
	// disposition can still be recorded after the wrap-up timer expired.
	WrapUpCallID    string `json:"wrap_up_call_id,omitempty"`
	WrapUpQueueName string `json:"wrap_up_queue_name,omitempty"`
	LastCallID      string `json:"last_call_id,omitempty"`
	LastCallNode    string `json:"last_call_node,omitempty"`
	LastQueueName   string `json:"last_queue_name,omitempty"`
}

type AcdAssignment struct {
	QueueName    string
	CallKey      CallKey
	ConnectID    string
	DeviceNumber string
	OfferedAt    time.Time
	AnsweredAt   time.Time // 坐席摘机时间，由呼叫事件路径写入
	ConnectedAt  time.Time
	WrapUp       time.Duration
	RetryDelay   time.Duration // offer 未接后的冷却时长，取自队列定义
	Caller       string
	Callee       string
	Direction    string
	EnqueuedAt   time.Time
	// WaitSeconds is the queue wait measured when the offer was made. It is
	// frozen so screens do not count the ring/talk time twice.
	WaitSeconds int64
}

type AcquireRequest struct {
	QueueName  string
	CallKey    CallKey
	WrapUp     time.Duration
	RetryDelay time.Duration
	Caller     string
	Callee     string
	Direction  string
	EnqueuedAt time.Time
}

type userRuntime struct {
	state          AcdState
	pauseReason    string
	since          time.Time
	wrapUpUntil    time.Time
	nextEligibleAt time.Time
	lastAssignedAt time.Time
	lastCallEnded  time.Time
	// idleSince 是可再次参与 ACD 分配的时刻（available 且不在 wrap_up/冷却中），
	// 与 wrapUpUntil / nextEligibleAt 取同一时刻；不可用（登出/暂停/占用中）时为零值。
	idleSince time.Time
	// acdDisabled 表示该用户已被管理端撤销 ACD 资格（禁用账号或关闭 acd_enabled）：
	// 即使坐席仍登录在 registry 中，也不参与分配，直到资格恢复。
	acdDisabled bool
	assignment  *AcdAssignment
	stats       AcdStats
	// lastCallKey/lastQueue identify the most recent connected call. They feed
	// the wrap-up view and let a disposition be filed for that call.
	lastCallKey CallKey
	lastQueue   string
}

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
		agent.idleSince = now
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
	agent.idleSince = time.Time{}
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
	agent.idleSince = time.Time{}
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
		agent.idleSince = now
	}
	return r.agentViewLocked(userKey, agent, now), nil
}

// DisableAgentACD revokes ACD eligibility atomically: it fails only when the
// agent currently owns an assignment. A missing runtime (never logged in) is
// a no-op success — the database-side enabled/acd_enabled check gates login.
// While disabled, the agent may remain logged in but is never offered calls.
func (r *DeviceRegistry) DisableAgentACD(domain string, userID uint64) bool {
	userKey, err := agentKeyFor(domain, userID)
	if err != nil {
		return false
	}
	r.mutex.Lock()
	defer r.mutex.Unlock()
	agent := r.users[userKey]
	if agent == nil {
		return true
	}
	if agent.assignment != nil {
		return false
	}
	agent.acdDisabled = true
	return true
}

// RestoreAgentACD clears a previous DisableAgentACD.
func (r *DeviceRegistry) RestoreAgentACD(domain string, userID uint64) {
	userKey, err := agentKeyFor(domain, userID)
	if err != nil {
		return
	}
	r.mutex.Lock()
	defer r.mutex.Unlock()
	if agent := r.users[userKey]; agent != nil {
		agent.acdDisabled = false
	}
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
	if agent == nil || agent.state != AcdStateAvailable || agent.acdDisabled {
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
	reg, ok := r.lookupRegistration(deviceKey, now)
	if !ok || !reg.Registered {
		if r.requireRegistration {
			return false
		}
	} else if !r.registrationReachableFromNode(reg, node) {
		return false
	}
	return true
}

// IdleAgent is one available agent with the process-lifetime selection
// metrics used by the low-cost queue strategies. The counters reset when the
// process restarts.
type IdleAgent struct {
	// IdleSince is the moment the agent became eligible for ACD dispatch.
	IdleSince time.Time
	// Answered is the number of ACD calls this agent fully connected to since
	// the process started.
	Answered uint64
	// TalkSeconds is the accumulated connected talk time in seconds.
	TalkSeconds int64
}

// AvailableIdle returns available agents on node with their selection metrics.
// Callers (the ACD dispatcher) sort by strategy (longest idle, fewest calls,
// least talk time or random). A zero idleSince (a state transition that
// predates idle tracking) is reported as now so such an agent is not preferred
// forever.
func (r *DeviceRegistry) AvailableIdle(domain string, userIDs []uint64, node string) map[uint64]IdleAgent {
	prefix := normalizeDomain(domain)
	node = strings.TrimSpace(node)
	now := time.Now()
	result := make(map[uint64]IdleAgent, len(userIDs))
	r.mutex.RLock()
	defer r.mutex.RUnlock()
	for _, userID := range userIDs {
		key := UserKey{Domain: prefix, UserID: userID}
		if !r.agentAvailableLocked(key, now, node) {
			continue
		}
		agent := r.users[key]
		since := agent.idleSince
		if since.IsZero() {
			since = now
		}
		result[userID] = IdleAgent{
			IdleSince:   since,
			Answered:    agent.stats.Answered,
			TalkSeconds: agent.stats.TalkSeconds,
		}
	}
	return result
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
	if agent.acdDisabled {
		return AgentView{}, ErrAgentNotLoggedIn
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
		if r.onOtherNodeLocked(deviceKey, req.CallKey.Node) {
			return AgentView{}, ErrAgentNodeMismatch
		}
		return AgentView{}, ErrAgentNotRegistered
	}
	r.byDevice[deviceKey] = DeviceBinding{
		DeviceNumber: deviceKey.Number,
		Domain:       deviceKey.Domain,
		CallKey:      req.CallKey,
		StartedAt:    now,
		Reserved:     true,
	}
	var waitSeconds int64
	if !req.EnqueuedAt.IsZero() {
		waitSeconds = max(0, int64(now.Sub(req.EnqueuedAt)/time.Second))
	}
	agent.assignment = &AcdAssignment{
		QueueName:    strings.TrimSpace(req.QueueName),
		CallKey:      req.CallKey,
		DeviceNumber: deviceKey.Number,
		OfferedAt:    now,
		WrapUp:       req.WrapUp,
		RetryDelay:   req.RetryDelay,
		Caller:       strings.TrimSpace(req.Caller),
		Callee:       strings.TrimSpace(req.Callee),
		Direction:    strings.TrimSpace(req.Direction),
		EnqueuedAt:   req.EnqueuedAt,
		WaitSeconds:  waitSeconds,
	}
	agent.idleSince = time.Time{}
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
	reg, ok := r.lookupRegistration(deviceKey, now)
	if !ok || !reg.Registered {
		return !r.requireRegistration
	}
	return r.registrationReachableFromNode(reg, node)
}

// onOtherNodeLocked reports whether the device is registered, but on a
// different node than the caller's. Edge registrations are not node-bound.
func (r *DeviceRegistry) onOtherNodeLocked(deviceKey DeviceKey, node string) bool {
	if r.edgeMode {
		return false
	}
	reg, ok := r.lookupRegistration(deviceKey, time.Now())
	if !ok || !reg.Registered || strings.TrimSpace(node) == "" {
		return false
	}
	return !r.registrationReachableFromNode(reg, node)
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

// MarkLegAnswered / MarkLegConnected are called from the call event loop: they
// find the agent holding a device via its leg and record answer/bridge times on
// the agent's assignment. Calls with no assignment (ordinary calls) are ignored.
func (r *DeviceRegistry) MarkLegAnswered(node, legID string) {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	r.markLegLocked(node, legID, func(_ *userRuntime, assignment *AcdAssignment, now time.Time) {
		if assignment.AnsweredAt.IsZero() {
			assignment.AnsweredAt = now
		}
	})
}

func (r *DeviceRegistry) MarkLegConnected(node string, legIDs ...string) {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	for _, legID := range legIDs {
		r.markLegLocked(node, legID, func(agent *userRuntime, assignment *AcdAssignment, now time.Time) {
			if assignment.ConnectedAt.IsZero() {
				assignment.ConnectedAt = now
				agent.stats.Answered++
				agent.nextEligibleAt = time.Time{}
			}
		})
	}
}

func (r *DeviceRegistry) markLegLocked(node, legID string, fn func(*userRuntime, *AcdAssignment, time.Time)) {
	if legID == "" {
		return
	}
	deviceKey, ok := r.byLeg[LegKey{Node: node, ID: legID}]
	if !ok {
		return
	}
	binding, ok := r.byDevice[deviceKey]
	if !ok {
		return
	}
	userKey, ok := r.deviceSessions[deviceKey]
	if !ok {
		return
	}
	agent := r.users[userKey]
	if agent == nil || agent.assignment == nil || agent.assignment.CallKey != binding.CallKey {
		return
	}
	fn(agent, agent.assignment, time.Now())
}

// ReleaseOffer ends a not-yet-bridged offer. cooldown>0 keeps the agent out of
// dispatch for that long; missed additionally records a missed call. It is a
// no-op when the assignment was already ended by the leg-release path or the
// call already bridged.
func (r *DeviceRegistry) ReleaseOffer(domain string, userID uint64, callKey CallKey, cooldown time.Duration, missed bool) {
	userKey, err := agentKeyFor(domain, userID)
	if err != nil {
		return
	}
	now := time.Now()
	r.mutex.Lock()
	defer r.mutex.Unlock()
	agent := r.users[userKey]
	if agent == nil || agent.assignment == nil || agent.assignment.CallKey != callKey ||
		!agent.assignment.ConnectedAt.IsZero() {
		return
	}
	agent.assignment = nil
	if deviceKey, ok := r.userSessions[userKey]; ok {
		if binding, busy := r.byDevice[deviceKey]; busy && binding.Reserved && binding.CallKey == callKey {
			delete(r.byDevice, deviceKey)
		}
	}
	if missed {
		r.markMissedLocked(agent, now, cooldown)
		return
	}
	eligible := now
	if cooldown > 0 {
		eligible = now.Add(cooldown)
		agent.nextEligibleAt = eligible
	}
	agent.idleSince = eligible
}

// markMissedLocked records a missed (not answered) offer: stats, the
// eligible-again time (idleSince) and the cooldown until then.
func (r *DeviceRegistry) markMissedLocked(agent *userRuntime, now time.Time, cooldown time.Duration) {
	agent.stats.Missed++
	eligible := now
	if cooldown > 0 {
		eligible = now.Add(cooldown)
		agent.nextEligibleAt = eligible
	}
	agent.idleSince = eligible
}

// finishAssignmentLocked ends an assignment reached via leg/call release.
// legReleased reports that an agent leg actually existed and was released:
// a rung-but-unanswered leg counts as missed (with the assignment's retry
// cooldown), while a still-reserved offer with no leg does not. An agent who
// answered but never bridged is not counted as missed.
func (r *DeviceRegistry) finishAssignmentLocked(userKey UserKey, agent *userRuntime, now time.Time, key CallKey, legReleased bool) {
	assignment := agent.assignment
	if assignment == nil || assignment.CallKey != key {
		return
	}
	agent.assignment = nil
	switch {
	case !assignment.ConnectedAt.IsZero():
		agent.stats.TalkSeconds += int64(now.Sub(assignment.ConnectedAt) / time.Second)
		agent.lastCallEnded = now
		agent.lastCallKey, agent.lastQueue = key, assignment.QueueName
		agent.idleSince = now
		if assignment.WrapUp > 0 {
			agent.wrapUpUntil = now.Add(assignment.WrapUp)
			agent.idleSince = agent.wrapUpUntil
		}
	case assignment.AnsweredAt.IsZero() && legReleased:
		r.markMissedLocked(agent, now, assignment.RetryDelay)
	default:
		agent.idleSince = now
	}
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
		if reg, ok := r.lookupRegistration(deviceKey, now); ok && reg.Registered {
			view.Registered = true
			view.Registrar = reg.Registrar
			view.RegistrationSource = reg.Source
			view.RegistrationScope = reg.Scope
			view.RegistrationNode = reg.Node
			if reg.ExpiresAt != nil {
				expires := *reg.ExpiresAt
				view.RegistrationExpiresAt = &expires
			}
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
	if agent.state == AcdStateAvailable && agent.assignment == nil && !agent.idleSince.IsZero() {
		idle := agent.idleSince
		view.IdleSince = &idle
	}
	if agent.assignment != nil {
		assignment := &AcdAssignmentInfo{
			QueueName:    agent.assignment.QueueName,
			CallID:       agent.assignment.CallKey.ID,
			Node:         agent.assignment.CallKey.Node,
			ConnectID:    agent.assignment.ConnectID,
			DeviceNumber: agent.assignment.DeviceNumber,
			OfferedAt:    agent.assignment.OfferedAt,
			Caller:       agent.assignment.Caller,
			Callee:       agent.assignment.Callee,
			Direction:    agent.assignment.Direction,
		}
		if !agent.assignment.ConnectedAt.IsZero() {
			connected := agent.assignment.ConnectedAt
			assignment.ConnectedAt = &connected
		}
		if !agent.assignment.AnsweredAt.IsZero() {
			answered := agent.assignment.AnsweredAt
			assignment.AnsweredAt = &answered
		}
		if !agent.assignment.EnqueuedAt.IsZero() {
			enqueued := agent.assignment.EnqueuedAt
			assignment.EnqueuedAt = &enqueued
		}
		assignment.WaitSeconds = agent.assignment.WaitSeconds
		view.Assignment = assignment
	}
	if agent.lastCallKey.ID != "" {
		view.LastCallID = agent.lastCallKey.ID
		view.LastCallNode = agent.lastCallKey.Node
		view.LastQueueName = agent.lastQueue
	}
	if view.ACDState == AcdStateWrapUp {
		view.WrapUpCallID = agent.lastCallKey.ID
		view.WrapUpQueueName = agent.lastQueue
	}
	return view
}

// FinishWrapUp ends the current wrap-up early so the agent takes dispatch
// again. The agent must be in wrap-up: an idle, paused or busy agent returns
// ErrAgentNotInWrapUp.
func (r *DeviceRegistry) FinishWrapUp(domain string, userID uint64) (AgentView, error) {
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
	if agent.state != AcdStateAvailable || agent.assignment != nil || !now.Before(agent.wrapUpUntil) {
		return AgentView{}, ErrAgentNotInWrapUp
	}
	agent.wrapUpUntil = time.Time{}
	if !now.Before(agent.nextEligibleAt) {
		agent.idleSince = now
	}
	return r.agentViewLocked(userKey, agent, now), nil
}
