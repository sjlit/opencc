package runtime

import (
	"context"
	"errors"
	"log/slog"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/logger"
	"github.com/sjlit/opencc/internal/metrics"
	"github.com/sjlit/opencc/internal/telephony/registry"
	"github.com/sjlit/opencc/internal/telephony/types"
)

const (
	closedCallTTL = 2 * time.Minute

	defaultPrimaryHangupGrace = 30 * time.Second
	defaultMaxCallDuration    = 24 * time.Hour
)

// ManagerOptions configures the runtime Manager.
type ManagerOptions struct {
	PrimaryHangupGrace    time.Duration
	MaxCallDuration       time.Duration
	DefaultDomain         string
	Sink                  CallSink
	EventSink             CallEventSink
	ForceHangup           func(CallInfo)
	OnNodeFault           func(node, reason string)
	OnStateChanged        func()
	RegistrationStore     registry.RegistrationStore
	RegistrationEdge      bool
	RegistrationAuthority registry.RegistrationSource
}

// Manager is the single owner of call/leg, device binding/reservation and
// agent runtime state. All state mutations happen under mu; slow I/O and
// consumer callbacks run outside the lock.
type Manager struct {
	ctx    context.Context
	cancel context.CancelFunc
	logger *slog.Logger

	primaryHangupGrace time.Duration
	maxCallDuration    time.Duration
	defaultDomain      string
	sink               CallSink
	eventSinks         atomic.Pointer[[]CallEventSink]
	forceHangup        func(CallInfo)
	nodeFault          func(node, reason string)
	stateChanged       atomic.Pointer[func()]
	devices            *registry.DeviceRegistry
	eventHistograms    sync.Map

	mu          sync.Mutex
	calls       map[CallKey]*callState
	legToCall   map[LegKey]CallKey
	callLegs    map[CallKey]map[LegKey]struct{}
	closedCalls map[CallKey]time.Time
	nodeReady   map[string]bool
	nodeUnowned map[string]bool
	closed      bool

	closeOnce sync.Once

	activeOps int
	opsCond   *sync.Cond

	forceMu     sync.Mutex
	forceCond   *sync.Cond
	forceActive int
}

func NewManager(ctx context.Context, logger *slog.Logger, opts ...ManagerOptions) *Manager {
	if logger == nil {
		logger = slog.Default()
	}
	cfg := ManagerOptions{
		PrimaryHangupGrace: defaultPrimaryHangupGrace,
		MaxCallDuration:    defaultMaxCallDuration,
		DefaultDomain:      DefaultDomain,
	}
	if len(opts) > 0 {
		cfg = opts[0]
		if cfg.PrimaryHangupGrace <= 0 {
			cfg.PrimaryHangupGrace = defaultPrimaryHangupGrace
		}
		if cfg.MaxCallDuration < 0 {
			cfg.MaxCallDuration = 0
		}
		cfg.DefaultDomain = NormalizeDomain(cfg.DefaultDomain)
		if cfg.DefaultDomain == "" {
			cfg.DefaultDomain = DefaultDomain
		}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	mgrCtx, cancel := context.WithCancel(ctx)
	devices := registry.NewDeviceRegistry(
		registry.WithRegistrationStore(cfg.RegistrationStore),
		registry.WithDeviceRegistryLogger(logger),
	)
	devices.SetEdgeMode(cfg.RegistrationEdge)
	devices.SetRegistrationAuthority(cfg.RegistrationAuthority)
	m := &Manager{
		ctx:                mgrCtx,
		cancel:             cancel,
		logger:             logger,
		primaryHangupGrace: cfg.PrimaryHangupGrace,
		maxCallDuration:    cfg.MaxCallDuration,
		defaultDomain:      cfg.DefaultDomain,
		sink:               cfg.Sink,
		forceHangup:        cfg.ForceHangup,
		nodeFault:          cfg.OnNodeFault,
		devices:            devices,
		calls:              make(map[CallKey]*callState),
		legToCall:          make(map[LegKey]CallKey),
		callLegs:           make(map[CallKey]map[LegKey]struct{}),
		closedCalls:        make(map[CallKey]time.Time),
		nodeReady:          make(map[string]bool),
		nodeUnowned:        make(map[string]bool),
	}
	if cfg.EventSink != nil {
		sinks := []CallEventSink{cfg.EventSink}
		m.eventSinks.Store(&sinks)
	}
	if cfg.OnStateChanged != nil {
		m.SetStateChangedHandler(cfg.OnStateChanged)
	}
	m.forceCond = sync.NewCond(&m.forceMu)
	m.opsCond = sync.NewCond(&m.mu)
	return m
}

// Run consumes ESL events until ctx is cancelled.
func (m *Manager) Run(ctx context.Context, events <-chan *esl.Event) {
	defer m.Close()
	go m.sweepReservations(m.ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case event, ok := <-events:
			if !ok {
				return
			}
			if event != nil && !event.ReceivedAt.IsZero() {
				m.eventHistogram("esl_event_dispatch_delay_seconds", event.Node, event.Name()).
					ObserveDuration(time.Since(event.ReceivedAt))
			}
			m.HandleEvent(event)
		}
	}
}

