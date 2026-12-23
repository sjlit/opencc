package monitor

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/logger"
	"github.com/sjlit/opencc/internal/telephony/edge"
)

// MonitorMode is the initial media mode of an eavesdrop session.
type MonitorMode string

const (
	MonitorListen  MonitorMode = "listen"
	MonitorWhisper MonitorMode = "whisper"
	MonitorBarge   MonitorMode = "barge"
)

// WhisperTarget selects which side of the monitored call hears the supervisor
// in whisper mode. Target is the leg resolved by the monitor; peer is the other
// side of the same bridge.
type WhisperTarget string

const (
	WhisperTargetTarget WhisperTarget = "target"
	WhisperTargetPeer   WhisperTarget = "peer"
)

const (
	monitorStateStarting    = "starting"
	monitorStateOriginating = "originating"
	monitorStateActive      = "active"
	monitorStateEnding      = "ending"
	monitorStateEnded       = "ended"
	monitorStateFailed      = "failed"

	monitorRetention      = 10 * time.Minute
	monitorOriginateGrace = 15 * time.Second
	monitorEndingGrace    = 30 * time.Second
	monitorDefaultTimeout = 30 * time.Second
	monitorMaxTimeout     = 120 * time.Second
)

var (
	ErrMonitorUnavailable      = errors.New("monitor manager is unavailable")
	ErrMonitorNotFound         = errors.New("monitor not found")
	ErrMonitorNotActive        = errors.New("monitor is not active")
	ErrMonitorAlreadyActive    = errors.New("target call already has a monitor")
	ErrMonitorTargetNotFound   = errors.New("monitor target not found")
	ErrMonitorTargetAmbiguous  = errors.New("monitor target exists on multiple nodes; specify node")
	ErrMonitorTargetNotActive  = errors.New("monitor target has no active call")
	ErrMonitorTargetNotBridged = errors.New("monitor target call is not bridged")
	ErrMonitorTargetHeld       = errors.New("monitor target call is held")
	ErrMonitorSupervisorBusy   = errors.New("supervisor is busy")
	ErrMonitorSupervisorTarget = errors.New("supervisor is the monitored target")
	ErrMonitorCrossNode        = errors.New("target node is not allowed for this domain")
	ErrMonitorDTMFDisabled     = errors.New("dtmf monitor control is disabled")
)

// MonitorRequest asks opencc to originate a supervisor endpoint and attach it
// to an existing bridged call with the FreeSWITCH eavesdrop application.
// Exactly one of TargetCallID and TargetDeviceNumber must be set.
type MonitorRequest struct {
	Domain                 string
	SupervisorDeviceNumber string
	TargetCallID           string
	TargetDeviceNumber     string
	Node                   string
	Mode                   MonitorMode
	WhisperTo              WhisperTarget
	DTMFControl            bool
	Timeout                time.Duration
}

// MonitorState is the public state of one monitor session. ended/failed
// sessions are retained briefly so an API caller can observe the final result.
type MonitorState struct {
	ID                     string        `json:"id"`
	Domain                 string        `json:"domain"`
	Node                   string        `json:"node"`
	SupervisorDeviceNumber string        `json:"supervisor_device_number"`
	SupervisorLegID        string        `json:"supervisor_leg_id,omitempty"`
	TargetCallID           string        `json:"target_call_id"`
	TargetDeviceNumber     string        `json:"target_device_number,omitempty"`
	TargetLegID            string        `json:"target_leg_id"`
	Mode                   MonitorMode   `json:"mode"`
	WhisperTo              WhisperTarget `json:"whisper_side,omitempty"`
	DTMFControl            bool          `json:"dtmf_control"`
	State                  string        `json:"state"`
	JobID                  string        `json:"job_id,omitempty"`
	RequestedAt            time.Time     `json:"requested_at"`
	AnsweredAt             *time.Time    `json:"answered_at,omitempty"`
	EndedAt                *time.Time    `json:"ended_at,omitempty"`
	EndReason              string        `json:"end_reason,omitempty"`
	Error                  string        `json:"error,omitempty"`
}

type monitorSession struct {
	state      MonitorState
	targetKey  CallKey
	supervisor DeviceKey
	timeout    time.Duration
	reserved   bool
	endingAt   time.Time
}

// MonitorManager owns monitor session state and the eavesdrop originate
// lifecycle. It is a CallEventSink and must be registered on the telephony
// Manager after construction.
type MonitorManager struct {
	calls          *Manager
	nodes          *esl.NodeManager
	domains        *DomainRouter
	edge           edge.Config
	logger         *slog.Logger
	onStateChanged func(domain string)

	mutex        sync.Mutex
	monitors     map[string]*monitorSession
	byTarget     map[CallKey]string
	bySupervisor map[DeviceKey]string
	closed       bool
}

type MonitorOption func(*MonitorManager)

