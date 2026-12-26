package control

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/sjlit/opencc/internal/esl"
)

const (
	// consultHoldVariable tells wait_bridge_end that an unbridge of the
	// customer leg is only a consult hold and not the end of the call.
	consultHoldVariable = "cc_consult_hold"
	// consultDefaultHoldSound is what a customer hears while the agent talks
	// to the consult target.
	consultDefaultHoldSound = "local_stream://default"
	consultDefaultTimeout   = 30 * time.Second
	consultCommandTimeout   = 3 * time.Second
)

var (
	ErrConsultUnavailable   = errors.New("consult manager is not available")
	ErrConsultAlreadyActive = errors.New("consult already in progress")
	ErrConsultNotActive     = errors.New("no consult in progress")
	ErrConsultNotAnswered   = errors.New("consult target has not answered")
	ErrConsultBusy          = errors.New("consult is completing or canceling")
	ErrConsultFailed        = errors.New("consult failed")
)

// ConsultState is the lifecycle state of an agent consult.
type ConsultState string

const (
	ConsultRinging    ConsultState = "ringing"
	ConsultTalking    ConsultState = "talking"
	ConsultCompleting ConsultState = "completing"
	ConsultCanceling  ConsultState = "canceling"
	consultStarting   ConsultState = "starting"
)

// ConsultRequest is the API request to start a consult transfer.
type ConsultRequest struct {
	Target       string
	TargetDomain string
	Timeout      time.Duration
}

// ConsultStartRequest carries the resolved call/device identity of a consult
// start. Callers normally build it from the device binding and active legs.
type ConsultStartRequest struct {
	CallKey       CallKey
	Domain        string
	UserID        uint64
	DeviceNumber  string
	AgentLegID    string
	CustomerLegID string
	Target        string
	TargetDomain  string
	Timeout       time.Duration
}

// ConsultView is the observable state of one consult. It is safe to return to
// API clients as-is.
type ConsultView struct {
	Domain             string       `json:"domain"`
	UserID             uint64       `json:"user_id,omitempty"`
	DeviceNumber       string       `json:"device_number,omitempty"`
	CallID             string       `json:"call_id"`
	Node               string       `json:"node"`
	AgentLegID         string       `json:"agent_leg_id,omitempty"`
	CustomerLegID      string       `json:"customer_leg_id,omitempty"`
	TargetDeviceNumber string       `json:"target_device_number"`
	TargetLegID        string       `json:"target_leg_id,omitempty"`
	ConnectID          string       `json:"connect_id,omitempty"`
	State              ConsultState `json:"state"`
	StartedAt          time.Time    `json:"started_at"`
	LastError          string       `json:"last_error,omitempty"`
}

// ConsultMedia is the waiting-music capability used during a consult.
type ConsultMedia interface {
	Start(ctx context.Context, key CallKey, leg, sound string) error
	Stop(ctx context.Context, key CallKey, leg string) error
}

type ConsultOption func(*ConsultManager)

// WithConsultMedia wires waiting music for a customer on consult hold. An
// empty sound selects the default local_stream MOH.
func WithConsultMedia(media ConsultMedia, sound string) ConsultOption {
	return func(m *ConsultManager) {
		m.media = media
		sound = strings.TrimSpace(sound)
		if sound == "" {
			sound = consultDefaultHoldSound
		}
		m.holdSound = sound
	}
}

type consultSession struct {
	key  CallKey
	view ConsultView
}

// ConsultManager owns consult sessions. It is a CallEventSink: it watches the
// legs it knows about for hangups and completes/cancels the consult when the
// customer, agent or target disappears.
type ConsultManager struct {
	calls   *Manager
	nodes   *esl.NodeManager
	connect *ConnectManager
	media   ConsultMedia
	// holdSound is what the customer hears while on consult hold.
	holdSound string
	logger    *slog.Logger

	mu       sync.Mutex
	closed   bool
	sessions map[CallKey]*consultSession
}

func NewConsultManager(calls *Manager, nodes *esl.NodeManager, connect *ConnectManager, logger *slog.Logger, opts ...ConsultOption) *ConsultManager {
	if logger == nil {
		logger = slog.Default()
	}
	m := &ConsultManager{
		calls:     calls,
		nodes:     nodes,
		connect:   connect,
		holdSound: consultDefaultHoldSound,
		logger:    logger,
		sessions:  make(map[CallKey]*consultSession),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(m)
		}
	}
	return m
}

