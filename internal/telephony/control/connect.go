package control

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/telephony/edge"
)

const (
	defaultConnectTimeout = 30 * time.Second
	// MaxConnectTimeout is the longest connect a caller may request.
	MaxConnectTimeout     = 55 * time.Second
	connectCommandTimeout = 5 * time.Second
	bridgeFallbackDelay   = 100 * time.Millisecond
	bridgeRetryDelay      = 500 * time.Millisecond
	maxBridgeAttempts     = 3
)

// answerBridgeTimeout bounds waiting for bridge confirmation after the
// target leg has answered (the ring deadline no longer applies then). A var
// so tests can shorten it; production value is 10s.
var answerBridgeTimeout = 10 * time.Second

var (
	ErrConnectUnavailable = errors.New("connect manager is not available")
	ErrConnectBusy        = errors.New("connect already in progress")
	ErrConnectTimeout     = errors.New("connect timeout")
	ErrConnectFailed      = errors.New("connect failed")
	ErrConnectCanceled    = errors.New("connect canceled")
	// ErrConnectTargetNoAnswer and ErrConnectTargetBusy say why the target
	// leg went away before the bridge.
	ErrConnectTargetNoAnswer = errors.New("connect target did not answer")
	ErrConnectTargetBusy     = errors.New("connect target is busy")
)

// ConnectRequest asks opencc to originate a target device and bridge it to
// an existing leg. The target leg joins the same Call as the source leg.
type ConnectRequest struct {
	CallKey CallKey
	// SourceLegID is the existing active leg that stays in the call and is
	// bridged to the originated target (the transfer anchor).
	SourceLegID string
	// ReleaseLegID, when non-empty, is hung up after the new target bridge is
	// confirmed (the transfer replace leg).
	ReleaseLegID string
	// TargetLegID bridges SourceLegID to an existing active leg of the server-
	// managed Call instead of originating a target device. It is used by
	// consult transfer and release flows where both legs already exist.
	TargetLegID        string
	TargetDomain       string
	TargetDeviceNumber string
	TargetUserID       uint64
	// CallerIDNumber and CallerIDName are what the target sees as the caller
	// identity: the customer's number and name for ACD offers and transfers.
	CallerIDNumber string
	CallerIDName   string
	Timeout        time.Duration
	LegRole        string
	QueueAttemptID string
	QueueName      string
	// ConnectID lets a caller pre-allocate the connect identifier so it can be
	// published before Connect submits the originate. Empty generates a UUID.
	ConnectID string
	Vars      map[string]string
	// PreReserved means the caller already reserved the target device in
	// Runtime state (ACD does this atomically with agent selection). Connect
	// must not create a second reservation.
	PreReserved bool
	// PrepareBridge runs after the target answers/parks and before
	// uuid_bridge is submitted. It lets ACD stop waiting media and wait for
	// the media command to finish. It may block until ctx is done.
	PrepareBridge func(context.Context, ConnectResult) error
	// OnComplete is called once when the connect succeeds or fails. It runs
	// on a ConnectManager goroutine and must not block.
	OnComplete func(ConnectResult, error)
}

type ConnectResult struct {
	ConnectID    string
	CallID       string
	Domain       string
	DeviceNumber string
	UserID       uint64
	Node         string
	TargetLegID  string
	JobID        string
}

type pendingConnect struct {
	result           ConnectResult
	sourceLeg        string
	releaseLeg       string
	targetLeg        string
	answered         bool
	parked           bool
	bridgeTriggered  bool
	bridgeSubmitted  bool
	bridgeAttempts   int
	bridged          bool
	timer            *time.Timer
	answerTimer      *time.Timer
	bridgeReadyTimer *time.Timer
	bridgeRetryTimer *time.Timer
	prepareBridge    func(context.Context, ConnectResult) error
	onComplete       func(ConnectResult, error)
	// externalTarget means targetLeg already existed before the connect and
	// belongs to the caller. Failure cleanup must not reserve, release or
	// hang it up; the owner of that leg decides its lifecycle.
	externalTarget bool
}

// ConnectManager owns pending originate+bridge operations. It is a
// CallEventSink: it observes CHANNEL_ANSWER / CHANNEL_BRIDGE / hangup events
// and issues uuid_bridge when the target leg answers.
type ConnectManager struct {
	ctx     context.Context
	calls   *Manager
	nodes   *esl.NodeManager
	domains *DomainRouter
	edge    edge.Config
	logger  *slog.Logger

	mutex   sync.Mutex
	closed  bool
	pending map[string]*pendingConnect
	byLeg   map[LegKey]string
	byCall  map[CallKey]map[string]struct{}
}

type ConnectOption func(*ConnectManager)