func (m *Manager) sweepReservations(ctx context.Context) {
	interval := registry.DeviceReservationTTL / 4
	if interval <= 0 {
		interval = time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.mu.Lock()
			removed := m.devices.SweepExpiredReservations()
			removed += m.devices.SweepExpiredRegistrations(time.Now())
			m.mu.Unlock()
			if removed > 0 {
				m.notifyStateChanged()
			}
		}
	}
}

func (m *Manager) beginOp() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return false
	}
	m.activeOps++
	return true
}

func (m *Manager) endOp() {
	m.mu.Lock()
	m.activeOps--
	if m.activeOps == 0 {
		m.opsCond.Broadcast()
	}
	m.mu.Unlock()
}

type eventHistogramKey struct {
	name  string
	node  string
	event string
}

func (m *Manager) eventHistogram(name, node, event string) *metrics.Histogram {
	key := eventHistogramKey{name: name, node: node, event: event}
	if cached, ok := m.eventHistograms.Load(key); ok {
		return cached.(*metrics.Histogram)
	}
	h := metrics.HistogramSeries(name, map[string]string{"node": node, "event": event}, nil)
	actual, _ := m.eventHistograms.LoadOrStore(key, h)
	return actual.(*metrics.Histogram)
}

func (m *Manager) HandleEvent(event *esl.Event) {
	if event == nil {
		return
	}
	if !m.beginOp() {
		return
	}
	started := time.Now()
	handleHistogram := m.eventHistogram("esl_event_handle_duration_seconds", event.Node, event.Name())
	defer func() {
		handleHistogram.ObserveDuration(time.Since(started))
	}()
	defer m.endOp()
	defer func() {
		if value := recover(); value != nil {
			m.logger.Error("manager event panic",
				"node", event.Node,
				"event", event.Name(),
				"panic", value,
				"stack", string(debug.Stack()),
			)
			m.reportNodeFault(event.Node, "event_panic")
		}
	}()
	post := m.applyEvent(event)
	if post != nil {
		post()
	}
}

// applyEvent commits one ESL event under the single state lock and returns a
// callback that publishes notifications after the lock is released. A panic
// inside applyEvent still releases the lock via defer.
func (m *Manager) applyEvent(event *esl.Event) func() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.nodeUnowned[event.Node] || !m.nodeReadyLocked(event.Node) {
		return nil
	}
	if kind, ok := registrationEventKind(event); ok {
		m.handleRegistrationEventLocked(event, kind)
		return func() { m.notifyStateChanged() }
	}
	if event.Name() == "BACKGROUND_JOB" {
		return func() {
			m.logger.Debug("background job",
				"node", event.Node,
				"job_id", event.Get("Job-UUID"),
				"command", event.Get("Job-Command"),
				"result", event.Get("Result"),
			)
		}
	}
	key, ok := m.resolveCallKeyLocked(event)
	if !ok {
		return func() {
			m.logger.Debug("event without call id", "event", event.Name(), "leg_id", event.UniqueID(), "node", event.Node)
		}
	}
	call := m.calls[key]
	if call == nil {
		if event.Name() != "CHANNEL_CREATE" {
			return func() {
				m.logger.Debug("event dropped: call not found",
					"call_id", key.ID, "node", key.Node, "event", event.Name(), "leg_id", event.UniqueID())
			}
		}
		if closedAt, ok := m.closedCalls[key]; ok {
			if time.Since(closedAt) < closedCallTTL {
				return func() {
					m.logger.Debug("event dropped: call already closed",
						"call_id", key.ID, "node", key.Node, "event", event.Name())
				}
			}
			delete(m.closedCalls, key)
		}
		call = newCallState(key, DomainFromEvent(event, m.defaultDomain), event.Timestamp(), m.logger,
			m.primaryHangupGrace, m.maxCallDuration)
		call.setTimerCallback(func() { m.closeCall(key, "", false, false) })
		m.calls[key] = call
		call.startTimers(m)
		m.logger.Info("call created",
			"call_id", key.ID, "node", key.Node, "domain", call.domain,
			"leg_id", event.UniqueID(), "event", event.Name())
	}

	keep := call.handle(event)
	if event.Name() != "CHANNEL_DESTROY" {
		m.mapLegsLocked(event, key)
	}
	faultReason := m.updateDeviceLocked(event, key)
	var (
		info   CallInfo
		closed bool
	)
	if !keep {
		info, closed = m.closeCallLocked(key, "", false, false)
	} else {
		info = call.buildSnapshot()
	}
	return func() {
		if closed {
			m.finishClose(key, info)
			m.notifyCallEvent(key, event)
		} else {
			m.mu.Lock()
			_, exists := m.calls[key]
			m.mu.Unlock()
			if exists {
				m.emitUpdated(info)
				if eventAffectsAgentState(event) {
					m.notifyStateChanged()
				}
				m.notifyCallEvent(key, event)
			}
		}
		if faultReason != "" {
			m.reportNodeFault(event.Node, faultReason)
		}
	}
}

