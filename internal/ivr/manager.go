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
	LoadFlow(ctx context.Context, domain, flowID string, version int) (*Flow, error)
}

type FlowSink interface {
	Enqueue(record cdr.FlowRecord)
}

type ConnectService interface {
	Connect(ctx context.Context, req telephony.ConnectRequest) (telephony.ConnectResult, error)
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

	mutex     sync.Mutex
	actors    map[telephony.CallKey]*Actor
	starting  map[telephony.CallKey]struct{}
	closed    bool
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
	actor := m.actors[key]
	delete(m.actors, key)
	m.mutex.Unlock()
	if actor != nil {
		actor.Stop()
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
	if _, ok := m.calls.Get(key); !ok {
		m.failStart(key, park.UniqueID(), "call closed while starting flow")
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
	actor := newActor(m, key, domain, park.UniqueID(), node, flow, m.logger, m.flowSink, m.connect, m.queue)
	m.mutex.Lock()
	if m.closed {
		m.mutex.Unlock()
		actor.Stop()
		return
	}
	m.actors[key] = actor
	m.mutex.Unlock()
	actor.Start()
	m.logger.Info("flow started", "call_id", key.ID, "domain", domain, "node", key.Node, "leg_id", park.UniqueID(), "flow_id", flow.ID, "version", flow.Version)
}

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
		flow   *Flow
		err    error
		loaded bool
	)
	if m.provider != nil {
		flow, err = m.provider.LoadFlow(m.ctx, domain, flowID, version)
		loaded = err == nil && flow != nil
	}
	if err != nil {
		if flowID == "default" {
			m.logger.Warn("load default flow failed, using built-in fallback", "domain", domain, "flow_id", flowID, "version", version, "error", err)
			flow = DefaultFlow()
		} else {
			return nil, err
		}
	}
	if flow == nil {
		if flowID == "default" {
			flow = DefaultFlow()
		} else {
			return nil, ErrFlowNotFound
		}
	}
	if flow.ID == "" {
		flow.ID = flowID
	}
	if flow.Domain == "" {
		flow.Domain = domain
	}
	if err := flow.Validate(); err != nil {
		return nil, fmt.Errorf("invalid flow %s: %w", flowID, err)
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