// WithConnectEdge configures how FreeSWITCH reaches endpoints that register
// through an external SIP edge. An empty config keeps user/<ext>@<domain>.
func WithConnectEdge(cfg edge.Config) ConnectOption {
	return func(m *ConnectManager) {
		m.edge = cfg
	}
}

func NewConnectManager(ctx context.Context, calls *Manager, nodes *esl.NodeManager, domains *DomainRouter, logger *slog.Logger, opts ...ConnectOption) *ConnectManager {
	if logger == nil {
		logger = slog.Default()
	}
	if ctx == nil {
		ctx = context.Background()
	}
	m := &ConnectManager{
		ctx:     ctx,
		calls:   calls,
		nodes:   nodes,
		domains: domains,
		logger:  logger,
		pending: make(map[string]*pendingConnect),
		byLeg:   make(map[LegKey]string),
		byCall:  make(map[CallKey]map[string]struct{}),
	}
	for _, opt := range opts {
		opt(m)
	}
	return m
}

func (m *ConnectManager) Connect(ctx context.Context, req ConnectRequest) (ConnectResult, error) {
	if m == nil || m.calls == nil || m.nodes == nil {
		return ConnectResult{}, ErrConnectUnavailable
	}
	targetLeg := strings.TrimSpace(req.TargetLegID)
	pureBridge := targetLeg != ""
	if !pureBridge {
		target := strings.TrimSpace(req.TargetDeviceNumber)
		if target == "" || !deviceNumberPattern.MatchString(target) {
			return ConnectResult{}, fmt.Errorf("%w: invalid target device number", ErrInvalidArgument)
		}
	}
	if req.CallKey.ID == "" || req.CallKey.Node == "" || req.SourceLegID == "" {
		return ConnectResult{}, fmt.Errorf("%w: missing connect source", ErrInvalidArgument)
	}
	call, ok := m.calls.Get(req.CallKey)
	if !ok {
		return ConnectResult{}, ErrCallNotFound
	}
	info := call.Snapshot()
	if info.State == StateEnded.String() {
		return ConnectResult{}, ErrCallNotFound
	}
	source := legByID(info, req.SourceLegID)
	if source == nil || source.State == string(LegEnded) {
		return ConnectResult{}, ErrCallNotActive
	}
	var targetLegInfo *LegInfo
	if pureBridge {
		if targetLeg == req.SourceLegID {
			return ConnectResult{}, fmt.Errorf("%w: target leg must differ from source leg", ErrInvalidArgument)
		}
		targetLegInfo = legByID(info, targetLeg)
		if targetLegInfo == nil || targetLegInfo.State == string(LegEnded) {
			return ConnectResult{}, ErrLegNotActive
		}
	} else {
		targetLeg = ""
	}
	domain := NormalizeDomain(req.TargetDomain)
	if domain == "" {
		domain = NormalizeDomain(info.Domain)
	}
	if domain == "" {
		domain = m.defaultDomain()
	}
	if !domainPattern.MatchString(domain) {
		return ConnectResult{}, fmt.Errorf("%w: invalid target domain", ErrInvalidArgument)
	}
	if pureBridge && NormalizeDomain(info.Domain) != "" && domain != NormalizeDomain(info.Domain) {
		return ConnectResult{}, fmt.Errorf("%w: target domain does not match the call", ErrCrossDomainTransfer)
	}
	if err := m.checkTargetDomain(domain, req.CallKey.Node); err != nil {
		return ConnectResult{}, err
	}
	role := strings.TrimSpace(req.LegRole)
	if role == "" {
		role = "callee"
	}
	if !rolePattern.MatchString(role) {
		return ConnectResult{}, fmt.Errorf("%w: invalid role", ErrInvalidArgument)
	}
	callerID := strings.TrimSpace(req.CallerIDNumber)
	if callerID != "" && (len(callerID) > 128 || !callerIDPattern.MatchString(callerID)) {
		return ConnectResult{}, fmt.Errorf("%w: invalid caller_id", ErrInvalidArgument)
	}
	// A caller name comes from external SIP headers. One that cannot travel
	// safely in the originate variable list is dropped rather than failing the
	// call: the number alone still identifies the customer.
	callerName := strings.TrimSpace(req.CallerIDName)
	if callerName != "" && !callerNamePattern.MatchString(callerName) {
		callerName = ""
	}
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = defaultConnectTimeout
	}
	if timeout > MaxConnectTimeout {
		return ConnectResult{}, fmt.Errorf("%w: connect timeout must be <= %s", ErrInvalidArgument, MaxConnectTimeout)
	}
	node, ok := m.nodes.Get(req.CallKey.Node)
	if !ok || !node.Connected() || (m.calls != nil && !m.calls.NodeReady(req.CallKey.Node)) {
		return ConnectResult{}, ErrNodeUnavailable
	}
	vars, err := connectVars(req.Vars)
	if err != nil {
		return ConnectResult{}, err
	}
	connectID := strings.TrimSpace(req.ConnectID)
	if connectID == "" {
		connectID = uuid.NewString()
	}
	if len(connectID) > 64 || !legIDPattern.MatchString(connectID) {
		return ConnectResult{}, fmt.Errorf("%w: invalid connect_id", ErrInvalidArgument)
	}
	result := ConnectResult{
		ConnectID:    connectID,
		CallID:       req.CallKey.ID,
		Domain:       domain,
		DeviceNumber: strings.TrimSpace(req.TargetDeviceNumber),
		UserID:       req.TargetUserID,
		Node:         node.Name(),
	}
	if pureBridge {
		result.TargetLegID = targetLeg
		if targetLegInfo.DeviceNumber != "" {
			result.DeviceNumber = targetLegInfo.DeviceNumber
		}
		if targetLegInfo.UserID != 0 {
			result.UserID = targetLegInfo.UserID
		}
	}
	pending := &pendingConnect{
		result:         result,
		sourceLeg:      req.SourceLegID,
		releaseLeg:     strings.TrimSpace(req.ReleaseLegID),
		prepareBridge:  req.PrepareBridge,
		onComplete:     req.OnComplete,
		externalTarget: pureBridge,
	}
	if pureBridge {
		pending.targetLeg = targetLeg
		pending.answered = true
		pending.parked = true
	}

	m.mutex.Lock()
	if m.closed {
		m.mutex.Unlock()
		return ConnectResult{}, ErrConnectUnavailable
	}
	if len(m.byCall[req.CallKey]) > 0 {
		m.mutex.Unlock()
		return ConnectResult{}, ErrConnectBusy
	}
	m.pending[connectID] = pending
	if m.byCall[req.CallKey] == nil {
		m.byCall[req.CallKey] = make(map[string]struct{})
	}
	m.byCall[req.CallKey][connectID] = struct{}{}
	m.byLeg[LegKey{Node: req.CallKey.Node, ID: req.SourceLegID}] = connectID
	if pureBridge {
		m.byLeg[LegKey{Node: req.CallKey.Node, ID: targetLeg}] = connectID
		// A pure bridge has no originate/ANSWER phase, so nothing else arms
		// the post-answer bridge confirmation deadline. Without this timer a
		// lost CHANNEL_BRIDGE event would leave the pending connect, and the
		// consult/transfer waiting on it, stuck forever.
		m.startAnswerTimerLocked(pending)
	}
	m.mutex.Unlock()

	if pureBridge {
		m.logger.Info("connect submitted",
			"call_id", req.CallKey.ID,
			"connect_id", connectID,
			"domain", domain,
			"node", node.Name(),
			"source_leg", req.SourceLegID,
			"target_leg", targetLeg,
			"pure_bridge", true,
		)
		go m.maybeBridge(connectID)
		return result, nil
	}
	target := strings.TrimSpace(req.TargetDeviceNumber)

	if req.PreReserved {
		binding, ok := m.calls.DeviceBinding(domain, target)
		if !ok || !binding.Reserved || binding.CallKey.ID != req.CallKey.ID || binding.CallKey.Node != req.CallKey.Node {
			m.removePending(connectID, "reservation missing")
			return ConnectResult{}, ErrDeviceBusy
		}
	} else if err := m.calls.TryReserveDevice(domain, target, req.CallKey.ID, node.Name()); err != nil {
		m.removePending(connectID, "reserve failed")
		return ConnectResult{}, err
	}

	vars["cc_call_id"] = req.CallKey.ID
	vars["cc_domain"] = domain
	vars["cc_device_number"] = target
	if req.TargetUserID != 0 {
		vars["cc_user_id"] = strconv.FormatUint(req.TargetUserID, 10)
	}
	vars["cc_leg_role"] = role
	vars["cc_primary_leg"] = "false"
	vars["cc_connect_id"] = connectID
	if req.QueueAttemptID != "" {
		vars["cc_queue_attempt_id"] = req.QueueAttemptID
	}
	if req.QueueName != "" {
		vars["cc_queue_name"] = req.QueueName
	}
	if callerID != "" {
		vars["origination_caller_id_number"] = callerID
	}
	if callerName != "" {
		vars["origination_caller_id_name"] = callerName
	}
	if timeout > 0 {
		// Round up so FreeSWITCH's originate_timeout never fires before the
		// Go-side deadline (truncation made FS hang up first at e.g. 1.2s->1s).
		vars["originate_timeout"] = strconv.Itoa(max(1, int(math.Ceil(timeout.Seconds()))))
	}
	endpoint, edgeVars := m.edge.UserEndpoint(domain, target)
	for key, value := range edgeVars {
		if _, ok := vars[key]; !ok {
			vars[key] = value
		}
	}
	m.edge.ApplyCallID(vars, req.CallKey.ID)
	addExportVars(vars, "cc_call_id", "cc_domain", "cc_connect_id", "cc_queue_attempt_id", "cc_queue_name")

	command := buildOriginateCommand(vars, endpoint)
	m.logger.Debug("connect originate", "call_id", req.CallKey.ID, "connect_id", connectID, "command", command)
	jobID, err := node.BGAPI(ctx, command)
	if err != nil {
		m.removePending(connectID, "originate failed")
		m.calls.ReleaseDeviceReservation(domain, target, req.CallKey.ID)
		return ConnectResult{}, fmt.Errorf("connect originate: %w", err)
	}
	result.JobID = jobID
	m.mutex.Lock()
	if current := m.pending[connectID]; current == pending {
		pending.result.JobID = jobID
		if pending.answered {
			// The ANSWER event beat the BGAPI reply (auto-answering target):
			// arm the bridge-confirmation timer instead of the ring timer.
			m.startAnswerTimerLocked(pending)
		} else {
			pending.timer = time.AfterFunc(timeout, func() { m.handleTimeout(connectID) })
		}
	}
	m.mutex.Unlock()
	m.logger.Info("connect submitted",
		"call_id", req.CallKey.ID,
		"connect_id", connectID,
		"domain", domain,
		"device_number", target,
		"node", node.Name(),
		"source_leg", req.SourceLegID,
		"job_id", jobID,
	)
	return result, nil
}