// Get returns a copy of the active consult for a call.
func (m *ConsultManager) Get(key CallKey) (ConsultView, bool) {
	if m == nil {
		return ConsultView{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	session := m.sessions[key]
	if session == nil {
		return ConsultView{}, false
	}
	return session.view, true
}

// Start originates the consult target and bridges the agent leg to it. The
// customer leg is marked as held before the bridge is changed so wait_bridge_end
// ignores the unbridge that follows.
func (m *ConsultManager) Start(ctx context.Context, req ConsultStartRequest) (ConsultView, error) {
	if m == nil || m.calls == nil || m.nodes == nil || m.connect == nil {
		return ConsultView{}, ErrConsultUnavailable
	}
	target := strings.TrimSpace(req.Target)
	if target == "" || !deviceNumberPattern.MatchString(target) {
		return ConsultView{}, fmt.Errorf("%w: invalid consult target", ErrInvalidArgument)
	}
	if req.CallKey.Node == "" || req.CallKey.ID == "" || strings.TrimSpace(req.AgentLegID) == "" || strings.TrimSpace(req.CustomerLegID) == "" {
		return ConsultView{}, fmt.Errorf("%w: missing consult call legs", ErrInvalidArgument)
	}
	if req.AgentLegID == req.CustomerLegID {
		return ConsultView{}, fmt.Errorf("%w: consult legs must differ", ErrInvalidArgument)
	}
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = consultDefaultTimeout
	}
	if timeout > MaxConnectTimeout {
		return ConsultView{}, fmt.Errorf("%w: consult timeout must be <= %s", ErrInvalidArgument, MaxConnectTimeout)
	}
	targetDomain := NormalizeDomain(req.TargetDomain)
	if targetDomain != "" && !domainPattern.MatchString(targetDomain) {
		return ConsultView{}, fmt.Errorf("%w: invalid target domain", ErrInvalidArgument)
	}
	call, ok := m.calls.Get(req.CallKey)
	if !ok {
		return ConsultView{}, ErrCallNotFound
	}
	info := call.Snapshot()
	if info.State == StateEnded.String() {
		return ConsultView{}, ErrCallNotFound
	}
	for _, legID := range []string{req.AgentLegID, req.CustomerLegID} {
		leg, ok := info.Leg(legID)
		if !ok || leg.State == string(LegEnded) {
			return ConsultView{}, ErrLegNotActive
		}
	}
	domain := NormalizeDomain(req.Domain)
	if domain == "" {
		domain = NormalizeDomain(info.Domain)
	}
	if domain == "" && m.connect != nil {
		domain = m.connect.defaultDomain()
	}
	startedAt := time.Now()
	session := &consultSession{
		key: req.CallKey,
		view: ConsultView{
			Domain:             domain,
			UserID:             req.UserID,
			DeviceNumber:       req.DeviceNumber,
			CallID:             req.CallKey.ID,
			Node:               req.CallKey.Node,
			AgentLegID:         req.AgentLegID,
			CustomerLegID:      req.CustomerLegID,
			TargetDeviceNumber: target,
			State:              consultStarting,
			StartedAt:          startedAt,
		},
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return ConsultView{}, ErrConsultUnavailable
	}
	if m.sessions[req.CallKey] != nil {
		m.mu.Unlock()
		return ConsultView{}, ErrConsultAlreadyActive
	}
	m.sessions[req.CallKey] = session
	m.mu.Unlock()

	holdCtx, cancelHold := context.WithTimeout(ctx, consultCommandTimeout)
	err := m.setHold(holdCtx, req.CallKey, req.CustomerLegID)
	cancelHold()
	if err != nil {
		m.dropSession(session)
		return ConsultView{}, fmt.Errorf("%w: set consult hold: %v", ErrConsultFailed, err)
	}

	m.mu.Lock()
	if m.sessions[req.CallKey] != session || m.closed {
		m.mu.Unlock()
		m.clearHold(req.CallKey, req.CustomerLegID)
		if m.closed {
			return ConsultView{}, ErrConsultUnavailable
		}
		return ConsultView{}, ErrConsultNotActive
	}
	if session.view.State == ConsultCanceling {
		delete(m.sessions, req.CallKey)
		m.mu.Unlock()
		m.clearHold(req.CallKey, req.CustomerLegID)
		return ConsultView{}, ErrConsultNotActive
	}
	session.view.State = ConsultRinging
	session.view.TargetDeviceNumber = target
	m.mu.Unlock()

	result, err := m.connect.Connect(ctx, ConnectRequest{
		CallKey:            req.CallKey,
		SourceLegID:        req.AgentLegID,
		TargetDomain:       targetDomain,
		TargetDeviceNumber: target,
		Timeout:            timeout,
		LegRole:            "callee",
		OnComplete: func(result ConnectResult, err error) {
			m.onStartComplete(session, result, err)
		},
	})
	if err != nil {
		m.dropSession(session)
		m.clearHold(req.CallKey, req.CustomerLegID)
		return ConsultView{}, err
	}
	m.mu.Lock()
	if m.sessions[req.CallKey] == session {
		if result.ConnectID != "" {
			session.view.ConnectID = result.ConnectID
		}
		view := session.view
		if view.State == ConsultCanceling {
			m.mu.Unlock()
			// Cancel won the race before Connect registered its pending entry.
			m.connect.CancelCall(req.CallKey)
			return ConsultView{}, ErrConsultNotActive
		}
		m.mu.Unlock()
		return view, nil
	}
	m.mu.Unlock()
	// The session was removed while Connect was being submitted (for example
	// a hangup or call close won the race). Cancel the just-registered connect
	// so it cannot ring/bridge an untracked target.
	m.connect.CancelCall(req.CallKey)
	m.clearHold(req.CallKey, req.CustomerLegID)
	return ConsultView{}, ErrConsultNotActive
}

func (m *ConsultManager) onStartComplete(session *consultSession, result ConnectResult, err error) {
	if session == nil {
		return
	}
	m.mu.Lock()
	if m.sessions[session.key] != session {
		m.mu.Unlock()
		return
	}
	state := session.view.State
	if err != nil {
		if state != ConsultRinging && state != consultStarting && state != ConsultCanceling {
			m.mu.Unlock()
			return
		}
		view := session.view
		delete(m.sessions, session.key)
		m.mu.Unlock()
		m.stopHoldMusic(session)
		m.clearHold(session.key, view.CustomerLegID)
		if state == ConsultCanceling {
			m.logger.Info("consult canceled before answer",
				"call_id", view.CallID, "target", view.TargetDeviceNumber)
		} else {
			m.logger.Warn("consult start failed",
				"call_id", view.CallID, "connect_id", view.ConnectID,
				"target", view.TargetDeviceNumber, "error", err)
		}
		return
	}
	if state != ConsultRinging && state != consultStarting && state != ConsultCanceling {
		m.mu.Unlock()
		return
	}
	session.view.TargetLegID = result.TargetLegID
	if result.ConnectID != "" {
		session.view.ConnectID = result.ConnectID
	}
	if state == ConsultCanceling {
		// Cancel raced with the bridge confirmation: restore customer↔agent
		// and release the consult target instead of leaving the agent on the
		// target leg with no consult session.
		view := session.view
		m.mu.Unlock()
		m.logger.Info("consult canceled after target bridge; restoring agent",
			"call_id", view.CallID, "target", view.TargetDeviceNumber, "target_leg", view.TargetLegID)
		m.restoreCanceledBridge(session, view)
		return
	}
	session.view.State = ConsultTalking
	session.view.LastError = ""
	view := session.view
	m.mu.Unlock()
	m.startHoldMusic(session)
	m.logger.Info("consult started",
		"call_id", view.CallID, "domain", view.Domain, "device", view.DeviceNumber,
		"target", view.TargetDeviceNumber, "target_leg", view.TargetLegID, "connect_id", view.ConnectID)
}

// Complete transfers the customer to the answered consult target and releases
// the agent leg.
func (m *ConsultManager) Complete(ctx context.Context, key CallKey) (ConsultView, error) {
	if m == nil {
		return ConsultView{}, ErrConsultUnavailable
	}
	m.mu.Lock()
	session := m.sessions[key]
	if session == nil {
		m.mu.Unlock()
		return ConsultView{}, ErrConsultNotActive
	}
	switch session.view.State {
	case ConsultRinging:
		view := session.view
		m.mu.Unlock()
		return view, ErrConsultNotAnswered
	case ConsultTalking:
	case ConsultCompleting, ConsultCanceling, consultStarting:
		view := session.view
		m.mu.Unlock()
		return view, ErrConsultBusy
	default:
		view := session.view
		m.mu.Unlock()
		return view, ErrConsultNotActive
	}
	session.view.State = ConsultCompleting
	session.view.LastError = ""
	view := session.view
	m.mu.Unlock()
	if view.TargetLegID == "" {
		m.revertSession(session, ConsultTalking, ErrConsultNotAnswered)
		return view, ErrConsultNotAnswered
	}
	m.stopHoldMusic(session)
	_, err := m.connect.Connect(ctx, ConnectRequest{
		CallKey:      key,
		SourceLegID:  view.CustomerLegID,
		TargetLegID:  view.TargetLegID,
		ReleaseLegID: view.AgentLegID,
		OnComplete: func(_ ConnectResult, err error) {
			m.onOpResult(session, "complete", err)
		},
	})
	if err != nil {
		m.onOpResult(session, "complete", err)
		return view, err
	}
	return view, nil
}

// Cancel ends the consult and restores the customer/agent conversation.
func (m *ConsultManager) Cancel(ctx context.Context, key CallKey) (ConsultView, error) {
	if m == nil {
		return ConsultView{}, ErrConsultUnavailable
	}
	m.mu.Lock()
	session := m.sessions[key]
	if session == nil {
		m.mu.Unlock()
		return ConsultView{}, ErrConsultNotActive
	}
	view := session.view
	switch session.view.State {
	case ConsultRinging, consultStarting:
		// Keep the session until CancelCall's completion (or a racing
		// onStartComplete callback) confirms whether a target bridge exists;
		// deleting it immediately can strand an already-confirmed bridge.
		session.view.State = ConsultCanceling
		session.view.LastError = ""
		view = session.view
		m.mu.Unlock()
		m.stopHoldMusic(session)
		m.connect.CancelCall(key)
		m.logger.Info("consult cancel requested before answer", "call_id", key.ID, "target", view.TargetDeviceNumber)
		return view, nil
	case ConsultTalking:
		session.view.State = ConsultCanceling
		session.view.LastError = ""
		view = session.view
		m.mu.Unlock()
	case ConsultCompleting, ConsultCanceling:
		m.mu.Unlock()
		return view, ErrConsultBusy
	default:
		m.mu.Unlock()
		return view, ErrConsultNotActive
	}
	if view.TargetLegID == "" || view.AgentLegID == "" {
		m.revertSession(session, ConsultTalking, ErrConsultNotActive)
		return view, ErrConsultNotActive
	}
	m.stopHoldMusic(session)
	_, err := m.connect.Connect(ctx, ConnectRequest{
		CallKey:      key,
		SourceLegID:  view.CustomerLegID,
		TargetLegID:  view.AgentLegID,
		ReleaseLegID: view.TargetLegID,
		OnComplete: func(_ ConnectResult, err error) {
			m.onOpResult(session, "cancel", err)
		},
	})
	if err != nil {
		m.onOpResult(session, "cancel", err)
		return view, err
	}
	return view, nil
}

func (m *ConsultManager) revertSession(session *consultSession, state ConsultState, err error) bool {
	if session == nil {
		return false
	}
	m.mu.Lock()
	if m.sessions[session.key] != session {
		m.mu.Unlock()
		return false
	}
	session.view.State = state
	if err != nil && !errors.Is(err, ErrConsultNotActive) {
		session.view.LastError = err.Error()
	}
	m.mu.Unlock()
	if state == ConsultTalking {
		m.startHoldMusic(session)
	}
	return true
}

func (m *ConsultManager) onOpResult(session *consultSession, op string, opErr error) {
	if session == nil {
		return
	}
	if op == "complete" && opErr != nil {
		m.mu.Lock()
		if m.sessions[session.key] != session || session.view.State != ConsultCompleting {
			m.mu.Unlock()
			return
		}
		target := session.view.TargetLegID
		m.mu.Unlock()
		if target != "" && !m.legActive(session.key, target) {
			m.mu.Lock()
			if m.sessions[session.key] == session && session.view.State == ConsultCompleting {
				session.view.State = ConsultCanceling
				m.mu.Unlock()
				m.logger.Warn("consult target ended during completion; restoring agent",
					"call_id", session.key.ID, "error", opErr)
				m.startRestore(session)
				return
			}
			m.mu.Unlock()
		}
	}
	m.mu.Lock()
	if m.sessions[session.key] != session {
		m.mu.Unlock()
		return
	}
	view := session.view
	if opErr != nil {
		switch op {
		case "complete", "cancel":
			// If the agent leg is already gone there is nothing to restore;
			// clean up instead of leaving a talking session pointing at a dead
			// leg. The flow's consult-hold poll will continue when hold clears.
			if view.AgentLegID == "" || !m.legActive(session.key, view.AgentLegID) {
				delete(m.sessions, session.key)
				m.mu.Unlock()
				m.stopHoldMusic(session)
				m.clearHold(session.key, view.CustomerLegID)
				if view.TargetLegID != "" && view.TargetLegID != view.AgentLegID && view.TargetLegID != view.CustomerLegID {
					m.hangupLeg(session.key, view.TargetLegID)
				}
				m.logger.Warn("consult operation failed after agent ended", "call_id", view.CallID, "op", op, "error", opErr)
				return
			}
			session.view.State = ConsultTalking
			session.view.LastError = opErr.Error()
			m.mu.Unlock()
			m.logger.Warn("consult operation failed", "call_id", view.CallID, "op", op, "error", opErr)
			m.startHoldMusic(session)
			return
		case "agent-complete":
			delete(m.sessions, session.key)
			session.view.LastError = opErr.Error()
			m.mu.Unlock()
			m.clearHold(session.key, view.CustomerLegID)
			if view.TargetLegID != "" && view.TargetLegID != view.AgentLegID {
				m.hangupLeg(session.key, view.TargetLegID)
			}
			m.logger.Warn("consult completion after agent hangup failed", "call_id", view.CallID, "error", opErr)
			return
		case "restore":
			delete(m.sessions, session.key)
			session.view.LastError = opErr.Error()
			m.mu.Unlock()
			m.clearHold(session.key, view.CustomerLegID)
			m.logger.Warn("consult restore failed", "call_id", view.CallID, "error", opErr)
			return
		default:
			delete(m.sessions, session.key)
			m.mu.Unlock()
			m.clearHold(session.key, view.CustomerLegID)
			return
		}
	}
	// Success: the bridge is confirmed, so wait_bridge_end can now act on the
	// next unbridge of the customer leg.
	delete(m.sessions, session.key)
	m.mu.Unlock()
	m.clearHold(session.key, view.CustomerLegID)
	m.logger.Info("consult finished",
		"call_id", view.CallID, "op", op, "target", view.TargetDeviceNumber,
		"target_leg", view.TargetLegID)
}

func (m *ConsultManager) startRestore(session *consultSession) {
	if session == nil {
		return
	}
	m.mu.Lock()
	view := session.view
	m.mu.Unlock()
	m.stopHoldMusic(session)
	_, err := m.connect.Connect(context.Background(), ConnectRequest{
		CallKey:     session.key,
		SourceLegID: view.CustomerLegID,
		TargetLegID: view.AgentLegID,
		OnComplete: func(_ ConnectResult, err error) {
			m.onOpResult(session, "restore", err)
		},
	})
	if err != nil {
		m.onOpResult(session, "restore", err)
	}
}

// restoreCanceledBridge restores the original customer↔agent bridge after a
// cancel raced with the consult target's bridge confirmation, and releases the
// consult target leg.
func (m *ConsultManager) restoreCanceledBridge(session *consultSession, view ConsultView) {
	if session == nil {
		return
	}
	_, err := m.connect.Connect(context.Background(), ConnectRequest{
		CallKey:      session.key,
		SourceLegID:  view.CustomerLegID,
		TargetLegID:  view.AgentLegID,
		ReleaseLegID: view.TargetLegID,
		OnComplete: func(_ ConnectResult, err error) {
			m.onCanceledBridgeRestored(session, view, err)
		},
	})
	if err != nil {
		m.onCanceledBridgeRestored(session, view, err)
	}
}

func (m *ConsultManager) onCanceledBridgeRestored(session *consultSession, view ConsultView, err error) {
	m.mu.Lock()
	if m.sessions[session.key] != session {
		m.mu.Unlock()
		return
	}
	delete(m.sessions, session.key)
	m.mu.Unlock()
	m.stopHoldMusic(session)
	m.clearHold(session.key, view.CustomerLegID)
	if err != nil {
		m.logger.Warn("consult cancel restore failed",
			"call_id", view.CallID, "target", view.TargetDeviceNumber, "error", err)
		if view.TargetLegID != "" && view.TargetLegID != view.AgentLegID && view.TargetLegID != view.CustomerLegID {
			m.hangupLeg(session.key, view.TargetLegID)
		}
		return
	}
	m.logger.Info("consult canceled",
		"call_id", view.CallID, "target", view.TargetDeviceNumber, "target_leg", view.TargetLegID)
}

// CallEvent implements telephony.CallEventSink.
func (m *ConsultManager) CallEvent(key CallKey, event *esl.Event) {
	if m == nil || event == nil {
		return
	}
	switch event.Name() {
	case "CHANNEL_HANGUP_COMPLETE", "CHANNEL_DESTROY":
	default:
		return
	}
	leg := event.UniqueID()
	if leg == "" {
		return
	}
	m.mu.Lock()
	session := m.sessions[key]
	if session == nil {
		m.mu.Unlock()
		return
	}
	view := session.view
	m.mu.Unlock()
	switch leg {
	case view.CustomerLegID:
		go m.handleCustomerHangup(session)
	case view.AgentLegID:
		go m.handleAgentHangup(session)
	default:
		if view.TargetLegID != "" && leg == view.TargetLegID {
			go m.handleTargetHangup(session)
		}
	}
}

// CallClosed implements telephony.CallEventSink.
func (m *ConsultManager) CallClosed(key CallKey) {
	if m == nil {
		return
	}
	m.mu.Lock()
	session := m.sessions[key]
	delete(m.sessions, key)
	m.mu.Unlock()
	if session != nil {
		m.stopHoldMusic(session)
		m.logger.Info("consult ended with call", "call_id", key.ID)
	}
}

func (m *ConsultManager) handleCustomerHangup(session *consultSession) {
	m.mu.Lock()
	if m.sessions[session.key] != session {
		m.mu.Unlock()
		return
	}
	view := session.view
	delete(m.sessions, session.key)
	m.mu.Unlock()
	m.stopHoldMusic(session)
	m.connect.CancelCall(session.key)
	m.clearHold(session.key, view.CustomerLegID)
	if view.TargetLegID != "" && view.TargetLegID != view.AgentLegID && view.TargetLegID != view.CustomerLegID {
		m.hangupLeg(session.key, view.TargetLegID)
	}
	m.logger.Info("consult canceled: customer hung up",
		"call_id", view.CallID, "target", view.TargetDeviceNumber, "target_leg", view.TargetLegID)
}

func (m *ConsultManager) handleAgentHangup(session *consultSession) {
	m.mu.Lock()
	if m.sessions[session.key] != session {
		m.mu.Unlock()
		return
	}
	view := session.view
	switch session.view.State {
	case ConsultRinging, consultStarting, ConsultCanceling:
		delete(m.sessions, session.key)
		m.mu.Unlock()
		m.connect.CancelCall(session.key)
		m.stopHoldMusic(session)
		m.clearHold(session.key, view.CustomerLegID)
		m.logger.Info("consult canceled: agent hung up", "call_id", view.CallID)
		return
	case ConsultTalking:
		if view.TargetLegID == "" {
			delete(m.sessions, session.key)
			m.mu.Unlock()
			m.connect.CancelCall(session.key)
			m.stopHoldMusic(session)
			m.clearHold(session.key, view.CustomerLegID)
			return
		}
		session.view.State = ConsultCompleting
		session.view.LastError = ""
		m.mu.Unlock()
		m.stopHoldMusic(session)
		_, err := m.connect.Connect(context.Background(), ConnectRequest{
			CallKey:     session.key,
			SourceLegID: view.CustomerLegID,
			TargetLegID: view.TargetLegID,
			OnComplete: func(_ ConnectResult, err error) {
				m.onOpResult(session, "agent-complete", err)
			},
		})
		if err != nil {
			m.onOpResult(session, "agent-complete", err)
		}
		return
	default:
		m.mu.Unlock()
		return
	}
}

func (m *ConsultManager) handleTargetHangup(session *consultSession) {
	m.mu.Lock()
	if m.sessions[session.key] != session || session.view.State != ConsultTalking {
		m.mu.Unlock()
		return
	}
	view := session.view
	if view.AgentLegID == "" || !m.legActiveLockedOK(session.key, view.AgentLegID) {
		session.view.State = ConsultCanceling
		delete(m.sessions, session.key)
		m.mu.Unlock()
		m.stopHoldMusic(session)
		m.clearHold(session.key, view.CustomerLegID)
		return
	}
	session.view.State = ConsultCanceling
	session.view.LastError = ""
	m.mu.Unlock()
	m.logger.Info("consult target hung up; restoring agent", "call_id", view.CallID, "target_leg", view.TargetLegID)
	m.startRestore(session)
}

func (m *ConsultManager) dropSession(session *consultSession) {
	if session == nil {
		return
	}
	m.mu.Lock()
	if m.sessions[session.key] == session {
		delete(m.sessions, session.key)
	}
	m.mu.Unlock()
}

func (m *ConsultManager) legActive(key CallKey, legID string) bool {
	if legID == "" || m.calls == nil {
		return false
	}
	call, ok := m.calls.Get(key)
	if !ok {
		return false
	}
	leg, ok := call.Snapshot().Leg(legID)
	return ok && leg.State != string(LegEnded)
}

// legActiveLockedOK is legActive for callers that already hold m.mu. It only
// reads the telephony runtime snapshot; telephony never calls back into
// ConsultManager while holding its own state lock.
func (m *ConsultManager) legActiveLockedOK(key CallKey, legID string) bool {
	return m.legActive(key, legID)
}

func (m *ConsultManager) setHold(ctx context.Context, key CallKey, leg string) error {
	node, ok := m.nodes.Get(key.Node)
	if !ok || !node.Connected() {
		return ErrNodeUnavailable
	}
	if _, err := node.API(ctx, "uuid_setvar "+leg+" "+consultHoldVariable+" true"); err != nil {
		return err
	}
	return nil
}

func (m *ConsultManager) clearHold(key CallKey, leg string) {
	if m == nil || m.nodes == nil || leg == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), consultCommandTimeout)
	defer cancel()
	node, ok := m.nodes.Get(key.Node)
	if !ok || !node.Connected() {
		return
	}
	if _, err := node.API(ctx, "uuid_setvar "+leg+" "+consultHoldVariable); err != nil && !esl.IsGoneChannel(err) {
		m.logger.Debug("consult clear hold failed", "call_id", key.ID, "leg_id", leg, "error", err)
	}
}

