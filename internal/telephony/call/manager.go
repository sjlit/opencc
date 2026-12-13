package call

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
	"github.com/sjlit/opencc/internal/metrics"
)

const (
	closedCallTTL = 2 * time.Minute

	defaultPrimaryHangupGrace = 30 * time.Second
	defaultMaxCallDuration    = 24 * time.Hour
	defaultReconcileGrace     = 30 * time.Second
)

// CallEventSink receives events after the Manager has routed them. The sink
// must never block the event loop; Flow Manager implementations enqueue into
// per-call mailboxes and fail the flow on overflow.
type ManagerOptions struct {
	PrimaryHangupGrace time.Duration
	MaxCallDuration    time.Duration
	ReconcileGrace     time.Duration
	DefaultDomain      string
	Sink               CallSink
	EventSink          CallEventSink
	// ForceHangup is called after a Call closes with legs that still need to
	// be hung up in FreeSWITCH. Implementations must not block the Call actor.
	ForceHangup func(CallInfo)
}

type Manager struct {
	ctx    context.Context
	cancel context.CancelFunc
	logger *slog.Logger

	primaryHangupGrace time.Duration
	maxCallDuration    time.Duration
	reconcileGrace     time.Duration
	defaultDomain      string
	sink               CallSink
	eventSinks         []CallEventSink
	forceHangup        func(CallInfo)
	devices            *DeviceRegistry

	mutex       sync.RWMutex
	calls       map[CallKey]*Call
	legToCall   map[LegKey]CallKey
	callLegs    map[CallKey]map[LegKey]struct{}
	closedCalls map[CallKey]time.Time
	closed      bool

	inboxDropped *atomic.Uint64

	closeOnce sync.Once
	wg        sync.WaitGroup
	forceWG   sync.WaitGroup
}

func NewManager(ctx context.Context, logger *slog.Logger, opts ...ManagerOptions) *Manager {
	cfg := ManagerOptions{
		PrimaryHangupGrace: defaultPrimaryHangupGrace,
		MaxCallDuration:    defaultMaxCallDuration,
		ReconcileGrace:     defaultReconcileGrace,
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
		if cfg.ReconcileGrace <= 0 {
			cfg.ReconcileGrace = defaultReconcileGrace
		}
		cfg.DefaultDomain = NormalizeDomain(cfg.DefaultDomain)
		if cfg.DefaultDomain == "" {
			cfg.DefaultDomain = DefaultDomain
		}
	}
	mgrCtx, cancel := context.WithCancel(ctx)
	m := &Manager{
		ctx:                mgrCtx,
		cancel:             cancel,
		logger:             logger,
		primaryHangupGrace: cfg.PrimaryHangupGrace,
		maxCallDuration:    cfg.MaxCallDuration,
		reconcileGrace:     cfg.ReconcileGrace,
		defaultDomain:      cfg.DefaultDomain,
		sink:               cfg.Sink,
		forceHangup:        cfg.ForceHangup,
		devices:            NewDeviceRegistry(),
		calls:              make(map[CallKey]*Call),
		legToCall:          make(map[LegKey]CallKey),
		callLegs:           make(map[CallKey]map[LegKey]struct{}),
		closedCalls:        make(map[CallKey]time.Time),
		inboxDropped:       metrics.Counter("call_inbox_dropped_total", nil),
	}
	if cfg.EventSink != nil {
		m.eventSinks = append(m.eventSinks, cfg.EventSink)
	}
	return m
}

// Run 消费 ESL 事件，直到 ctx 结束。
func (m *Manager) Run(ctx context.Context, events <-chan *esl.Event) {
	defer m.Close()
	go m.sweepReservations(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case event, ok := <-events:
			if !ok {
				return
			}
			m.handleEventSafely(event)
		}
	}
}

// sweepReservations removes expired device reservations outside the event
// path. Bind/Get/TryReserve only inspect the key they touch, so the event loop
// never iterates the whole registry.
func (m *Manager) sweepReservations(ctx context.Context) {
	interval := deviceReservationTTL / 4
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
			if removed := m.devices.SweepExpiredReservations(); removed > 0 {
				m.logger.Debug("expired device reservations removed", "count", removed)
			}
			if removed := m.devices.SweepExpiredRegistrations(time.Now()); removed > 0 {
				m.logger.Debug("expired registrations removed", "count", removed)
			}
		}
	}
}

