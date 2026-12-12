package ivr

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/sjlit/opencc/internal/acd"
	"github.com/sjlit/opencc/internal/cdr"
	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/telephony"
)

type FlowProvider interface {
	LoadFlow(ctx context.Context, domain, flowID string, version int) (*FlowDef, error)
}

type FlowSink interface {
	Enqueue(record cdr.FlowRecord)
}

type ConnectService interface {
	Connect(ctx context.Context, req telephony.ConnectRequest) (telephony.ConnectResult, error)
	// CancelCall abandons a connect that is still pending.
	CancelCall(key telephony.CallKey)
}

type QueueService interface {
	Enqueue(ctx context.Context, req acd.Request) (acd.Handle, error)
}

type Option func(*Manager)

func WithFlowProvider(provider FlowProvider) Option {
	return func(m *Manager) {
		m.provider = provider
	}
}

func WithFlowSink(sink FlowSink) Option {
	return func(m *Manager) {
		m.flowSink = sink
	}
}

func WithDefaultDomain(domain string) Option {
	return func(m *Manager) {
		m.defaultDomain = telephony.NormalizeDomain(domain)
	}
}

func WithConnectService(connect ConnectService) Option {
	return func(m *Manager) {
		m.connect = connect
	}
}

func WithQueueService(queue QueueService) Option {
	return func(m *Manager) {
		m.queue = queue
	}
}

// Manager owns all per-call Flow Actors. It is wired into telephony.Manager as
// a CallEventSink and starts a flow when a call with cc_flow_id parks.
type Manager struct {
	ctx           context.Context
	calls         *telephony.Manager
	nodes         *esl.NodeManager
	logger        *slog.Logger
	provider      FlowProvider
	flowSink      FlowSink
	connect       ConnectService
	queue         QueueService
	defaultDomain string

	mutex    sync.Mutex
	actors   map[telephony.CallKey]*Actor
	starting map[telephony.CallKey]struct{}
	// handoff records, per call, the flow binding that handed the call off
	// to a queue or a dialplan and then ended.
	handoff map[telephony.CallKey]string
	closed  bool

	flowMutex sync.RWMutex
	flows     map[flowKey]*Flow
}

type flowKey struct {
	domain  string
	id      string
	version int
}

func NewManager(ctx context.Context, calls *telephony.Manager, nodes *esl.NodeManager, logger *slog.Logger, opts ...Option) *Manager {
	if logger == nil {
		logger = slog.Default()
	}
	m := &Manager{
		ctx:      ctx,
		calls:    calls,
		nodes:    nodes,
		logger:   logger,
		actors:   make(map[telephony.CallKey]*Actor),
		starting: make(map[telephony.CallKey]struct{}),
		handoff:  make(map[telephony.CallKey]string),
		flows:    make(map[flowKey]*Flow),
	}
	for _, opt := range opts {
		opt(m)
	}
	if m.defaultDomain == "" {
		m.defaultDomain = telephony.DefaultDomain
	}
	return m
}

func (m *Manager) CallEvent(key telephony.CallKey, event *esl.Event) {
	if event == nil {
		return
	}
	m.mutex.Lock()
	if m.closed {
		m.mutex.Unlock()
		return
	}
	actor := m.actors[key]
	if event.Name() == "CHANNEL_PARK" && actor == nil {
		if m.handoff[key] == parkBinding(event) {
			// The flow handed this call off and ended. The same binding
			// parking again must not start it from the beginning.
			m.mutex.Unlock()
			return
		}
		if event.Get("variable_cc_flow_id") == "" {
			m.mutex.Unlock()
			return
		}
		if _, ok := m.starting[key]; ok {
			m.mutex.Unlock()
			return
		}
		// Reserve the startup slot before doing any I/O; a second
		// CHANNEL_PARK must not create a second actor for the same call.
		m.starting[key] = struct{}{}
		m.mutex.Unlock()
		go m.startFlow(key, event)
		return
	}
	m.mutex.Unlock()
	if actor != nil {
		actor.Send(event)
	}
}