// WithMonitorEdge configures how the supervisor leg reaches an endpoint that
// registers through an external SIP edge.
func WithMonitorEdge(cfg edge.Config) MonitorOption {
	return func(m *MonitorManager) {
		m.edge = cfg
	}
}

// WithMonitorStateChange registers a non-blocking notification invoked after
// monitor session state changes. The callback must not block the manager lock.
func WithMonitorStateChange(fn func(domain string)) MonitorOption {
	return func(m *MonitorManager) {
		m.onStateChanged = fn
	}
}

func (m *MonitorManager) notifyChangedLocked(domain string) {
	if m == nil || m.onStateChanged == nil || domain == "" {
		return
	}
	m.onStateChanged(domain)
}

func NewMonitorManager(calls *Manager, nodes *esl.NodeManager, domains *DomainRouter, logger *slog.Logger, opts ...MonitorOption) *MonitorManager {
	if logger == nil {
		logger = slog.Default()
	}
	m := &MonitorManager{
		calls:        calls,
		nodes:        nodes,
		domains:      domains,
		logger:       logger,
		monitors:     make(map[string]*monitorSession),
		byTarget:     make(map[CallKey]string),
		bySupervisor: make(map[DeviceKey]string),
	}
	for _, opt := range opts {
		opt(m)
	}
	return m
}

// Run expires monitor sessions that never produced a usable supervisor call.
func (m *MonitorManager) Run(ctx context.Context) {
	if m == nil {
		return
	}
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			for _, target := range m.expire() {
				m.hangupAsync(target.node, target.legID)
			}
		}
	}
}

type monitorHangup struct {
	node  string
	legID string
}

// Close finalizes every live monitor session and hangs up supervisor legs. It
// must run before the ESL node clients are closed.
func (m *MonitorManager) Close() {
	if m == nil {
		return
	}
	m.mutex.Lock()
	if m.closed {
		m.mutex.Unlock()
		return
	}
	m.closed = true
	hangups := make([]monitorHangup, 0, len(m.monitors))
	for _, session := range m.monitors {
		switch session.state.State {
		case monitorStateEnded, monitorStateFailed:
			continue
		}
		leg := session.state.SupervisorLegID
		if leg == "" {
			leg = session.state.ID
		}
		hangups = append(hangups, monitorHangup{node: session.state.Node, legID: leg})
		m.finalizeLocked(session, monitorStateEnded, "shutdown", "")
	}
	m.mutex.Unlock()
	var wait sync.WaitGroup
	for _, hangup := range hangups {
		wait.Add(1)
		go func(hangup monitorHangup) {
			defer wait.Done()
			m.hangupSync(hangup.node, hangup.legID)
		}(hangup)
	}
	wait.Wait()
}

func (m *MonitorManager) expire() []monitorHangup {
	if m == nil {
		return nil
	}
	now := time.Now()
	var hangups []monitorHangup
	m.mutex.Lock()
	defer m.mutex.Unlock()
	for id, session := range m.monitors {
		switch session.state.State {
		case monitorStateStarting, monitorStateOriginating:
			if now.Sub(session.state.RequestedAt) > session.timeout+monitorOriginateGrace {
				m.finalizeLocked(session, monitorStateFailed, "no_answer", "supervisor did not answer")
				if session.state.SupervisorLegID != "" {
					hangups = append(hangups, monitorHangup{node: session.state.Node, legID: session.state.SupervisorLegID})
				}
			}
		case monitorStateEnding:
			if !session.endingAt.IsZero() && now.Sub(session.endingAt) > monitorEndingGrace {
				leg := session.state.SupervisorLegID
				if leg == "" {
					leg = session.state.ID
				}
				m.finalizeLocked(session, monitorStateEnded, session.state.EndReason, "")
				hangups = append(hangups, monitorHangup{node: session.state.Node, legID: leg})
			}
		case monitorStateEnded, monitorStateFailed:
			if session.state.EndedAt != nil && now.Sub(*session.state.EndedAt) > monitorRetention {
				domain := session.state.Domain
				delete(m.monitors, id)
				m.notifyChangedLocked(domain)
			}
		}
	}
	return hangups
}