// handleEventSafely isolates a bad event so one panic cannot stop the manager
// from processing every other call.
func (m *Manager) handleEventSafely(event *esl.Event) {
	defer func() {
		if value := recover(); value != nil {
			eventName, node := "", ""
			if event != nil {
				eventName = event.Name()
				node = event.Node
			}
			m.logger.Error("manager event panic",
				"event", eventName,
				"node", node,
				"panic", value,
				"stack", string(debug.Stack()),
			)
		}
	}()
	m.HandleEvent(event)
}

func (m *Manager) HandleEvent(event *esl.Event) {
	if event == nil {
		return
	}
	if kind, ok := registrationEventKind(event); ok {
		m.handleRegistrationEvent(event, kind)
		return
	}
	if event.Name() == "BACKGROUND_JOB" {
		m.logger.Debug("background job",
			"node", event.Node,
			"job_id", event.Get("Job-UUID"),
			"command", event.Get("Job-Command"),
			"result", event.Get("Result"),
		)
		return
	}
	key, ok := m.resolveCallKey(event)
	if !ok {
		m.logger.Debug("event without call id", "event", event.Name(), "leg_id", event.UniqueID(), "node", event.Node)
		return
	}

	m.mutex.Lock()
	if m.closed {
		m.mutex.Unlock()
		return
	}
	created := false
	call := m.calls[key]
	if call == nil {
		// 只有 CHANNEL_CREATE 可以创建 Call。其他事件如果找不到 Call，
		// 通常是迟到事件或 create 丢失，不能重新创建一个僵尸 Call。
		if event.Name() != "CHANNEL_CREATE" {
			m.mutex.Unlock()
			m.logger.Debug("event dropped: call not found",
				"call_id", key.ID, "node", key.Node, "event", event.Name(), "leg_id", event.UniqueID())
			return
		}
		if closedAt, ok := m.closedCalls[key]; ok {
			if time.Since(closedAt) < closedCallTTL {
				m.mutex.Unlock()
				m.logger.Debug("event dropped: call already closed",
					"call_id", key.ID, "node", key.Node, "event", event.Name())
				return
			}
			delete(m.closedCalls, key)
		}
		call = newCall(m.ctx, key, DomainFromEvent(event, m.defaultDomain), event.Timestamp(), m.logger, m.onCallClosed, m.sink,
			m.primaryHangupGrace, m.maxCallDuration)
		m.calls[key] = call
		m.wg.Add(1)
		created = true
		m.logger.Info("call created", "call_id", key.ID, "node", key.Node, "event", event.Name())
	}
	m.mutex.Unlock()
	if created {
		call.start()
	}

	if err := call.Send(event); err != nil {
		if errors.Is(err, ErrInboxFull) {
			m.inboxDropped.Add(1)
			m.logger.Warn("call inbox full, event dropped",
				"call_id", key.ID, "node", key.Node, "event", event.Name(), "leg_id", event.UniqueID())
			if event.Name() == "CHANNEL_HANGUP_COMPLETE" || event.Name() == "CHANNEL_DESTROY" {
				// Losing a terminal event leaves the call in a live state until
				// reconciliation. Close it immediately instead.
				call.ForceClose("inbox_full")
			}
		} else {
			m.logger.Debug("send event to call failed",
				"call_id", key.ID, "node", key.Node, "event", event.Name(), "error", err)
		}
		if event.Name() == "CHANNEL_HANGUP_COMPLETE" || event.Name() == "CHANNEL_DESTROY" {
			m.devices.ReleaseLeg(LegKey{Node: event.Node, ID: event.UniqueID()})
		}
		return
	}
	// Only publish the leg mapping after the event was accepted. This avoids
	// leaking leg -> call entries for events delivered to a closing Call.
	// DESTROY does not need a new mapping; the Call already knows the leg and
	// will clean it up on close.
	if event.Name() != "CHANNEL_DESTROY" {
		m.mutex.Lock()
		if m.calls[key] == call {
			m.mapLegsLocked(event, key)
		}
		m.mutex.Unlock()
	}
	m.updateDevice(event, key)
	m.notifyCallEvent(key, event)
}

// SetEventSink replaces all event sinks. It is kept for tests and simple
// single-consumer setups; production wiring uses AddEventSink.
func (m *Manager) SetEventSink(sink CallEventSink) {
	m.mutex.Lock()
	m.eventSinks = nil
	if sink != nil {
		m.eventSinks = append(m.eventSinks, sink)
	}
	m.mutex.Unlock()
}