func (m *ConnectManager) CallEvent(key CallKey, event *esl.Event) {
	if m == nil || event == nil {
		return
	}
	connectID := strings.TrimSpace(event.Get("variable_cc_connect_id"))
	m.mutex.Lock()
	pending := m.findPendingLocked(key, event, connectID)
	if pending == nil {
		m.mutex.Unlock()
		return
	}
	switch event.Name() {
	case "CHANNEL_CREATE":
		if !isTargetEvent(pending, event, connectID) {
			m.mutex.Unlock()
			return
		}
		if pending.targetLeg == "" && event.UniqueID() != "" {
			pending.targetLeg = event.UniqueID()
			pending.result.TargetLegID = pending.targetLeg
			m.byLeg[LegKey{Node: event.Node, ID: event.UniqueID()}] = pending.result.ConnectID
		}
		m.mutex.Unlock()
	case "CHANNEL_ANSWER":
		if event.UniqueID() == pending.sourceLeg || !isTargetEvent(pending, event, connectID) {
			m.mutex.Unlock()
			return
		}
		if pending.answered || pending.bridged {
			m.mutex.Unlock()
			return
		}
		pending.answered = true
		if pending.targetLeg == "" {
			pending.targetLeg = event.UniqueID()
			m.byLeg[LegKey{Node: event.Node, ID: event.UniqueID()}] = pending.result.ConnectID
		}
		pending.result.TargetLegID = pending.targetLeg
		connectID = pending.result.ConnectID
		// The target answered: the ring deadline no longer applies. Swap it
		// for the bridge-confirmation deadline so an answer just before the
		// ring timeout is not torn down while the bridge is still confirming.
		if pending.timer != nil {
			pending.timer.Stop()
			pending.timer = nil
		}
		m.startAnswerTimerLocked(pending)
		parked := pending.parked
		if pending.bridgeReadyTimer == nil {
			pending.bridgeReadyTimer = time.AfterFunc(bridgeFallbackDelay, func() {
				m.maybeBridge(connectID)
			})
		}
		m.mutex.Unlock()
		if parked {
			go m.maybeBridge(connectID)
		}
	case "CHANNEL_PARK":
		if pending.targetLeg == "" || event.UniqueID() != pending.targetLeg {
			m.mutex.Unlock()
			return
		}
		pending.parked = true
		if pending.answered && !pending.bridgeTriggered {
			connectID = pending.result.ConnectID
			m.mutex.Unlock()
			go m.maybeBridge(connectID)
			return
		}
		m.mutex.Unlock()
	case "CHANNEL_BRIDGE":
		if pending.bridged || pending.targetLeg == "" ||
			(!eventHasLeg(event, pending.targetLeg) && !eventHasLeg(event, pending.sourceLeg)) {
			m.mutex.Unlock()
			return
		}
		connectID = pending.result.ConnectID
		m.mutex.Unlock()
		m.confirmBridged(connectID, "event")
	case "CHANNEL_HANGUP_COMPLETE", "CHANNEL_DESTROY":
		if pending.bridged {
			m.removePendingLocked(pending)
			m.mutex.Unlock()
			return
		}
		// A source-leg hangup cancels the connect. A target-leg hangup before
		// bridge means the target never became active.
		if event.UniqueID() == pending.sourceLeg || pending.targetLeg == "" || event.UniqueID() == pending.targetLeg {
			m.removePendingLocked(pending)
			m.mutex.Unlock()
			m.cancelTimer(pending)
			m.cleanupHungUp(pending, event)
			return
		}
		m.mutex.Unlock()
	default:
		m.mutex.Unlock()
	}
}