func (m *Manager) CallClosed(key telephony.CallKey) {
	m.mutex.Lock()
	delete(m.starting, key)
	delete(m.handoff, key)
	actor := m.actors[key]
	delete(m.actors, key)
	m.mutex.Unlock()
	if actor != nil {
		actor.StopForCallEnd()
	}
}

// markHandoff records that a flow gave the call away and ended.
func (m *Manager) markHandoff(key telephony.CallKey, binding string) {
	m.mutex.Lock()
	m.handoff[key] = binding
	m.mutex.Unlock()
}

// forceCloseCall force-closes the call when legID is still up. The call's own
// teardown then hangs up its legs and records reason as the end reason.
func (m *Manager) forceCloseCall(key telephony.CallKey, legID, reason string) {
	if m.calls == nil {
		return
	}
	call, ok := m.calls.Get(key)
	if !ok {
		return
	}
	info := call.Snapshot()
	if info.State == telephony.StateEnded.String() {
		return
	}
	for _, leg := range info.Legs {
		if leg.LegID == legID && leg.State != string(telephony.LegEnded) {
			call.ForceClose(reason)
			return
		}
	}
}

func (m *Manager) startFlow(key telephony.CallKey, park *esl.Event) {
	defer func() {
		m.mutex.Lock()
		delete(m.starting, key)
		m.mutex.Unlock()
	}()
	flowID := park.Get("variable_cc_flow_id")
	if flowID == "" {
		m.failStart(key, park.UniqueID(), "missing cc_flow_id")
		return
	}
	domain := telephony.DomainFromEvent(park, m.defaultDomain)
	if _, ok := m.calls.Get(key); !ok {
		m.failStart(key, park.UniqueID(), "call not found")
		return
	}
	node, ok := m.nodes.Get(key.Node)
	if !ok || !node.Connected() {
		m.failStart(key, park.UniqueID(), "node unavailable")
		return
	}
	version, _ := strconv.Atoi(park.Get("variable_cc_flow_version"))
	flow, err := m.loadFlow(domain, flowID, version)
	if err != nil {
		m.failStart(key, park.UniqueID(), "load flow: "+err.Error())
		return
	}
	if _, ok := m.calls.Get(key); !ok {
		m.failStart(key, park.UniqueID(), "call closed while loading flow")
		return
	}
	leg := flowLeg{
		key:     key,
		call:    callAttributes(park, key.ID, domain),
		legID:   park.UniqueID(),
		binding: parkBinding(park),
		client:  node,
	}
	actor := newActor(m, leg, flow)
	m.mutex.Lock()
	if m.closed {
		m.mutex.Unlock()
		actor.Stop()
		return
	}
	m.actors[key] = actor
	m.mutex.Unlock()
	actor.Start()
	m.logger.Info("flow started", "call_id", key.ID, "domain", domain, "node", key.Node,
		"leg_id", leg.legID, "flow_id", flow.ID, "version", flow.Version)
}

// parkBinding identifies the flow a park event selects.
func parkBinding(event *esl.Event) string {
	return event.Get("variable_cc_flow_id") + "@" + event.Get("variable_cc_flow_version")
}

func callAttributes(park *esl.Event, id, domain string) CallAttributes {
	return CallAttributes{
		ID:           id,
		Domain:       domain,
		CallerNumber: park.Getter("Caller-Caller-Id-Number", "variable_caller_id_number"),
		CallerName:   park.Getter("Caller-Caller-Id-Name", "variable_caller_id_name"),
		Destination:  park.Getter("Caller-Destination-Number", "variable_destination_number"),
	}
}