// SetStateChangedHandler installs a non-blocking notification invoked after
// call, device or agent runtime state changes are committed. It is used by
// realtime state projectors so they do not need to poll.
func (m *Manager) SetStateChangedHandler(fn func()) {
	if m == nil {
		return
	}
	if fn == nil {
		m.stateChanged.Store(nil)
		return
	}
	m.stateChanged.Store(&fn)
}

func (m *Manager) notifyStateChanged() {
	if m == nil {
		return
	}
	if fn := m.stateChanged.Load(); fn != nil && *fn != nil {
		(*fn)()
	}
}

func (m *Manager) emitUpdated(info CallInfo) {
	if m.sink != nil {
		m.sink.CallUpdated(info)
	}
}

func eventAffectsAgentState(event *esl.Event) bool {
	if event == nil {
		return false
	}
	switch event.Name() {
	case "CHANNEL_CREATE", "CHANNEL_ANSWER", "CHANNEL_BRIDGE", "CHANNEL_HANGUP_COMPLETE", "CHANNEL_DESTROY":
		return true
	default:
		return false
	}
}

func (m *Manager) finishClose(key CallKey, info CallInfo) {
	if m.sink != nil {
		m.sink.CallClosed(info)
	}
	m.notifyCallClosed(key, info.EndReason)
	m.notifyStateChanged()
	if m.forceHangup != nil {
		hasForceClose := false
		for _, leg := range info.Legs {
			if leg.ForceClosed {
				hasForceClose = true
				break
			}
		}
		if hasForceClose {
			m.forceMu.Lock()
			m.forceActive++
			m.forceMu.Unlock()
			go func() {
				defer func() {
					m.forceMu.Lock()
					m.forceActive--
					if m.forceActive == 0 {
						m.forceCond.Broadcast()
					}
					m.forceMu.Unlock()
				}()
				m.forceHangup(info)
			}()
		}
	}
	m.logger.Debug("call removed",
		"call_id", key.ID, "node", key.Node, "domain", info.Domain,
		"legs", len(info.Legs), "reason", info.EndReason)
}

func (m *Manager) closeCall(key CallKey, reason string, skipHangup, forced bool) {
	m.mu.Lock()
	info, ok := m.closeCallLocked(key, reason, skipHangup, forced)
	m.mu.Unlock()
	if ok {
		m.finishClose(key, info)
	}
}

func (m *Manager) closeCallLocked(key CallKey, reason string, skipHangup, forced bool) (CallInfo, bool) {
	call := m.calls[key]
	if call == nil {
		return CallInfo{}, false
	}
	info := call.closeState(reason, skipHangup, forced)
	delete(m.calls, key)
	for leg := range m.callLegs[key] {
		if m.legToCall[leg] == key {
			delete(m.legToCall, leg)
		}
	}
	delete(m.callLegs, key)
	m.closedCalls[key] = time.Now()
	m.pruneClosedLocked()
	m.devices.ReleaseCall(key)
	return info, true
}