func (m *ConnectManager) CallClosed(key CallKey) {
	m.mutex.Lock()
	ids := make([]string, 0, len(m.byCall[key]))
	for id := range m.byCall[key] {
		ids = append(ids, id)
	}
	pending := make([]*pendingConnect, 0, len(ids))
	for _, id := range ids {
		if p := m.pending[id]; p != nil {
			pending = append(pending, p)
			m.removePendingLocked(p)
		}
	}
	m.mutex.Unlock()
	for _, p := range pending {
		m.cancelTimer(p)
		m.cleanup(p, "call closed")
	}
}

func (m *ConnectManager) Close() {
	if m == nil {
		return
	}
	m.mutex.Lock()
	if m.closed {
		m.mutex.Unlock()
		return
	}
	m.closed = true
	pending := make([]*pendingConnect, 0, len(m.pending))
	for _, p := range m.pending {
		pending = append(pending, p)
	}
	m.pending = make(map[string]*pendingConnect)
	m.byLeg = make(map[LegKey]string)
	m.byCall = make(map[CallKey]map[string]struct{})
	m.mutex.Unlock()
	var wait sync.WaitGroup
	for _, p := range pending {
		m.cancelTimer(p)
		wait.Add(1)
		go func(p *pendingConnect) {
			defer wait.Done()
			m.cleanupSync(p, "shutdown")
		}(p)
	}
	wait.Wait()
}