// Start creates a monitor session and submits the supervisor originate. The
// call is asynchronous; callers poll Get/List for the final state.
func (m *MonitorManager) Start(ctx context.Context, req MonitorRequest) (MonitorState, error) {
	if m == nil || m.calls == nil || m.nodes == nil {
		return MonitorState{}, ErrMonitorUnavailable
	}
	domain := NormalizeDomain(req.Domain)
	if domain == "" || !domainPattern.MatchString(domain) {
		return MonitorState{}, fmt.Errorf("%w: invalid domain", ErrInvalidArgument)
	}
	supervisor := strings.TrimSpace(req.SupervisorDeviceNumber)
	if supervisor == "" || len(supervisor) > 64 || !deviceNumberPattern.MatchString(supervisor) {
		return MonitorState{}, fmt.Errorf("%w: invalid supervisor", ErrInvalidArgument)
	}
	target, info, err := m.resolveTarget(ctx, domain, req)
	if err != nil {
		return MonitorState{}, err
	}
	if supervisor == target.deviceNumber {
		return MonitorState{}, ErrMonitorSupervisorTarget
	}
	for _, leg := range info.Legs {
		if strings.TrimSpace(leg.DeviceNumber) == supervisor {
			return MonitorState{}, ErrMonitorSupervisorTarget
		}
	}
	if target.node != "" {
		if err := m.checkNode(domain, target.node); err != nil {
			return MonitorState{}, err
		}
	}

	mode := req.Mode
	switch mode {
	case "":
		mode = MonitorListen
	case MonitorListen, MonitorWhisper, MonitorBarge:
	default:
		return MonitorState{}, fmt.Errorf("%w: invalid monitor mode", ErrInvalidArgument)
	}
	whisperTo := req.WhisperTo
	if mode == MonitorWhisper {
		if whisperTo == "" {
			whisperTo = WhisperTargetTarget
		}
		switch whisperTo {
		case WhisperTargetTarget, WhisperTargetPeer:
		default:
			return MonitorState{}, fmt.Errorf("%w: invalid whisper_to", ErrInvalidArgument)
		}
	} else {
		if whisperTo != "" && whisperTo != WhisperTargetTarget {
			return MonitorState{}, fmt.Errorf("%w: whisper_to requires whisper mode", ErrInvalidArgument)
		}
		whisperTo = ""
	}
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = monitorDefaultTimeout
	}
	if timeout > monitorMaxTimeout {
		timeout = monitorMaxTimeout
	}
	if timeout < 5*time.Second {
		return MonitorState{}, fmt.Errorf("%w: timeout must be at least 5 seconds", ErrInvalidArgument)
	}

	monitorID := uuid.NewString()
	now := time.Now()
	session := &monitorSession{
		state: MonitorState{
			ID:                     monitorID,
			Domain:                 domain,
			Node:                   target.node,
			SupervisorDeviceNumber: supervisor,
			TargetCallID:           target.key.ID,
			TargetDeviceNumber:     target.deviceNumber,
			TargetLegID:            target.legID,
			Mode:                   mode,
			WhisperTo:              whisperTo,
			DTMFControl:            req.DTMFControl,
			State:                  monitorStateStarting,
			RequestedAt:            now,
		},
		targetKey:  target.key,
		supervisor: NewDeviceKey(domain, supervisor),
		timeout:    timeout,
	}

	m.mutex.Lock()
	if m.closed {
		m.mutex.Unlock()
		return MonitorState{}, ErrMonitorUnavailable
	}
	if id, ok := m.byTarget[target.key]; ok && m.monitors[id] != nil {
		m.mutex.Unlock()
		return MonitorState{}, ErrMonitorAlreadyActive
	}
	if m.bySupervisor[session.supervisor] != "" {
		m.mutex.Unlock()
		return MonitorState{}, ErrMonitorSupervisorBusy
	}
	m.monitors[monitorID] = session
	m.byTarget[target.key] = monitorID
	m.bySupervisor[session.supervisor] = monitorID
	m.notifyChangedLocked(domain)
	m.mutex.Unlock()

	if err := m.calls.TryReserveDevice(domain, supervisor, monitorID, target.node); err != nil {
		m.mutex.Lock()
		m.removeMappingsLocked(session)
		delete(m.monitors, monitorID)
		m.notifyChangedLocked(domain)
		m.mutex.Unlock()
		if errors.Is(err, ErrDeviceBusy) {
			return MonitorState{}, ErrMonitorSupervisorBusy
		}
		return MonitorState{}, err
	}
	m.mutex.Lock()
	session.reserved = true
	m.mutex.Unlock()

	command := buildMonitorOriginate(session, target, mode, whisperTo, req.DTMFControl, timeout, m.edge)
	node, ok := m.nodes.Get(target.node)
	if !ok || !node.Connected() || (m.calls != nil && !m.calls.NodeReady(target.node)) {
		m.failStart(session, ErrNodeUnavailable)
		return MonitorState{}, ErrNodeUnavailable
	}
	jobID, err := node.BGAPI(ctx, command)
	if err != nil {
		m.failStart(session, err)
		return MonitorState{}, fmt.Errorf("monitor originate: %w", err)
	}

	m.mutex.Lock()
	if session.state.State == monitorStateStarting {
		session.state.State = monitorStateOriginating
		session.state.JobID = jobID
		m.notifyChangedLocked(domain)
	}
	state := cloneMonitorState(session)
	m.mutex.Unlock()
	m.logger.Info("monitor requested",
		"monitor_id", monitorID,
		"domain", domain,
		"node", target.node,
		"supervisor", logger.MaskNumber(supervisor),
		"target_call_id", target.key.ID,
		"target_leg", target.legID,
		"mode", mode,
		"whisper_to", whisperTo,
		"dtmf_control", req.DTMFControl,
		"job_id", jobID,
	)
	return state, nil
}