func (m *Manager) setHeld(key CallKey, legID string, held bool) error {
	m.mu.Lock()
	call := m.calls[key]
	if call == nil {
		m.mu.Unlock()
		return ErrCallNotFound
	}
	call.setHeld(legID, held)
	info := call.buildSnapshot()
	m.mu.Unlock()
	m.emitUpdated(info)
	return nil
}

func (m *Manager) setMuted(key CallKey, legID string, muted bool) error {
	m.mu.Lock()
	call := m.calls[key]
	if call == nil {
		m.mu.Unlock()
		return ErrCallNotFound
	}
	call.setMuted(legID, muted)
	info := call.buildSnapshot()
	m.mu.Unlock()
	m.emitUpdated(info)
	return nil
}

// DeviceSnapshot returns the public device view computed from one runtime
// state snapshot. The device active leg is deterministic and all reads happen
// under the manager state lock.
func (m *Manager) DeviceSnapshot(domain, number string) DeviceInfo {
	domain = NormalizeDomain(domain)
	number = strings.TrimSpace(number)
	info := DeviceInfo{Domain: domain, Number: number, State: string(DeviceIdle)}
	if m == nil {
		return info
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if reg, ok := m.devices.Registration(domain, number); ok {
		info.Registration = reg
	}
	if user, ok := m.devices.UserByDevice(domain, number); ok {
		info.CurrentUser = &user
	}
	binding, bound := m.devices.Get(domain, number)
	if !bound {
		return info
	}
	if binding.Reserved {
		info.State = string(DeviceReserved)
		info.Call = &DeviceCall{
			CallID:    binding.CallKey.ID,
			Node:      binding.CallKey.Node,
			Domain:    binding.Domain,
			State:     string(DeviceReserved),
			Direction: binding.Direction,
			Peer:      binding.Peer,
			StartedAt: binding.StartedAt,
		}
		return info
	}
	call := m.calls[binding.CallKey]
	if call == nil {
		m.devices.ReleaseCall(binding.CallKey)
		return info
	}
	snap := call.buildSnapshot()
	leg, ok := binding.ActiveLeg(snap)
	if !ok {
		return info
	}
	state := string(DeviceTalking)
	held := false
	switch leg.State {
	case string(LegNew), string(LegRinging):
		state = string(DeviceRinging)
	case string(LegAnswered), string(LegBridged):
		held = leg.Held
		if !held {
			if peer, ok := snap.BridgePeer(leg.LegID); ok && peer.State != string(LegEnded) && peer.Held {
				held = true
			}
		}
		if held {
			state = string(DeviceHeld)
		}
	case string(LegEnded):
		return info
	}
	info.State = state
	direction := binding.Direction
	if direction == "" {
		direction = leg.Direction
	}
	info.Call = &DeviceCall{
		CallID:    binding.CallKey.ID,
		Node:      binding.CallKey.Node,
		Domain:    binding.Domain,
		State:     snap.State,
		Direction: direction,
		Peer:      binding.Peer,
		LegID:     leg.LegID,
		LegRole:   leg.LegRole,
		StartedAt: leg.StartedAt,
		Held:      held,
		Muted:     leg.Muted,
	}
	return info
}

func (m *Manager) setRecording(key CallKey, legID, recordingID string) error {
	m.mu.Lock()
	call := m.calls[key]
	if call == nil {
		m.mu.Unlock()
		return ErrCallNotFound
	}
	call.setRecording(legID, recordingID)
	info := call.buildSnapshot()
	m.mu.Unlock()
	m.emitUpdated(info)
	return nil
}

func (m *Manager) SetEventSink(sink CallEventSink) {
	m.mu.Lock()
	var sinks []CallEventSink
	if sink != nil {
		sinks = []CallEventSink{sink}
	}
	m.eventSinks.Store(&sinks)
	m.mu.Unlock()
}

func (m *Manager) AddEventSink(sink CallEventSink) {
	if sink == nil {
		return
	}
	m.mu.Lock()
	current := m.eventSinksRef()
	sinks := make([]CallEventSink, len(current), len(current)+1)
	copy(sinks, current)
	sinks = append(sinks, sink)
	m.eventSinks.Store(&sinks)
	m.mu.Unlock()
}

func (m *Manager) SetNodeFaultHandler(fn func(node, reason string)) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.nodeFault = fn
	m.mu.Unlock()
}