func (m *ConnectManager) maybeBridge(connectID string) {
	m.mutex.Lock()
	pending := m.pending[connectID]
	if pending == nil || pending.bridged || pending.bridgeTriggered || !pending.answered {
		m.mutex.Unlock()
		return
	}
	pending.bridgeTriggered = true
	if pending.bridgeReadyTimer != nil {
		pending.bridgeReadyTimer.Stop()
		pending.bridgeReadyTimer = nil
	}
	prepare := pending.prepareBridge
	result := pending.result
	m.mutex.Unlock()

	go m.prepareAndBridge(connectID, prepare, result)
}

func (m *ConnectManager) prepareAndBridge(connectID string, prepare func(context.Context, ConnectResult) error, result ConnectResult) {
	if prepare != nil {
		ctx, cancel := context.WithTimeout(m.ctx, connectCommandTimeout)
		err := prepare(ctx, result)
		cancel()
		if err != nil {
			// Stopping waiting media must not hang up an agent who already
			// answered; bridge anyway (ACD retries the stop after bridging).
			m.logger.Warn("prepare bridge failed; bridging anyway", "connect_id", connectID, "error", err)
		}
	}
	m.submitBridge(connectID)
}

func (m *ConnectManager) submitBridge(connectID string) {
	m.mutex.Lock()
	pending := m.pending[connectID]
	if pending == nil || pending.bridged {
		m.mutex.Unlock()
		return
	}
	sourceLeg := pending.sourceLeg
	targetLeg := pending.targetLeg
	if sourceLeg == "" || targetLeg == "" {
		m.mutex.Unlock()
		m.fail(connectID, "bridge legs missing")
		return
	}
	pending.bridgeSubmitted = true
	pending.bridgeAttempts++
	attempt := pending.bridgeAttempts
	nodeName := pending.result.Node
	m.mutex.Unlock()

	node, ok := m.nodes.Get(nodeName)
	if !ok || !node.Connected() {
		m.fail(connectID, "node unavailable")
		return
	}
	ctx, cancel := context.WithTimeout(m.ctx, connectCommandTimeout)
	defer cancel()
	if _, err := node.API(ctx, "uuid_bridge "+sourceLeg+" "+targetLeg); err != nil {
		m.fail(connectID, "bridge: "+err.Error())
		return
	}
	m.logger.Debug("connect bridge submitted",
		"connect_id", connectID,
		"source_leg", sourceLeg,
		"target_leg", targetLeg,
		"attempt", attempt,
	)
	m.scheduleBridgeRetry(connectID)
}