func (m *ConsultManager) hangupLeg(key CallKey, leg string) {
	if m == nil || m.nodes == nil || leg == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), consultCommandTimeout)
	defer cancel()
	node, ok := m.nodes.Get(key.Node)
	if !ok || !node.Connected() {
		return
	}
	if err := node.Hangup(ctx, leg, "NORMAL_CLEARING"); err != nil && !esl.IsGoneChannel(err) {
		m.logger.Debug("consult hangup leg failed", "call_id", key.ID, "leg_id", leg, "error", err)
	}
}

func (m *ConsultManager) startHoldMusic(session *consultSession) {
	if m == nil || m.media == nil || m.holdSound == "" || session == nil {
		return
	}
	m.mu.Lock()
	if m.sessions[session.key] != session || session.view.State != ConsultTalking {
		m.mu.Unlock()
		return
	}
	key, leg := session.key, session.view.CustomerLegID
	m.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), consultCommandTimeout)
	defer cancel()
	if err := m.media.Start(ctx, key, leg, m.holdSound); err != nil {
		m.logger.Warn("consult hold music failed", "call_id", key.ID, "leg_id", leg, "error", err)
		return
	}
	m.mu.Lock()
	still := m.sessions[session.key] == session && session.view.State == ConsultTalking
	m.mu.Unlock()
	if !still {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), consultCommandTimeout)
		defer stopCancel()
		_ = m.media.Stop(stopCtx, key, leg)
	}
}

func (m *ConsultManager) stopHoldMusic(session *consultSession) {
	if m == nil || m.media == nil || session == nil {
		return
	}
	key, leg := session.key, session.view.CustomerLegID
	if leg == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), consultCommandTimeout)
	defer cancel()
	if err := m.media.Stop(ctx, key, leg); err != nil && !esl.IsGoneChannel(err) {
		m.logger.Debug("consult stop hold music failed", "call_id", key.ID, "leg_id", leg, "error", err)
	}
}

// Close releases sessions during shutdown. It does not hang up calls.
func (m *ConsultManager) Close() {
	if m == nil {
		return
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	sessions := make([]*consultSession, 0, len(m.sessions))
	for _, session := range m.sessions {
		sessions = append(sessions, session)
	}
	m.sessions = make(map[CallKey]*consultSession)
	m.mu.Unlock()
	for _, session := range sessions {
		m.stopHoldMusic(session)
	}
}