func (m *Manager) reportNodeFault(node, reason string) {
	if m == nil || node == "" {
		return
	}
	m.mu.Lock()
	fn := m.nodeFault
	m.mu.Unlock()
	if fn != nil {
		fn(node, reason)
	}
}

// eventSinksRef returns the current immutable sink slice. Mutations publish a
// new slice so the per-event notification path needs no manager lock or copy.
func (m *Manager) eventSinksRef() []CallEventSink {
	if sinks := m.eventSinks.Load(); sinks != nil {
		return *sinks
	}
	return nil
}

func (m *Manager) notifyCallEvent(key CallKey, event *esl.Event) {
	for _, sink := range m.eventSinksRef() {
		m.invokeSink(sink, func() { sink.CallEvent(key, event) })
	}
}

func (m *Manager) notifyCallClosed(key CallKey, reason string) {
	sinks := m.eventSinksRef()
	for _, sink := range sinks {
		if reasonSink, ok := sink.(CallClosedReasonSink); ok {
			m.invokeSink(sink, func() { reasonSink.CallClosedWithReason(key, reason) })
		}
	}
	for _, sink := range sinks {
		if _, ok := sink.(CallClosedReasonSink); ok {
			continue
		}
		m.invokeSink(sink, func() { sink.CallClosed(key) })
	}
}

func (m *Manager) invokeSink(sink CallEventSink, fn func()) {
	defer func() {
		if value := recover(); value != nil {
			m.logger.Error("call event sink panic", "panic", value, "stack", string(debug.Stack()))
		}
	}()
	fn()
}

// updateDeviceLocked applies device binding and assignment marks in the same
// Manager state transaction as the call event.
func (m *Manager) updateDeviceLocked(event *esl.Event, key CallKey) (fault string) {
	legID := event.UniqueID()
	if legID == "" {
		return ""
	}
	legKey := LegKey{Node: event.Node, ID: legID}
	switch event.Name() {
	case "CHANNEL_HANGUP_COMPLETE", "CHANNEL_DESTROY":
		m.devices.ReleaseLeg(legKey)
		return ""
	}
	defer m.markAssignmentLocked(event, legID)

	deviceNumber := strings.TrimSpace(event.Get("variable_cc_device_number"))
	if deviceNumber == "" {
		return ""
	}
	domain := DomainFromEvent(event, m.defaultDomain)
	legRole := strings.TrimSpace(event.Get("variable_cc_leg_role"))
	if _, managed := m.devices.UserByDevice(domain, deviceNumber); !managed {
		if binding, ok := m.devices.Get(domain, deviceNumber); ok && binding.CallKey != key {
			return ""
		}
	}
	direction := event.Get("Call-Direction")
	peer := event.Get("Caller-Caller-ID-Number")
	if direction == "outbound" {
		peer = event.Get("Caller-Destination-Number")
	}
	if err := m.devices.Bind(DeviceBinding{
		DeviceNumber: deviceNumber,
		Domain:       domain,
		CallKey:      key,
		LegID:        legID,
		LegRole:      legRole,
		Direction:    direction,
		Peer:         peer,
		StartedAt:    event.Timestamp(),
	}); err != nil {
		if errors.Is(err, ErrDeviceBusy) {
			if _, managed := m.devices.UserByDevice(domain, deviceNumber); !managed {
				m.logger.Debug("shared device already bound to another call",
					"device_number", logger.MaskNumber(deviceNumber), "domain", domain, "call_id", key.ID, "error", err)
				return ""
			}
			fault = "device_bind_conflict"
		}
		m.logger.Warn("device binding rejected",
			"device_number", logger.MaskNumber(deviceNumber), "domain", domain, "call_id", key.ID,
			"node", key.Node, "leg_id", legID, "error", err)
	}
	return fault
}

func (m *Manager) markAssignmentLocked(event *esl.Event, legID string) {
	switch event.Name() {
	case "CHANNEL_ANSWER":
		m.devices.MarkLegAnswered(event.Node, legID)
	case "CHANNEL_BRIDGE":
		m.devices.MarkLegConnected(event.Node, event.Get("Bridge-A-Unique-ID"), event.Get("Bridge-B-Unique-ID"))
	}
}

func (m *Manager) DeviceBinding(domain, deviceNumber string) (DeviceBinding, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.devices.Get(domain, deviceNumber)
}

