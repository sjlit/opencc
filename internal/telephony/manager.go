package telephony

import (
	"context"
	"errors"
	"log/slog"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/sjlit/opencc/internal/esl"
)

const (
	closedCallTTL = 2 * time.Minute

	defaultPrimaryHangupGrace = 30 * time.Second
	defaultMaxCallDuration    = 24 * time.Hour
	defaultReconcileGrace     = 30 * time.Second
)

type ManagerOptions struct {
	PrimaryHangupGrace time.Duration
	MaxCallDuration    time.Duration
	ReconcileGrace     time.Duration
	Sink               CallSink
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
	sink               CallSink
	forceHangup        func(CallInfo)
	extensions         *ExtensionRegistry

	mutex       sync.RWMutex
	calls       map[CallKey]*Call
	legToCall   map[string]CallKey
	callLegs    map[CallKey]map[string]struct{}
	closedCalls map[CallKey]time.Time
	closed      bool

	closeOnce sync.Once
	wg        sync.WaitGroup
}

func NewManager(ctx context.Context, logger *slog.Logger, opts ...ManagerOptions) *Manager {
	cfg := ManagerOptions{
		PrimaryHangupGrace: defaultPrimaryHangupGrace,
		MaxCallDuration:    defaultMaxCallDuration,
		ReconcileGrace:     defaultReconcileGrace,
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
	}
	mgrCtx, cancel := context.WithCancel(ctx)
	return &Manager{
		ctx:                mgrCtx,
		cancel:             cancel,
		logger:             logger,
		primaryHangupGrace: cfg.PrimaryHangupGrace,
		maxCallDuration:    cfg.MaxCallDuration,
		reconcileGrace:     cfg.ReconcileGrace,
		sink:               cfg.Sink,
		forceHangup:        cfg.ForceHangup,
		extensions:         NewExtensionRegistry(),
		calls:              make(map[CallKey]*Call),
		legToCall:          make(map[string]CallKey),
		callLegs:           make(map[CallKey]map[string]struct{}),
		closedCalls:        make(map[CallKey]time.Time),
	}
}

// Run 消费 ESL 事件，直到 ctx 结束。
func (m *Manager) Run(ctx context.Context, events <-chan *esl.Event) {
	defer m.Close()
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
		m.logger.Debug("event without call id", "event", event.Name(), "leg", event.UniqueID(), "node", event.Node)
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
				"call_id", key.ID, "node", key.Node, "event", event.Name(), "leg", event.UniqueID())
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
		call = newCall(m.ctx, key, event.Timestamp(), m.logger, m.onCallClosed, m.sink,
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
			m.logger.Warn("call inbox full, event dropped",
				"call_id", key.ID, "node", key.Node, "event", event.Name(), "leg", event.UniqueID())
		} else {
			m.logger.Debug("send event to call failed",
				"call_id", key.ID, "node", key.Node, "event", event.Name(), "error", err)
		}
		if event.Name() == "CHANNEL_HANGUP_COMPLETE" || event.Name() == "CHANNEL_DESTROY" {
			m.extensions.ReleaseLeg(event.UniqueID())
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
	m.updateExtension(event, key)
}

// updateExtension keeps the extension -> call registry in sync with the event
// stream. It is deliberately outside the Call Actor: allocation and busy checks
// must be atomic even before a call is fully materialised.
func (m *Manager) updateExtension(event *esl.Event, key CallKey) {
	legID := event.UniqueID()
	if legID == "" {
		return
	}

	switch event.Name() {
	case "CHANNEL_HANGUP_COMPLETE", "CHANNEL_DESTROY":
		m.extensions.ReleaseLeg(legID)
		return
	}

	extension := strings.TrimSpace(event.Get("variable_cc_extension"))
	if extension == "" {
		return
	}
	role := strings.TrimSpace(event.Get("variable_cc_role"))
	direction := event.Get("Call-Direction")
	peer := event.Get("Caller-Caller-ID-Number")
	if direction == "outbound" {
		peer = event.Get("Caller-Destination-Number")
	}
	domain := event.Getter("variable_cc_domain", "variable_domain_name", "Variable-domain_name")
	if err := m.extensions.Bind(ExtensionBinding{
		Extension: extension,
		Domain:    domain,
		CallKey:   key,
		LegID:     legID,
		Role:      role,
		Direction: direction,
		Peer:      peer,
		StartedAt: event.Timestamp(),
	}); err != nil {
		m.logger.Warn("extension binding rejected",
			"extension", extension,
			"call_id", key.ID,
			"node", key.Node,
			"leg", legID,
			"error", err,
		)
	}
}