func (m *MonitorManager) failStart(session *monitorSession, err error) {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	m.finalizeLocked(session, monitorStateFailed, "originate_failed", err.Error())
	m.logger.Warn("monitor originate failed",
		"monitor_id", session.state.ID,
		"domain", session.state.Domain,
		"supervisor", logger.MaskNumber(session.state.SupervisorDeviceNumber),
		"error", err,
	)
}

// Stop hangs up the supervisor leg. The monitor state is finalized by the
// subsequent CHANNEL_HANGUP_COMPLETE event.
func (m *MonitorManager) Stop(ctx context.Context, domain, id string) error {
	session, node, err := m.activeSession(ctx, domain, id)
	if err != nil {
		return err
	}
	m.mutex.Lock()
	if session.state.State == monitorStateEnding || session.state.State == monitorStateEnded || session.state.State == monitorStateFailed {
		m.mutex.Unlock()
		return ErrMonitorNotActive
	}
	session.state.State = monitorStateEnding
	session.state.EndReason = "stopped"
	session.endingAt = time.Now()
	leg := session.state.SupervisorLegID
	m.notifyChangedLocked(session.state.Domain)
	m.mutex.Unlock()

	m.logger.Info("monitor stop requested", "monitor_id", id, "node", session.state.Node, "supervisor_leg", leg)
	if leg == "" {
		// origination_uuid is the monitor ID, so we can kill the channel even
		// before CHANNEL_CREATE arrives. If it is not created yet, the event
		// sink will hang it up as soon as it appears.
		leg = session.state.ID
	}
	if _, err := node.API(ctx, "uuid_kill "+leg+" NORMAL_CLEARING"); err != nil {
		m.logger.Debug("monitor stop before answer", "monitor_id", id, "error", err)
	}
	return nil
}

// SetMode changes the media mode of an active session using eavesdrop's DTMF
// control. The state is updated after the DTMF command is accepted.
func (m *MonitorManager) SetMode(ctx context.Context, domain, id string, mode MonitorMode, whisperTo WhisperTarget) (MonitorState, error) {
	session, node, err := m.activeSession(ctx, domain, id)
	if err != nil {
		return MonitorState{}, err
	}
	switch mode {
	case MonitorListen, MonitorWhisper, MonitorBarge:
	default:
		return MonitorState{}, fmt.Errorf("%w: invalid monitor mode", ErrInvalidArgument)
	}
	if mode == MonitorWhisper {
		if whisperTo == "" {
			whisperTo = WhisperTargetTarget
		}
		switch whisperTo {
		case WhisperTargetTarget, WhisperTargetPeer:
		default:
			return MonitorState{}, fmt.Errorf("%w: invalid whisper_to", ErrInvalidArgument)
		}
	} else {
		if whisperTo != "" && whisperTo != WhisperTargetTarget {
			return MonitorState{}, fmt.Errorf("%w: whisper_to requires whisper mode", ErrInvalidArgument)
		}
		whisperTo = ""
	}

	m.mutex.Lock()
	if session.state.State != monitorStateActive {
		m.mutex.Unlock()
		return MonitorState{}, ErrMonitorNotActive
	}
	if !session.state.DTMFControl {
		m.mutex.Unlock()
		return MonitorState{}, ErrMonitorDTMFDisabled
	}
	leg := session.state.SupervisorLegID
	m.mutex.Unlock()
	if leg == "" {
		return MonitorState{}, ErrMonitorNotActive
	}
	digit := monitorModeDigit(mode, whisperTo)
	if _, err := node.API(ctx, "uuid_recv_dtmf "+leg+" "+digit); err != nil {
		return MonitorState{}, fmt.Errorf("change monitor mode: %w", err)
	}
	m.mutex.Lock()
	if session.state.State == monitorStateActive {
		session.state.Mode = mode
		session.state.WhisperTo = whisperTo
		m.notifyChangedLocked(session.state.Domain)
	}
	state := cloneMonitorState(session)
	m.mutex.Unlock()
	m.logger.Info("monitor mode changed",
		"monitor_id", id, "mode", mode, "whisper_to", whisperTo, "dtmf_digit", digit)
	return state, nil
}

func (m *MonitorManager) Get(ctx context.Context, domain, id string) (MonitorState, error) {
	if m == nil {
		return MonitorState{}, ErrMonitorUnavailable
	}
	domain = NormalizeDomain(domain)
	m.mutex.Lock()
	defer m.mutex.Unlock()
	session, ok := m.monitors[strings.TrimSpace(id)]
	if !ok || (domain != "" && session.state.Domain != domain) {
		return MonitorState{}, ErrMonitorNotFound
	}
	return cloneMonitorState(session), nil
}