func (m *Manager) Devices() *DeviceAPI {
	if m == nil {
		return nil
	}
	return &DeviceAPI{m: m}
}

func (m *Manager) IsDeviceBusy(domain, deviceNumber string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.devices.Busy(domain, deviceNumber)
}

func (m *Manager) TryReserveDevice(domain, deviceNumber, callID, node string) error {
	m.mu.Lock()
	err := m.devices.TryReserve(domain, deviceNumber, callID, node)
	m.mu.Unlock()
	if err == nil {
		m.notifyStateChanged()
	}
	return err
}

func (m *Manager) ReleaseDeviceReservation(domain, deviceNumber, callID string) {
	m.mu.Lock()
	m.devices.ReleaseReservation(domain, deviceNumber, callID)
	m.mu.Unlock()
	m.notifyStateChanged()
}

func (m *Manager) ReleaseDeviceCall(key CallKey) {
	m.mu.Lock()
	m.devices.ReleaseCall(key)
	m.mu.Unlock()
	m.notifyStateChanged()
}

// ReleaseNodeDevices clears leftover device bindings, reservations and
// assignments for one node. It is used by the recovery coordinator after
// CloseNode has closed all calls.
func (m *Manager) ReleaseNodeDevices(node string) {
	m.mu.Lock()
	m.devices.ReleaseNode(node)
	m.mu.Unlock()
	m.notifyStateChanged()
}

func registrationEventKind(event *esl.Event) (string, bool) {
	name := strings.ToLower(strings.TrimSpace(event.Name()))
	subclass := strings.ToLower(strings.TrimSpace(event.Subclass()))
	switch {
	case name == "sofia::register" || subclass == "sofia::register":
		return "register", true
	case name == "sofia::unregister" || subclass == "sofia::unregister":
		return "unregister", true
	case name == "sofia::expire" || subclass == "sofia::expire":
		return "expire", true
	default:
		return "", false
	}
}

func (m *Manager) handleRegistrationEventLocked(event *esl.Event, kind string) {
	deviceNumber := registrationDeviceNumber(event)
	domain := registrationDomain(event)
	if domain == "" {
		domain = m.defaultDomain
	}
	if deviceNumber == "" || !types.DeviceNumberPattern.MatchString(deviceNumber) {
		m.logger.Debug("registration event without valid device number",
			"event", event.Name(), "subclass", event.Subclass(), "node", event.Node,
			"device_number", logger.MaskNumber(deviceNumber), "domain", domain)
		return
	}
	if kind == "unregister" || kind == "expire" {
		_, _ = m.devices.ClearRegistrationFromSource(context.Background(), domain, deviceNumber,
			registry.RegistrationSourceFS, event.Node, registry.RegistrationEventIdentity{})
		m.logger.Info("device unregistered", "node", event.Node, "domain", domain,
			"device_number", logger.MaskNumber(deviceNumber), "event", kind)
		return
	}
	expires, hasExpires := registrationExpires(event)
	if hasExpires && expires <= 0 {
		_, _ = m.devices.ClearRegistrationFromSource(context.Background(), domain, deviceNumber,
			registry.RegistrationSourceFS, event.Node, registry.RegistrationEventIdentity{})
		m.logger.Info("device unregistered", "node", event.Node, "domain", domain,
			"device_number", logger.MaskNumber(deviceNumber), "event", "expires=0")
		return
	}
	registeredAt := event.Timestamp()
	reg := Registration{
		Source:       registry.RegistrationSourceFS,
		Scope:        event.Node,
		Node:         event.Node,
		Contact:      strings.TrimSpace(event.Get("contact")),
		UserAgent:    strings.TrimSpace(event.Getter("user-agent", "user_agent")),
		Profile:      strings.TrimSpace(event.Getter("profile-name", "profile_name")),
		Registrar:    event.Node,
		NetworkIP:    strings.TrimSpace(event.Getter("network-ip", "network_ip")),
		NetworkPort:  registrationNetworkPort(event),
		RegisteredAt: &registeredAt,
	}
	if hasExpires {
		expiresAt := registeredAt.Add(time.Duration(expires) * time.Second)
		reg.ExpiresAt = &expiresAt
	}
	m.devices.SetRegistration(domain, deviceNumber, reg)
	m.logger.Info("device registered", "node", event.Node, "domain", domain,
		"device_number", logger.MaskNumber(deviceNumber), "contact", reg.Contact, "expires", expires)
}