func (m *Manager) ExtensionBinding(extension string) (ExtensionBinding, bool) {
	return m.extensions.Get(extension)
}

func (m *Manager) IsExtensionBusy(extension string) bool {
	return m.extensions.Busy(extension)
}

func (m *Manager) TryReserveExtension(extension, callID string) error {
	return m.extensions.TryReserve(extension, callID)
}

func (m *Manager) ReleaseExtensionReservation(extension, callID string) {
	m.extensions.ReleaseReservation(extension, callID)
}

func (m *Manager) ReleaseExtensionCall(key CallKey) {
	m.extensions.ReleaseCall(key)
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
		if key, ok := m.legToCall[leg]; ok {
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
		set = make(map[string]struct{}, len(legs))
		m.callLegs[key] = set
	}
	for _, leg := range legs {
		if leg == "" {
			continue
		}
		if old, ok := m.legToCall[leg]; ok && old != key {
			delete(m.callLegs[old], leg)
		}
		m.legToCall[leg] = key
		set[leg] = struct{}{}
	}
}

// ReconcileNode closes legs that no longer exist on the node. liveLegs must
// come from a successful channel listing; callers must not pass an empty set
// after a failed query.
func (m *Manager) ReconcileNode(node string, liveLegs map[string]struct{}) int {
	type target struct {
		call *Call
		info CallInfo
	}

	m.mutex.RLock()
	targets := make([]target, 0)
	for key, call := range m.calls {
		if key.Node != node {
			continue
		}
		info := call.Snapshot()
		if info.StartedAt.IsZero() || time.Since(info.StartedAt) < m.reconcileGrace {
			continue
		}
		targets = append(targets, target{call: call, info: info})
	}
	m.mutex.RUnlock()

	reconciled := 0
	for _, item := range targets {
		sent := false
		for _, leg := range item.info.LegDetails {
			if leg.State == string(LegEnded) {
				continue
			}
			if _, ok := liveLegs[leg.ID]; ok {
				continue
			}
			event := esl.NewEvent()
			event.Node = node
			event.Set("Event-Name", "CHANNEL_DESTROY")
			event.Set("Unique-ID", leg.ID)
			event.Set("Hangup-Cause", "RECONCILE")
			if err := item.call.Send(event); err != nil {
				m.logger.Warn("reconcile event send failed",
					"call_id", item.call.ID(), "node", node, "leg", leg.ID, "error", err)
				continue
			}
			m.logger.Info("reconcile: closing missing leg",
				"call_id", item.call.ID(), "node", node, "leg", leg.ID)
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
	m.extensions.ReleaseCall(key)
	if m.forceHangup != nil {
		m.forceHangup(info)
	}
	m.logger.Debug("call removed", "call_id", key.ID, "node", key.Node, "legs", len(info.LegDetails))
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

func (m *Manager) FindByID(id string) []*Call {
	m.mutex.RLock()
	defer m.mutex.RUnlock()
	result := make([]*Call, 0, 1)
	for key, call := range m.calls {
		if key.ID == id {
			result = append(result, call)
		}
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

func (m *Manager) Snapshots(node string) []CallInfo {
	m.mutex.RLock()
	calls := make([]*Call, 0, len(m.calls))
	for key, call := range m.calls {
		if node == "" || key.Node == node {
			calls = append(calls, call)
		}
	}
	m.mutex.RUnlock()

	result := make([]CallInfo, 0, len(calls))
	for _, call := range calls {
		result = append(result, call.Snapshot())
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].StartedAt.Equal(result[j].StartedAt) {
			if result[i].Node == result[j].Node {
				return result[i].ID < result[j].ID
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
	})
}