func (m *MonitorManager) List(ctx context.Context, domain string, all bool) []MonitorState {
	if m == nil {
		return []MonitorState{}
	}
	domain = NormalizeDomain(domain)
	m.mutex.Lock()
	defer m.mutex.Unlock()
	result := make([]MonitorState, 0, len(m.monitors))
	for _, session := range m.monitors {
		if domain != "" && session.state.Domain != domain {
			continue
		}
		if !all && (session.state.State == monitorStateEnded || session.state.State == monitorStateFailed) {
			continue
		}
		result = append(result, cloneMonitorState(session))
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].RequestedAt.Equal(result[j].RequestedAt) {
			return result[i].ID < result[j].ID
		}
		return result[i].RequestedAt.After(result[j].RequestedAt)
	})
	return result
}

func (m *MonitorManager) activeSession(ctx context.Context, domain, id string) (*monitorSession, *esl.Client, error) {
	if m == nil || m.nodes == nil {
		return nil, nil, ErrMonitorUnavailable
	}
	domain = NormalizeDomain(domain)
	id = strings.TrimSpace(id)
	m.mutex.Lock()
	session, ok := m.monitors[id]
	if !ok || (domain != "" && session.state.Domain != domain) {
		m.mutex.Unlock()
		return nil, nil, ErrMonitorNotFound
	}
	state := session.state.State
	nodeName := session.state.Node
	m.mutex.Unlock()
	if state == monitorStateEnded || state == monitorStateFailed || state == monitorStateEnding {
		return nil, nil, ErrMonitorNotActive
	}
	node, ok := m.nodes.Get(nodeName)
	if !ok || !node.Connected() {
		return nil, nil, ErrNodeUnavailable
	}
	return session, node, nil
}

type monitorTarget struct {
	key          CallKey
	node         string
	deviceNumber string
	legID        string
	domain       string
}

func (m *MonitorManager) resolveTarget(ctx context.Context, domain string, req MonitorRequest) (monitorTarget, CallInfo, error) {
	callID := strings.TrimSpace(req.TargetCallID)
	targetDeviceNumber := strings.TrimSpace(req.TargetDeviceNumber)
	if (callID == "") == (targetDeviceNumber == "") {
		return monitorTarget{}, CallInfo{}, fmt.Errorf("%w: exactly one of target_call_id or target_device_number is required", ErrInvalidArgument)
	}
	if targetDeviceNumber != "" && !deviceNumberPattern.MatchString(targetDeviceNumber) {
		return monitorTarget{}, CallInfo{}, fmt.Errorf("%w: invalid target_device_number", ErrInvalidArgument)
	}

	var key CallKey
	if callID != "" {
		node := strings.TrimSpace(req.Node)
		if node != "" {
			key = CallKey{Node: node, ID: callID}
			if _, ok := m.calls.Get(key); !ok {
				return monitorTarget{}, CallInfo{}, ErrMonitorTargetNotFound
			}
		} else {
			calls := m.calls.FindByID(domain, callID)
			switch len(calls) {
			case 0:
				return monitorTarget{}, CallInfo{}, ErrMonitorTargetNotFound
			case 1:
				key = calls[0].Key()
			default:
				return monitorTarget{}, CallInfo{}, ErrMonitorTargetAmbiguous
			}
		}
		call, ok := m.calls.Get(key)
		if !ok {
			return monitorTarget{}, CallInfo{}, ErrMonitorTargetNotFound
		}
		info := call.Snapshot()
		if info.Domain != "" && NormalizeDomain(info.Domain) != domain {
			return monitorTarget{}, CallInfo{}, ErrMonitorTargetNotFound
		}
		leg, err := chooseMonitorLeg(info)
		if err != nil {
			return monitorTarget{}, CallInfo{}, err
		}
		return monitorTarget{
			key:          key,
			node:         key.Node,
			deviceNumber: strings.TrimSpace(leg.DeviceNumber),
			legID:        leg.LegID,
			domain:       domain,
		}, info, nil
	}

	binding, ok := m.calls.DeviceBinding(domain, targetDeviceNumber)
	if !ok || binding.CallKey.ID == "" {
		return monitorTarget{}, CallInfo{}, ErrMonitorTargetNotActive
	}
	call, ok := m.calls.Get(binding.CallKey)
	if !ok {
		return monitorTarget{}, CallInfo{}, ErrMonitorTargetNotActive
	}
	info := call.Snapshot()
	if info.Domain != "" && NormalizeDomain(info.Domain) != domain {
		return monitorTarget{}, CallInfo{}, ErrMonitorTargetNotActive
	}
	// Pick a bridged leg that actually belongs to the requested device. A
	// device can appear on more than one leg of the same call; if none of its
	// legs are bridged, do not silently monitor a different party.
	bound := make(map[string]struct{}, len(binding.LegIDs)+1)
	if binding.LegID != "" {
		bound[binding.LegID] = struct{}{}
	}
	for key := range binding.LegIDs {
		bound[key.ID] = struct{}{}
	}
	for i := range info.Legs {
		item := &info.Legs[i]
		if item.State != string(LegBridged) {
			continue
		}
		if _, ok := bound[item.LegID]; !ok {
			continue
		}
		if item.Held {
			return monitorTarget{}, CallInfo{}, ErrMonitorTargetHeld
		}
		return monitorTarget{
			key:          binding.CallKey,
			node:         binding.CallKey.Node,
			deviceNumber: targetDeviceNumber,
			legID:        item.LegID,
			domain:       domain,
		}, info, nil
	}
	return monitorTarget{}, CallInfo{}, ErrMonitorTargetNotBridged
}