func registrationDeviceNumber(event *esl.Event) string {
	raw := strings.TrimSpace(event.Getter("from-user", "sip-user", "username", "user"))
	if raw == "" {
		raw = sipURIUser(event.Get("contact"))
	}
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(strings.ToLower(raw), "sip:") {
		raw = raw[4:]
	}
	if idx := strings.IndexByte(raw, '@'); idx >= 0 {
		raw = raw[:idx]
	}
	return strings.TrimSpace(raw)
}

func registrationDomain(event *esl.Event) string {
	raw := strings.TrimSpace(event.Getter("from-host", "sip-host", "realm", "domain"))
	if raw == "" {
		raw = sipURIHost(event.Get("contact"))
	}
	return NormalizeDomain(raw)
}

func registrationExpires(event *esl.Event) (int, bool) {
	raw := strings.TrimSpace(event.Getter("expires", "sip-expires", "sip_expires"))
	if raw == "" {
		return 0, false
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return 0, false
	}
	return value, true
}

func registrationNetworkPort(event *esl.Event) int {
	raw := strings.TrimSpace(event.Getter("network-port", "network_port"))
	if raw == "" {
		return 0
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < 0 || value > 65535 {
		return 0
	}
	return value
}

func sipURIUser(raw string) string {
	raw = sipURI(raw)
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(raw), "sip:") {
		raw = raw[4:]
	}
	if idx := strings.IndexByte(raw, '@'); idx >= 0 {
		return raw[:idx]
	}
	return raw
}

func sipURIHost(raw string) string {
	raw = sipURI(raw)
	if raw == "" {
		return ""
	}
	if idx := strings.IndexByte(raw, '@'); idx >= 0 {
		raw = raw[idx+1:]
	}
	raw = strings.TrimPrefix(strings.ToLower(raw), "sip:")
	if idx := strings.IndexAny(raw, ";>"); idx >= 0 {
		raw = raw[:idx]
	}
	if strings.Count(raw, ":") == 1 {
		if idx := strings.LastIndexByte(raw, ':'); idx > 0 {
			raw = raw[:idx]
		}
	}
	return raw
}

func sipURI(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if start := strings.IndexByte(raw, '<'); start >= 0 {
		if end := strings.IndexByte(raw[start+1:], '>'); end >= 0 {
			raw = raw[start+1 : start+1+end]
		}
	}
	return strings.TrimSpace(raw)
}

func (m *Manager) resolveCallKeyLocked(event *esl.Event) (CallKey, bool) {
	legs := []string{
		event.UniqueID(),
		event.Get("Bridge-A-Unique-ID"),
		event.Get("Bridge-B-Unique-ID"),
	}
	if orig := event.Get("variable_originating_leg_uuid"); orig != "" {
		legs = append(legs, orig)
	}
	for _, leg := range legs {
		if leg == "" {
			continue
		}
		if key, ok := m.legToCall[LegKey{Node: event.Node, ID: leg}]; ok {
			return key, true
		}
	}
	id := event.Getter("variable_cc_call_id", "Channel-Call-UUID", "variable_call_uuid")
	if id == "" {
		id = event.UniqueID()
	}
	if id == "" {
		return CallKey{}, false
	}
	return CallKey{Node: event.Node, ID: id}, true
}

func (m *Manager) mapLegsLocked(event *esl.Event, key CallKey) {
	legs := []string{
		event.UniqueID(),
		event.Get("Bridge-A-Unique-ID"),
		event.Get("Bridge-B-Unique-ID"),
	}
	set := m.callLegs[key]
	if set == nil {
		set = make(map[LegKey]struct{}, len(legs))
		m.callLegs[key] = set
	}
	for _, leg := range legs {
		if leg == "" {
			continue
		}
		legKey := LegKey{Node: event.Node, ID: leg}
		if old, ok := m.legToCall[legKey]; ok && old != key {
			delete(m.callLegs[old], legKey)
		}
		m.legToCall[legKey] = key
		set[legKey] = struct{}{}
	}
}

func (m *Manager) SetNodeReady(node string, ready bool) {
	if m == nil || node == "" {
		return
	}
	m.mu.Lock()
	m.nodeReady[node] = ready
	m.mu.Unlock()
}