func (m *ConnectManager) scheduleBridgeRetry(connectID string) {
	m.mutex.Lock()
	pending := m.pending[connectID]
	if pending == nil || pending.bridged || pending.bridgeAttempts >= maxBridgeAttempts {
		m.mutex.Unlock()
		return
	}
	if pending.bridgeRetryTimer != nil {
		pending.bridgeRetryTimer.Stop()
	}
	pending.bridgeRetryTimer = time.AfterFunc(bridgeRetryDelay, func() {
		m.retryBridge(connectID)
	})
	m.mutex.Unlock()
}

func (m *ConnectManager) retryBridge(connectID string) {
	m.mutex.Lock()
	pending := m.pending[connectID]
	if pending == nil || pending.bridged {
		m.mutex.Unlock()
		return
	}
	callKey := CallKey{Node: pending.result.Node, ID: pending.result.CallID}
	targetLeg := pending.targetLeg
	m.mutex.Unlock()

	if call, ok := m.calls.Get(callKey); ok && call.Snapshot().HasBridgedLeg(targetLeg) {
		m.confirmBridged(connectID, "snapshot")
		return
	}
	m.submitBridge(connectID)
}

func (m *ConnectManager) confirmBridged(connectID, source string) {
	m.mutex.Lock()
	pending := m.pending[connectID]
	if pending == nil || pending.bridged {
		m.mutex.Unlock()
		return
	}
	pending.bridged = true
	releaseLeg := pending.releaseLeg
	node := pending.result.Node
	m.removePendingLocked(pending)
	m.mutex.Unlock()
	m.cancelTimer(pending)
	m.logger.Info("connect bridged",
		"call_id", pending.result.CallID,
		"connect_id", connectID,
		"device_number", pending.result.DeviceNumber,
		"source", source,
	)
	m.notify(pending, nil)
	if releaseLeg != "" {
		go m.hangupLeg(node, releaseLeg, "NORMAL_CLEARING")
	}
}

// startAnswerTimerLocked arms the bridge-confirmation deadline for an
// answered target leg. The caller must hold m.mutex.
func (m *ConnectManager) startAnswerTimerLocked(pending *pendingConnect) {
	if pending == nil || pending.answerTimer != nil {
		return
	}
	connectID := pending.result.ConnectID
	pending.answerTimer = time.AfterFunc(answerBridgeTimeout, func() {
		m.handleAnswerTimeout(connectID)
	})
}

// handleTimeout is the ring deadline: the target leg never answered. If the
// answer raced the deadline (the timer callback was already running — blocked
// on m.mutex — when the ANSWER handler stopped the timer), the ANSWER handler
// has already armed the bridge-confirmation timer (answerTimer) under the same
// lock, so simply return and let that timer (or the bridge-confirmation event)
// decide. Calling handleAnswerTimeout here would tear the just-answered leg
// down immediately because the bridge snapshot cannot be bridged yet.
func (m *ConnectManager) handleTimeout(connectID string) {
	m.mutex.Lock()
	pending := m.pending[connectID]
	if pending == nil {
		m.mutex.Unlock()
		return
	}
	if pending.answered {
		m.startAnswerTimerLocked(pending)
		m.mutex.Unlock()
		return
	}
	m.removePendingLocked(pending)
	m.mutex.Unlock()
	m.cancelTimer(pending)
	m.cleanup(pending, "timeout")
}

// handleAnswerTimeout is the post-answer deadline: the bridge was never
// confirmed. The Call snapshot is authoritative — already bridged counts as
// success; otherwise tear the target down so ACD can safely re-dispatch.
func (m *ConnectManager) handleAnswerTimeout(connectID string) {
	m.mutex.Lock()
	pending := m.pending[connectID]
	if pending == nil {
		m.mutex.Unlock()
		return
	}
	m.removePendingLocked(pending)
	m.mutex.Unlock()
	m.cancelTimer(pending)
	if call, ok := m.calls.Get(CallKey{Node: pending.result.Node, ID: pending.result.CallID}); ok &&
		call.Snapshot().HasBridgedLeg(pending.targetLeg) {
		m.logger.Info("connect bridge confirmed by snapshot",
			"call_id", pending.result.CallID,
			"connect_id", connectID,
			"device_number", pending.result.DeviceNumber,
			"target_leg", pending.targetLeg,
		)
		m.notify(pending, nil)
		if pending.releaseLeg != "" {
			go m.hangupLeg(pending.result.Node, pending.releaseLeg, "NORMAL_CLEARING")
		}
		return
	}
	m.cleanup(pending, "bridge confirmation timeout")
}

func (m *ConnectManager) fail(connectID, reason string) {
	m.mutex.Lock()
	pending := m.pending[connectID]
	if pending == nil {
		m.mutex.Unlock()
		return
	}
	m.removePendingLocked(pending)
	m.mutex.Unlock()
	m.cancelTimer(pending)
	m.cleanup(pending, reason)
}