func chooseMonitorLeg(info CallInfo) (LegInfo, error) {
	if info.State != StateBridged.String() {
		return LegInfo{}, ErrMonitorTargetNotBridged
	}
	var agent, alternate, primary *LegInfo
	for i := range info.Legs {
		item := &info.Legs[i]
		if item.State != string(LegBridged) || !legIDPattern.MatchString(item.LegID) {
			continue
		}
		if item.LegRole == "agent" && agent == nil {
			agent = item
		}
		if !item.Primary && alternate == nil {
			alternate = item
		}
		if item.Primary && primary == nil {
			primary = item
		}
	}
	var chosen *LegInfo
	switch {
	case agent != nil:
		chosen = agent
	case alternate != nil:
		chosen = alternate
	case primary != nil:
		chosen = primary
	default:
		return LegInfo{}, ErrMonitorTargetNotBridged
	}
	if chosen.Held {
		return LegInfo{}, ErrMonitorTargetHeld
	}
	return *chosen, nil
}

func (m *MonitorManager) checkNode(domain, node string) error {
	if node == "" {
		return ErrMonitorTargetNotActive
	}
	if m.domains != nil {
		if _, ok := m.domains.Nodes(domain); !ok {
			return fmt.Errorf("%w: %s", ErrDomainNotConfigured, domain)
		}
		if !m.domains.Allowed(domain, node) {
			return ErrMonitorCrossNode
		}
	}
	if m.nodes == nil {
		return ErrNodeUnavailable
	}
	client, ok := m.nodes.Get(node)
	if !ok || !client.Connected() {
		return ErrNodeUnavailable
	}
	return nil
}