// SetNodeOwned marks whether this instance currently owns the node lease.
// Unowned nodes never ingest ESL events or process node recovery.
func (m *Manager) SetNodeOwned(node string, owned bool) {
	if m == nil || node == "" {
		return
	}
	m.mu.Lock()
	if owned {
		delete(m.nodeUnowned, node)
	} else {
		m.nodeUnowned[node] = true
		m.nodeReady[node] = false
	}
	m.mu.Unlock()
}

func (m *Manager) NodeOwned(node string) bool {
	if m == nil || node == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return !m.nodeUnowned[node]
}

func (m *Manager) NodeReady(node string) bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.nodeReadyLocked(node)
}

func (m *Manager) nodeReadyLocked(node string) bool {
	if len(m.nodeReady) == 0 {
		return true
	}
	ready, tracked := m.nodeReady[node]
	if !tracked {
		return true
	}
	return ready
}

func (m *Manager) CloseNode(ctx context.Context, node, reason string) error {
	if m == nil {
		return nil
	}
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	if !m.beginOp() {
		return nil
	}
	defer m.endOp()
	m.mu.Lock()
	m.nodeReady[node] = false
	type closedCall struct {
		key  CallKey
		info CallInfo
	}
	closed := make([]closedCall, 0)
	for key := range m.calls {
		if key.Node != node {
			continue
		}
		if info, ok := m.closeCallLocked(key, reason, true, false); ok {
			closed = append(closed, closedCall{key: key, info: info})
		}
	}
	for key := range m.closedCalls {
		if key.Node == node {
			delete(m.closedCalls, key)
		}
	}
	m.devices.ReleaseNode(node)
	m.mu.Unlock()
	for _, item := range closed {
		m.finishClose(item.key, item.info)
	}
	m.notifyStateChanged()
	return nil
}

func (m *Manager) pruneClosedLocked() {
	if len(m.closedCalls) <= 1024 {
		return
	}
	now := time.Now()
	for key, at := range m.closedCalls {
		if now.Sub(at) >= closedCallTTL {
			delete(m.closedCalls, key)
		}
	}
}

func (m *Manager) Get(key CallKey) (*Call, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	state, ok := m.calls[key]
	if !ok {
		return nil, false
	}
	return &Call{mgr: m, key: key, state: state, commandMu: &state.commandMu}, true
}

func (m *Manager) FindByID(domain, id string) []*Call {
	domain = NormalizeDomain(domain)
	m.mu.Lock()
	defer m.mu.Unlock()
	result := make([]*Call, 0, 1)
	for key, state := range m.calls {
		if key.ID != id {
			continue
		}
		if domain != "" && NormalizeDomain(state.domain) != domain {
			continue
		}
		result = append(result, &Call{mgr: m, key: key, state: state, commandMu: &state.commandMu})
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Node() < result[j].Node() })
	return result
}

func (m *Manager) Count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.calls)
}

func (m *Manager) Snapshots(domain, node string) []CallInfo {
	domain = NormalizeDomain(domain)
	m.mu.Lock()
	result := make([]CallInfo, 0, len(m.calls))
	for key, state := range m.calls {
		if node != "" && key.Node != node {
			continue
		}
		if domain != "" && NormalizeDomain(state.domain) != domain {
			continue
		}
		result = append(result, state.buildSnapshot())
	}
	m.mu.Unlock()
	sort.Slice(result, func(i, j int) bool {
		if result[i].StartedAt.Equal(result[j].StartedAt) {
			if result[i].Node == result[j].Node {
				return result[i].CallID < result[j].CallID
			}
			return result[i].Node < result[j].Node
		}
		return result[i].StartedAt.Before(result[j].StartedAt)
	})
	return result
}

func (m *Manager) Close() {
	m.closeOnce.Do(func() {
		m.mu.Lock()
		m.closed = true
		m.cancel()
		type closedCall struct {
			key  CallKey
			info CallInfo
		}
		closed := make([]closedCall, 0, len(m.calls))
		for key := range m.calls {
			if info, ok := m.closeCallLocked(key, "shutdown", false, false); ok {
				closed = append(closed, closedCall{key: key, info: info})
			}
		}
		m.mu.Unlock()
		for _, item := range closed {
			m.finishClose(item.key, item.info)
		}
		m.mu.Lock()
		for m.activeOps > 0 {
			m.opsCond.Wait()
		}
		m.mu.Unlock()
		m.forceMu.Lock()
		for m.forceActive > 0 {
			m.forceCond.Wait()
		}
		m.forceMu.Unlock()
	})
}