// loadFlow returns the compiled flow for a domain. Running actors keep their
// compiled flow; only new calls load again.
func (m *Manager) loadFlow(domain, flowID string, version int) (*Flow, error) {
	domain = telephony.NormalizeDomain(domain)
	if domain == "" {
		domain = m.defaultDomain
	}
	key := flowKey{domain: domain, id: flowID, version: version}
	m.flowMutex.RLock()
	cached, ok := m.flows[key]
	m.flowMutex.RUnlock()
	if ok {
		return cached, nil
	}

	var (
		def    *FlowDef
		err    error
		loaded bool
	)
	if m.provider != nil {
		def, err = m.provider.LoadFlow(m.ctx, domain, flowID, version)
		loaded = err == nil && def != nil
	}
	if err != nil {
		if flowID != "default" {
			return nil, err
		}
		m.logger.Warn("load default flow failed, using built-in fallback", "domain", domain,
			"flow_id", flowID, "version", version, "error", err)
	}
	if !loaded {
		if flowID != "default" {
			return nil, ErrFlowNotFound
		}
		def = DefaultFlow()
	}
	if def.ID == "" {
		def.ID = flowID
	}
	if def.Domain == "" {
		def.Domain = domain
	}
	flow, lint := Compile(def)
	if flow == nil {
		return nil, fmt.Errorf("invalid flow %s: %w", flowID, &ValidationError{Issues: lint.Errors})
	}
	if !loaded {
		// Do not cache a built-in fallback. A transient database failure must
		// not pin all future calls in this domain to the fallback flow.
		return flow, nil
	}
	m.flowMutex.Lock()
	m.flows[key] = flow
	m.flowMutex.Unlock()
	return flow, nil
}

// InvalidateFlow drops every cached version of one flow. Running actors keep
// the *Flow they already loaded; only future calls reload from the provider.
func (m *Manager) InvalidateFlow(domain, flowID string) {
	domain = telephony.NormalizeDomain(domain)
	if domain == "" {
		domain = m.defaultDomain
	}
	m.flowMutex.Lock()
	for key := range m.flows {
		// The default flow can fall back to the default domain, so a change
		// there affects every domain that uses the shared fallback.
		if key.id == flowID && (key.domain == domain || (flowID == "default" && domain == "default")) {
			delete(m.flows, key)
		}
	}
	m.flowMutex.Unlock()
}

func (m *Manager) InvalidateDomain(domain string) {
	domain = telephony.NormalizeDomain(domain)
	if domain == "" {
		domain = m.defaultDomain
	}
	m.flowMutex.Lock()
	for key := range m.flows {
		if key.domain == domain || (domain == "default" && key.id == "default") {
			delete(m.flows, key)
		}
	}
	m.flowMutex.Unlock()
}

func (m *Manager) failStart(key telephony.CallKey, legID, reason string) {
	m.mutex.Lock()
	delete(m.actors, key)
	m.mutex.Unlock()
	m.logger.Warn("flow not started", "call_id", key.ID, "node", key.Node, "leg_id", legID, "reason", reason)
	if legID == "" {
		return
	}
	node, ok := m.nodes.Get(key.Node)
	if !ok || !node.Connected() {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := node.Hangup(ctx, legID, "NORMAL_CLEARING"); err != nil {
			m.logger.Warn("flow start failure hangup failed", "call_id", key.ID, "leg_id", legID, "error", err)
		}
	}()
}

func (m *Manager) actorDone(key telephony.CallKey, actor *Actor) {
	m.mutex.Lock()
	if m.actors[key] == actor {
		delete(m.actors, key)
	}
	m.mutex.Unlock()
}

func (m *Manager) Close() {
	m.mutex.Lock()
	if m.closed {
		m.mutex.Unlock()
		return
	}
	m.closed = true
	actors := make([]*Actor, 0, len(m.actors))
	for _, actor := range m.actors {
		if actor != nil {
			actors = append(actors, actor)
		}
	}
	m.actors = make(map[telephony.CallKey]*Actor)
	m.starting = make(map[telephony.CallKey]struct{})
	m.handoff = make(map[telephony.CallKey]string)
	m.mutex.Unlock()
	for _, actor := range actors {
		actor.Stop()
	}
	deadline := time.Now().Add(2 * time.Second)
	for _, actor := range actors {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			m.logger.Warn("flow actors did not stop in time",
				"call_id", actor.key.ID, "node", actor.key.Node)
			break
		}
		select {
		case <-actor.done:
		case <-time.After(remaining):
			m.logger.Warn("flow actor did not stop in time",
				"call_id", actor.key.ID, "node", actor.key.Node)
		}
	}
}