func buildMonitorOriginate(session *monitorSession, target monitorTarget, mode MonitorMode, whisperTo WhisperTarget, dtmf bool, timeout time.Duration, edgeCfg edge.Config) string {
	vars := map[string]string{
		"origination_uuid":             session.state.ID,
		"origination_caller_id_name":   "supervisor",
		"origination_caller_id_number": session.state.SupervisorDeviceNumber,
		"originate_timeout":            strconv.Itoa(int(timeout / time.Second)),
		"ignore_early_media":           "true",
		"cc_call_id":                   session.state.ID,
		"cc_domain":                    session.state.Domain,
		"cc_device_number":             session.state.SupervisorDeviceNumber,
		"cc_leg_role":                  "supervisor",
		"cc_primary_leg":               "true",
		"cc_scene":                     "monitor",
		"cc_monitor_call_id":           target.key.ID,
		"cc_monitor_leg_id":            target.legID,
		"cc_monitor_mode":              string(mode),
		"eavesdrop_enable_dtmf":        strconv.FormatBool(dtmf),
		"eavesdrop_bridge_aleg":        "true",
		"eavesdrop_bridge_bleg":        "true",
	}
	whisperAleg := false
	whisperBleg := false
	switch mode {
	case MonitorWhisper:
		if whisperTo == WhisperTargetPeer {
			whisperAleg = true
		} else {
			whisperBleg = true
		}
	case MonitorBarge:
		whisperAleg = true
		whisperBleg = true
	}
	vars["eavesdrop_whisper_aleg"] = strconv.FormatBool(whisperAleg)
	vars["eavesdrop_whisper_bleg"] = strconv.FormatBool(whisperBleg)

	endpoint, edgeVars := edgeCfg.UserEndpoint(session.state.Domain, session.state.SupervisorDeviceNumber)
	for key, value := range edgeVars {
		if _, ok := vars[key]; !ok {
			vars[key] = value
		}
	}
	edgeCfg.ApplyCallID(vars, session.state.ID)

	keys := make([]string, 0, len(vars))
	for key := range vars {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var command strings.Builder
	command.WriteString("originate {")
	for i, key := range keys {
		if i > 0 {
			command.WriteByte(',')
		}
		command.WriteString(key)
		command.WriteByte('=')
		command.WriteString(vars[key])
	}
	command.WriteString("}")
	command.WriteString(endpoint)
	command.WriteString(" &eavesdrop(")
	command.WriteString(target.legID)
	command.WriteByte(')')
	return command.String()
}

func monitorModeDigit(mode MonitorMode, whisperTo WhisperTarget) string {
	switch mode {
	case MonitorListen:
		return "0"
	case MonitorBarge:
		return "3"
	case MonitorWhisper:
		if whisperTo == WhisperTargetPeer {
			return "1"
		}
		return "2"
	default:
		return "0"
	}
}

// CallEvent implements telephony.CallEventSink.
func (m *MonitorManager) CallEvent(key CallKey, event *esl.Event) {
	if m == nil || event == nil {
		return
	}
	m.mutex.Lock()
	if session := m.monitors[key.ID]; session != nil {
		m.handleSupervisorEventLocked(session, event)
		hangupLeg := ""
		if event.Name() == "CHANNEL_CREATE" && session.state.State == monitorStateEnding {
			hangupLeg = session.state.SupervisorLegID
		}
		nodeName := session.state.Node
		m.mutex.Unlock()
		if hangupLeg != "" {
			m.hangupAsync(nodeName, hangupLeg)
		}
		return
	}
	monitorID, ok := m.byTarget[key]
	if !ok {
		m.mutex.Unlock()
		return
	}
	session := m.monitors[monitorID]
	m.mutex.Unlock()
	if session != nil {
		m.handleTargetEvent(session, event)
	}
}

func (m *MonitorManager) handleSupervisorEventLocked(session *monitorSession, event *esl.Event) {
	switch event.Name() {
	case "CHANNEL_CREATE":
		if session.state.SupervisorLegID == "" {
			session.state.SupervisorLegID = event.UniqueID()
		}
	case "CHANNEL_ANSWER":
		if session.state.State == monitorStateOriginating || session.state.State == monitorStateStarting {
			session.state.State = monitorStateActive
			at := event.Timestamp()
			session.state.AnsweredAt = &at
		}
	case "CHANNEL_HANGUP_COMPLETE", "CHANNEL_DESTROY":
		if session.state.State == monitorStateEnded || session.state.State == monitorStateFailed {
			return
		}
		cause := strings.TrimSpace(event.Get("Hangup-Cause"))
		state, reason := monitorHangupResult(cause)
		if session.state.EndReason != "" {
			reason = session.state.EndReason
			switch reason {
			case "normal", "stopped", "target_ended", "target_unbridged", "supervisor_ended":
			default:
				state = monitorStateFailed
			}
		}
		m.finalizeLocked(session, state, reason, "")
	case "DTMF":
		if session.state.State != monitorStateActive || !session.state.DTMFControl {
			return
		}
		digit := strings.TrimSpace(event.Getter("DTMF-Digit", "DTMF-Digits"))
		if digit == "" {
			return
		}
		m.applyDTMFDigitLocked(session, digit[0])
	}
	m.notifyChangedLocked(session.state.Domain)
}

func (m *MonitorManager) applyDTMFDigitLocked(session *monitorSession, digit byte) {
	switch digit {
	case '0':
		session.state.Mode = MonitorListen
		session.state.WhisperTo = ""
	case '1':
		session.state.Mode = MonitorWhisper
		session.state.WhisperTo = WhisperTargetPeer
	case '2':
		session.state.Mode = MonitorWhisper
		session.state.WhisperTo = WhisperTargetTarget
	case '3':
		session.state.Mode = MonitorBarge
		session.state.WhisperTo = ""
	case '*':
		session.state.State = monitorStateEnding
		session.endingAt = time.Now()
		session.state.EndReason = "supervisor_ended"
	}
	m.notifyChangedLocked(session.state.Domain)
}

func (m *MonitorManager) handleTargetEvent(session *monitorSession, event *esl.Event) {
	switch event.Name() {
	case "CHANNEL_UNBRIDGE":
		// Any unbridge in the monitored call means the target leg may no
		// longer be in a conversation (transfer, hold, peer hangup). Stop
		// conservatively instead of leaving a supervisor listening to silence.
		m.stopSupervisorAsync(session, "target_unbridged")
	case "CHANNEL_HANGUP_COMPLETE", "CHANNEL_DESTROY":
		if monitorEventInvolvesLeg(event, session.state.TargetLegID) {
			m.stopSupervisorAsync(session, "target_ended")
		}
	}
}

func monitorEventInvolvesLeg(event *esl.Event, leg string) bool {
	if leg == "" {
		return false
	}
	return slices.Contains([]string{
		event.UniqueID(),
		event.Get("Bridge-A-Unique-ID"),
		event.Get("Bridge-B-Unique-ID"),
	}, leg)
}

func monitorHangupResult(cause string) (string, string) {
	switch strings.ToUpper(strings.TrimSpace(cause)) {
	case "", "NORMAL_CLEARING", "NORMAL_RELEASE", "NORMAL_UNSPECIFIED", "MANAGER_REQUEST":
		return monitorStateEnded, "normal"
	case "ORIGINATOR_CANCEL", "CALL_CANCELED":
		return monitorStateEnded, "canceled"
	case "NO_ANSWER", "NO_USER_RESPONSE":
		return monitorStateFailed, "no_answer"
	case "USER_BUSY", "CALL_REJECTED":
		return monitorStateFailed, "busy"
	default:
		return monitorStateFailed, "failed"
	}
}

func (m *MonitorManager) stopSupervisorAsync(session *monitorSession, reason string) {
	m.mutex.Lock()
	if session.state.State == monitorStateEnding || session.state.State == monitorStateEnded || session.state.State == monitorStateFailed {
		m.mutex.Unlock()
		return
	}
	session.state.State = monitorStateEnding
	session.endingAt = time.Now()
	if session.state.EndReason == "" {
		session.state.EndReason = reason
	}
	leg := session.state.SupervisorLegID
	nodeName := session.state.Node
	m.notifyChangedLocked(session.state.Domain)
	m.mutex.Unlock()
	if leg == "" {
		leg = session.state.ID
	}
	m.hangupAsync(nodeName, leg)
}

func (m *MonitorManager) hangupAsync(nodeName, leg string) {
	if m == nil || m.nodes == nil || leg == "" {
		return
	}
	node, ok := m.nodes.Get(nodeName)
	if !ok || !node.Connected() {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := node.API(ctx, "uuid_kill "+leg+" NORMAL_CLEARING"); err != nil {
			m.logger.Warn("monitor supervisor hangup failed",
				"monitor_id", leg, "node", nodeName, "error", err)
		}
	}()
}

// hangupSync is used during shutdown so Close does not return before the
// supervisor channel is actually hung up.
func (m *MonitorManager) hangupSync(nodeName, leg string) {
	if m == nil || m.nodes == nil || leg == "" {
		return
	}
	node, ok := m.nodes.Get(nodeName)
	if !ok || !node.Connected() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := node.API(ctx, "uuid_kill "+leg+" NORMAL_CLEARING"); err != nil {
		m.logger.Warn("monitor supervisor hangup failed",
			"monitor_id", leg, "node", nodeName, "error", err)
	}
}

// CallClosed implements telephony.CallEventSink.
func (m *MonitorManager) CallClosed(key CallKey) {
	if m == nil {
		return
	}
	m.mutex.Lock()
	if session := m.monitors[key.ID]; session != nil {
		state := monitorStateEnded
		reason := session.state.EndReason
		if reason == "" {
			reason = "normal"
		}
		if session.state.State == monitorStateFailed {
			state = monitorStateFailed
		}
		m.finalizeLocked(session, state, reason, session.state.Error)
	}
	var sessions []*monitorSession
	if monitorID, ok := m.byTarget[key]; ok {
		if session := m.monitors[monitorID]; session != nil {
			sessions = append(sessions, session)
		}
	}
	m.mutex.Unlock()
	for _, session := range sessions {
		m.stopSupervisorAsync(session, "target_ended")
	}
}

func (m *MonitorManager) finalizeLocked(session *monitorSession, state, reason, errMessage string) {
	if session == nil {
		return
	}
	if session.state.State == monitorStateEnded || session.state.State == monitorStateFailed {
		return
	}
	now := time.Now()
	session.state.State = state
	if reason != "" {
		session.state.EndReason = reason
	}
	session.state.Error = errMessage
	session.state.EndedAt = &now
	m.releaseReservationLocked(session)
	m.removeMappingsLocked(session)
	m.notifyChangedLocked(session.state.Domain)
	m.logger.Info("monitor ended",
		"monitor_id", session.state.ID,
		"domain", session.state.Domain,
		"node", session.state.Node,
		"supervisor", logger.MaskNumber(session.state.SupervisorDeviceNumber),
		"target_call_id", session.state.TargetCallID,
		"state", state,
		"reason", session.state.EndReason,
	)
}

func (m *MonitorManager) releaseReservationLocked(session *monitorSession) {
	if !session.reserved || m.calls == nil {
		return
	}
	m.calls.ReleaseDeviceReservation(session.state.Domain, session.state.SupervisorDeviceNumber, session.state.ID)
	session.reserved = false
}

func (m *MonitorManager) removeMappingsLocked(session *monitorSession) {
	if m.byTarget[session.targetKey] == session.state.ID {
		delete(m.byTarget, session.targetKey)
	}
	if m.bySupervisor[session.supervisor] == session.state.ID {
		delete(m.bySupervisor, session.supervisor)
	}
}

func cloneMonitorState(session *monitorSession) MonitorState {
	state := session.state
	if session.state.AnsweredAt != nil {
		at := *session.state.AnsweredAt
		state.AnsweredAt = &at
	}
	if session.state.EndedAt != nil {
		at := *session.state.EndedAt
		state.EndedAt = &at
	}
	return state
}