// AddEventSink appends a non-blocking event consumer. Sinks are invoked in
// registration order after the Call actor and device registry have seen the
// event.
func (m *Manager) AddEventSink(sink CallEventSink) {
	if sink == nil {
		return
	}
	m.mutex.Lock()
	m.eventSinks = append(m.eventSinks, sink)
	m.mutex.Unlock()
}

func (m *Manager) eventSinksRef() []CallEventSink {
	m.mutex.RLock()
	defer m.mutex.RUnlock()
	return append([]CallEventSink(nil), m.eventSinks...)
}

func (m *Manager) notifyCallEvent(key CallKey, event *esl.Event) {
	for _, sink := range m.eventSinksRef() {
		m.invokeSink(sink, func() { sink.CallEvent(key, event) })
	}
}

func (m *Manager) notifyCallClosed(key CallKey, reason string) {
	sinks := m.eventSinksRef()
	// Notify reason-aware sinks first. ACD needs the final reason before
	// FlowActor shutdown calls Handle.Cancel, otherwise the queue attempt is
	// recorded as canceled instead of node_restart.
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
			m.logger.Error("call event sink panic",
				"panic", value,
				"stack", string(debug.Stack()),
			)
		}
	}()
	fn()
}

// updateDevice keeps the device -> call registry in sync with the event
// stream. It is deliberately outside the Call Actor: allocation and busy checks
// must be atomic even before a call is fully materialised.
func (m *Manager) updateDevice(event *esl.Event, key CallKey) {
	legID := event.UniqueID()
	if legID == "" {
		return
	}
	legKey := LegKey{Node: event.Node, ID: legID}

	switch event.Name() {
	case "CHANNEL_HANGUP_COMPLETE", "CHANNEL_DESTROY":
		m.devices.ReleaseLeg(legKey)
		return
	}
	// Deferred so it runs after Bind below: the leg must be resolvable in the
	// registry for the assignment marks to find the agent. Registered before
	// every early return so events without cc_device_number still mark (the
	// bridge legs are passed explicitly by CHANNEL_BRIDGE).
	defer m.markAssignment(event, legID)

	deviceNumber := strings.TrimSpace(event.Get("variable_cc_device_number"))
	if deviceNumber == "" {
		return
	}
	domain := DomainFromEvent(event, m.defaultDomain)
	legRole := strings.TrimSpace(event.Get("variable_cc_leg_role"))
	if _, managed := m.devices.UserByDevice(domain, deviceNumber); !managed {
		if binding, ok := m.devices.Get(domain, deviceNumber); ok && binding.CallKey != key {
			// Shared caller accounts and trunks can have many concurrent
			// calls. Device control is one-call-per-device, so only the first
			// call binds; later calls are ignored silently.
			return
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
				// Shared caller accounts and trunks can have many concurrent
				// calls; they are not one-call-per-device extensions.
				m.logger.Debug("shared device already bound to another call",
					"device_number", deviceNumber,
					"domain", domain,
					"call_id", key.ID,
					"error", err,
				)
				return
			}
		}
		m.logger.Warn("device binding rejected",
			"device_number", deviceNumber,
			"domain", domain,
			"call_id", key.ID,
			"node", key.Node,
			"leg_id", legID,
			"error", err,
		)
	}
}

// markAssignment records agent-leg answer/bridge times into the registry. It
// runs on the event loop, before any later hangup event for the same leg, so a
// very short answered call cannot be mis-recorded as missed.
func (m *Manager) markAssignment(event *esl.Event, legID string) {
	switch event.Name() {
	case "CHANNEL_ANSWER":
		m.devices.MarkLegAnswered(event.Node, legID)
	case "CHANNEL_BRIDGE":
		m.devices.MarkLegConnected(event.Node, legID,
			event.Get("Bridge-A-Unique-ID"), event.Get("Bridge-B-Unique-ID"))
	}
}

func (m *Manager) DeviceBinding(domain, deviceNumber string) (DeviceBinding, bool) {
	return m.devices.Get(domain, deviceNumber)
}

// Devices returns the single device-state registry shared by call control,
// ConnectManager and ACD. Callers must use its methods instead of keeping a
// second agent/busy state.
func (m *Manager) Devices() *DeviceRegistry {
	if m == nil {
		return nil
	}
	return m.devices
}

func (m *Manager) IsDeviceBusy(domain, deviceNumber string) bool {
	return m.devices.Busy(domain, deviceNumber)
}

func (m *Manager) TryReserveDevice(domain, deviceNumber, callID, node string) error {
	return m.devices.TryReserve(domain, deviceNumber, callID, node)
}