func (m *ConnectManager) cleanup(pending *pendingConnect, reason string) {
	m.finish(pending, reason, connectFailure(reason), false)
}

// cleanupSync is the shutdown variant: it hangs up the target leg before
// returning so the node clients can be closed safely afterwards.
func (m *ConnectManager) cleanupSync(pending *pendingConnect, reason string) {
	m.finish(pending, reason, connectFailure(reason), true)
}

// cleanupHungUp reports a leg that hung up before the bridge. A busy target is
// told apart from an unanswered one by its hangup cause.
func (m *ConnectManager) cleanupHungUp(pending *pendingConnect, event *esl.Event) {
	if event.UniqueID() == pending.sourceLeg {
		m.finish(pending, "source hangup", ErrConnectCanceled, false)
		return
	}
	failure := error(ErrConnectTargetNoAnswer)
	switch event.Get("Hangup-Cause") {
	case "USER_BUSY":
		failure = ErrConnectTargetBusy
	case "ORIGINATOR_CANCEL", "CALL_CANCELED":
		// The leg was torn down by the originator side (us cancelling the
		// offer), not an agent who let it ring out. NOTE: agent-reject
		// causes are being verified against real FreeSWITCH (plan 验证#6);
		// if rejects report these causes, this mapping must change.
		failure = ErrConnectCanceled
	}
	m.finish(pending, "target hangup", failure, false)
}

// connectFailure classifies a reason for giving up on a connect.
func connectFailure(reason string) error {
	switch reason {
	case "timeout":
		return ErrConnectTimeout
	case "canceled":
		return ErrConnectCanceled
	}
	return ErrConnectFailed
}

// finish tears down a pending connect and reports the failure. Every failure
// wraps ErrConnectFailed; failure says which kind it is.
func (m *ConnectManager) finish(pending *pendingConnect, reason string, failure error, syncHangup bool) {
	if pending == nil {
		return
	}
	if !pending.externalTarget {
		m.calls.ReleaseDeviceReservation(pending.result.Domain, pending.result.DeviceNumber, pending.result.CallID)
		if pending.targetLeg != "" {
			if syncHangup {
				m.hangupLeg(pending.result.Node, pending.targetLeg, "NORMAL_CLEARING")
			} else {
				go m.hangupLeg(pending.result.Node, pending.targetLeg, "NORMAL_CLEARING")
			}
		}
	}
	m.logger.Warn("connect failed",
		"call_id", pending.result.CallID,
		"connect_id", pending.result.ConnectID,
		"device_number", pending.result.DeviceNumber,
		"target_leg", pending.targetLeg,
		"reason", reason,
	)
	err := fmt.Errorf("%w: %s", ErrConnectFailed, reason)
	if failure != ErrConnectFailed {
		err = fmt.Errorf("%w: %w: %s", ErrConnectFailed, failure, reason)
	}
	m.notify(pending, err)
}

func (m *ConnectManager) notify(pending *pendingConnect, err error) {
	if pending == nil || pending.onComplete == nil {
		return
	}
	callback := pending.onComplete
	result := pending.result
	go callback(result, err)
}

// CancelCall cancels any pending connect for the call. It is used by queue
// cancellation and caller hangup handling.
func (m *ConnectManager) CancelCall(key CallKey) {
	if m == nil {
		return
	}
	m.mutex.Lock()
	ids := make([]string, 0, len(m.byCall[key]))
	for id := range m.byCall[key] {
		ids = append(ids, id)
	}
	pending := make([]*pendingConnect, 0, len(ids))
	for _, id := range ids {
		if p := m.pending[id]; p != nil {
			pending = append(pending, p)
			m.removePendingLocked(p)
		}
	}
	m.mutex.Unlock()
	for _, p := range pending {
		m.cancelTimer(p)
		m.cleanup(p, "canceled")
	}
}

func (m *ConnectManager) hangupLeg(nodeName, legID, cause string) {
	node, ok := m.nodes.Get(nodeName)
	if !ok || !node.Connected() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), connectCommandTimeout)
	defer cancel()
	if err := node.Hangup(ctx, legID, cause); err != nil {
		if esl.IsGoneChannel(err) {
			// The target leg often disappears first (agent reject, CANCEL,
			// caller hangup). Cleanup must not turn that race into a warning.
			m.logger.Debug("connect hangup skipped for gone leg",
				"node", nodeName, "leg_id", legID, "error", err)
			return
		}
		m.logger.Warn("connect hangup failed",
			"node", nodeName, "leg_id", legID, "error", err)
	}
}