func (m *Manager) ReleaseDeviceReservation(domain, deviceNumber, callID string) {
	m.devices.ReleaseReservation(domain, deviceNumber, callID)
}

func (m *Manager) ReleaseDeviceCall(key CallKey) {
	m.devices.ReleaseCall(key)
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

func (m *Manager) handleRegistrationEvent(event *esl.Event, kind string) {
	deviceNumber := registrationDeviceNumber(event)
	domain := registrationDomain(event)
	if domain == "" {
		domain = m.defaultDomain
	}
	if deviceNumber == "" || !deviceNumberPattern.MatchString(deviceNumber) {
		m.logger.Debug("registration event without valid device number",
			"event", event.Name(),
			"subclass", event.Subclass(),
			"node", event.Node,
			"device_number", deviceNumber,
			"domain", domain,
		)
		return
	}
	if kind == "unregister" || kind == "expire" {
		m.devices.ClearRegistration(domain, deviceNumber)
		m.logger.Info("device unregistered",
			"node", event.Node,
			"domain", domain,
			"device_number", deviceNumber,
			"event", kind,
		)
		return
	}

	expires, hasExpires := registrationExpires(event)
	if hasExpires && expires <= 0 {
		m.devices.ClearRegistration(domain, deviceNumber)
		m.logger.Info("device unregistered",
			"node", event.Node,
			"domain", domain,
			"device_number", deviceNumber,
			"event", "expires=0",
		)
		return
	}
	registeredAt := event.Timestamp()
	reg := Registration{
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
	m.logger.Info("device registered",
		"node", event.Node,
		"domain", domain,
		"device_number", deviceNumber,
		"contact", reg.Contact,
		"expires", expires,
	)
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
	// Strip a single trailing :port while keeping bracketed IPv6 intact.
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

func (m *Manager) resolveCallKey(event *esl.Event) (CallKey, bool) {
	// 先尝试 leg 映射，保证 B-leg / bridge 事件能归到已有 Call。
	legs := []string{
		event.UniqueID(),
		event.Get("Bridge-A-Unique-ID"),
		event.Get("Bridge-B-Unique-ID"),
	}
	if orig := event.Get("variable_originating_leg_uuid"); orig != "" {
		legs = append(legs, orig)
	}

	m.mutex.RLock()
	for _, leg := range legs {
		if leg == "" {
			continue
		}
		if key, ok := m.legToCall[LegKey{Node: event.Node, ID: leg}]; ok {
			m.mutex.RUnlock()
			return key, true
		}
	}
	m.mutex.RUnlock()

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

// ReconcileOptions customizes one node reconciliation pass.
type ReconcileOptions struct {
	// Cause is written to synthetic CHANNEL_DESTROY events. Defaults to
	// RECONCILE.
	Cause string
	// Force skips reconcileGrace. It is used immediately after an ESL
	// reconnect where waiting 30 seconds would leave stale calls visible.
	Force bool
	// CreatedBefore, when non-zero, limits cleanup to Calls created before
	// this time. This prevents a reconnect cleanup from closing calls created
	// after the new connection was established.
	CreatedBefore time.Time
	// EndedAt is the synthetic leg hangup time. Defaults to time.Now().
	EndedAt time.Time
}

// ReconcileNode closes legs that no longer exist on the node. liveLegs must
// come from a successful channel listing; callers must not pass an empty set
// after a failed query.
func (m *Manager) ReconcileNode(node string, liveLegs map[string]struct{}) int {
	return m.ReconcileNodeWithOptions(node, liveLegs, ReconcileOptions{})
}

// ReconcileNodeWithOptions is ReconcileNode with explicit cleanup semantics.
// It is used on ESL reconnect to close calls that belonged to a dead
// FreeSWITCH instance without sending uuid_kill to the replacement instance.
func (m *Manager) ReconcileNodeWithOptions(node string, liveLegs map[string]struct{}, opts ReconcileOptions) int {
	type target struct {
		call *Call
		info CallInfo
	}

	cause := strings.TrimSpace(opts.Cause)
	if cause == "" {
		cause = "RECONCILE"
	}
	endedAt := opts.EndedAt
	if endedAt.IsZero() {
		endedAt = time.Now()
	}

	m.mutex.RLock()
	targets := make([]target, 0)
	for key, call := range m.calls {
		if key.Node != node {
			continue
		}
		if !opts.CreatedBefore.IsZero() && !call.CreatedAt().Before(opts.CreatedBefore) {
			continue
		}
		info := call.Snapshot()
		if !opts.Force && (info.StartedAt.IsZero() || time.Since(info.StartedAt) < m.reconcileGrace) {
			continue
		}
		targets = append(targets, target{call: call, info: info})
	}
	m.mutex.RUnlock()

	reconciled := 0
	for _, item := range targets {
		sent := false
		for _, leg := range item.info.Legs {
			if leg.State == string(LegEnded) {
				continue
			}
			if !opts.Force && !leg.StartedAt.IsZero() && time.Since(leg.StartedAt) < m.reconcileGrace {
				continue
			}
			if _, ok := liveLegs[leg.LegID]; ok {
				continue
			}
			event := esl.NewEvent()
			event.Node = node
			event.Set("Event-Name", "CHANNEL_DESTROY")
			event.Set("Unique-ID", leg.LegID)
			event.Set("Hangup-Cause", cause)
			event.Set("Event-Date-Timestamp", strconv.FormatInt(endedAt.UnixMicro(), 10))
			if err := item.call.Send(event); err != nil {
				m.logger.Warn("reconcile event send failed",
					"call_id", item.call.ID(), "node", node, "leg_id", leg.LegID, "error", err)
				if opts.Force {
					item.call.ForceCloseWithoutHangup(strings.ToLower(cause))
				}
				continue
			}
			m.devices.ReleaseLeg(LegKey{Node: node, ID: leg.LegID})
			m.notifyCallEvent(item.call.Key(), event)
			m.logger.Info("reconcile: closing missing leg",
				"call_id", item.call.ID(), "node", node, "leg_id", leg.LegID, "cause", cause)
			sent = true
		}
		if sent {
			reconciled++
		}
	}
	return reconciled
}

func (m *Manager) onCallClosed(call *Call, info CallInfo) {
	key := call.Key()
	m.mutex.Lock()
	if current := m.calls[key]; current == call {
		delete(m.calls, key)
	}
	for leg := range m.callLegs[key] {
		if m.legToCall[leg] == key {
			delete(m.legToCall, leg)
		}
	}
	delete(m.callLegs, key)
	m.closedCalls[key] = time.Now()
	m.pruneClosedLocked()
	m.mutex.Unlock()
	m.devices.ReleaseCall(key)
	m.notifyCallClosed(key, info.EndReason)
	if m.forceHangup != nil {
		m.forceWG.Add(1)
		go func() {
			defer m.forceWG.Done()
			m.forceHangup(info)
		}()
	}
	m.logger.Debug("call removed", "call_id", key.ID, "node", key.Node, "legs", len(info.Legs))
	m.wg.Done()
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
	m.mutex.RLock()
	defer m.mutex.RUnlock()
	call, ok := m.calls[key]
	return call, ok
}

func (m *Manager) FindByID(domain, id string) []*Call {
	domain = NormalizeDomain(domain)
	m.mutex.RLock()
	defer m.mutex.RUnlock()
	result := make([]*Call, 0, 1)
	for key, call := range m.calls {
		if key.ID != id {
			continue
		}
		if domain != "" {
			info := call.Snapshot()
			if info.Domain != domain {
				continue
			}
		}
		result = append(result, call)
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].Node() < result[j].Node()
	})
	return result
}

func (m *Manager) Count() int {
	m.mutex.RLock()
	defer m.mutex.RUnlock()
	return len(m.calls)
}

func (m *Manager) Snapshots(domain, node string) []CallInfo {
	domain = NormalizeDomain(domain)
	m.mutex.RLock()
	calls := make([]*Call, 0, len(m.calls))
	for key, call := range m.calls {
		if node != "" && key.Node != node {
			continue
		}
		if domain != "" {
			info := call.Snapshot()
			if info.Domain != domain {
				continue
			}
		}
		calls = append(calls, call)
	}
	m.mutex.RUnlock()

	result := make([]CallInfo, 0, len(calls))
	for _, call := range calls {
		result = append(result, call.Snapshot())
	}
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

// Close 停止接收新事件，并等待所有 Call Actor 退出。
func (m *Manager) Close() {
	m.closeOnce.Do(func() {
		m.mutex.Lock()
		m.closed = true
		m.mutex.Unlock()
		m.cancel()
		m.wg.Wait()
		// forceHangup runs after a call actor exits; wait for those ESL
		// commands before the caller closes the node clients.
		m.forceWG.Wait()
	})
}