func (m *ConnectManager) removePending(connectID, reason string) {
	m.mutex.Lock()
	pending := m.pending[connectID]
	if pending != nil {
		m.removePendingLocked(pending)
	}
	m.mutex.Unlock()
	if pending != nil {
		m.cancelTimer(pending)
		m.logger.Warn("connect removed", "connect_id", connectID, "reason", reason)
	}
}

func (m *ConnectManager) removePendingLocked(pending *pendingConnect) {
	delete(m.pending, pending.result.ConnectID)
	if set := m.byCall[CallKey{Node: pending.result.Node, ID: pending.result.CallID}]; set != nil {
		delete(set, pending.result.ConnectID)
		if len(set) == 0 {
			delete(m.byCall, CallKey{Node: pending.result.Node, ID: pending.result.CallID})
		}
	}
	delete(m.byLeg, LegKey{Node: pending.result.Node, ID: pending.sourceLeg})
	if pending.targetLeg != "" {
		delete(m.byLeg, LegKey{Node: pending.result.Node, ID: pending.targetLeg})
	}
}

func eventHasLeg(event *esl.Event, legID string) bool {
	if legID == "" {
		return false
	}
	return event.UniqueID() == legID ||
		event.Get("Bridge-A-Unique-ID") == legID ||
		event.Get("Bridge-B-Unique-ID") == legID
}

func isTargetEvent(pending *pendingConnect, event *esl.Event, connectID string) bool {
	if connectID != "" {
		return connectID == pending.result.ConnectID
	}
	if pending.targetLeg != "" {
		return event.UniqueID() == pending.targetLeg
	}
	if event.UniqueID() == pending.sourceLeg {
		return false
	}
	return strings.TrimSpace(event.Get("variable_cc_device_number")) == pending.result.DeviceNumber
}

func (m *ConnectManager) findPendingLocked(key CallKey, event *esl.Event, connectID string) *pendingConnect {
	if connectID != "" {
		return m.pending[connectID]
	}
	for _, legID := range []string{
		event.UniqueID(),
		event.Get("Bridge-A-Unique-ID"),
		event.Get("Bridge-B-Unique-ID"),
	} {
		if legID == "" {
			continue
		}
		if pendingID, ok := m.byLeg[LegKey{Node: event.Node, ID: legID}]; ok {
			return m.pending[pendingID]
		}
	}
	deviceNumber := strings.TrimSpace(event.Get("variable_cc_device_number"))
	if deviceNumber == "" {
		return nil
	}
	for id := range m.byCall[key] {
		if pending := m.pending[id]; pending != nil && pending.result.DeviceNumber == deviceNumber {
			return pending
		}
	}
	return nil
}

func (m *ConnectManager) cancelTimer(pending *pendingConnect) {
	if pending == nil {
		return
	}
	if pending.timer != nil {
		pending.timer.Stop()
	}
	if pending.answerTimer != nil {
		pending.answerTimer.Stop()
	}
	if pending.bridgeReadyTimer != nil {
		pending.bridgeReadyTimer.Stop()
	}
	if pending.bridgeRetryTimer != nil {
		pending.bridgeRetryTimer.Stop()
	}
}

func (m *ConnectManager) checkTargetDomain(domain, node string) error {
	if m.domains == nil {
		return nil
	}
	if _, ok := m.domains.Nodes(domain); !ok {
		return fmt.Errorf("%w: %s", ErrDomainNotConfigured, domain)
	}
	if !m.domains.Allowed(domain, node) {
		return fmt.Errorf("%w: target domain %s is not served by node %s", ErrCrossNodeTransfer, domain, node)
	}
	return nil
}

func (m *ConnectManager) defaultDomain() string {
	if m.domains == nil {
		return DefaultDomain
	}
	return m.domains.DefaultDomain()
}

func connectVars(raw map[string]string) (map[string]string, error) {
	if len(raw) > 32 {
		return nil, fmt.Errorf("%w: too many vars", ErrInvalidArgument)
	}
	vars := make(map[string]string, len(raw)+10)
	for key, value := range raw {
		if !varKeyPattern.MatchString(key) || len(key) > 64 {
			return nil, fmt.Errorf("%w: invalid var name %q", ErrInvalidArgument, key)
		}
		if IsReservedVar(key) {
			return nil, fmt.Errorf("%w: reserved var name %q", ErrInvalidArgument, key)
		}
		if len(value) > 256 || strings.ContainsAny(value, ",{}\r\n") {
			return nil, fmt.Errorf("%w: invalid value for var %q", ErrInvalidArgument, key)
		}
		vars[key] = value
	}
	return vars, nil
}

func buildOriginateCommand(vars map[string]string, endpoint string) string {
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
	command.WriteString(" &park()")
	return command.String()
}
