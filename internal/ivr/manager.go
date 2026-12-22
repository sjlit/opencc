package ivr

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/sjlit/opencc/internal/acd"
	"github.com/sjlit/opencc/internal/cdr"
	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/telephony"
)

type FlowProvider interface {
	LoadFlow(ctx context.Context, domain, flowID string, version int) (*FlowDef, error)
}

// ActiveFlowResolver resolves the currently published version of a flow
// without loading its definition. The store's ConfigSnapshot implements it.
type ActiveFlowResolver interface {
	ResolveFlowActive(ctx context.Context, domain, flowID string) (int, bool)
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

func WithActiveFlowResolver(resolver ActiveFlowResolver) Option {
	return func(m *Manager) {
		m.activeResolver = resolver
	}
}

// WithFlowCacheSize bounds the number of compiled flow versions kept in
// memory. Running actors keep their own references after eviction.
func WithFlowCacheSize(size int) Option {
	return func(m *Manager) {
		if size > 0 {
			m.flowCacheSize = size
		}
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

// WithSession overrides the telephony capability port (tests use a fake).
func WithSession(session Session) Option {
	return func(m *Manager) {
		if session != nil {
			m.session = session
		}
	}
}

// WithFlowRunStore wires the durable run repository. Without it the manager
// falls back to an in-memory store, used by tests.
func WithFlowRunStore(store FlowRunStore) Option {
	return func(m *Manager) {
		if store != nil {
			m.runStore = store
		}
	}
}

// Manager owns all per-call Flow Actors. It is wired into telephony.Manager as
// a CallEventSink and starts a flow when a call with cc_flow_id parks.
type Manager struct {
	ctx            context.Context
	calls          *telephony.Manager
	nodes          *esl.NodeManager
	logger         *slog.Logger
	provider       FlowProvider
	activeResolver ActiveFlowResolver
	flowSink       FlowSink
	connect        ConnectService
	queue          QueueService
	session        Session
	defaultDomain  string

	mutex    sync.Mutex
	actors   map[telephony.CallKey]*Actor
	starting map[telephony.CallKey]struct{}
	closed   bool

	runStore  FlowRunStore
	runWriter *runWriter

	flowMutex     sync.Mutex
	flows         *flowCache
	activeFlows   map[flowKey]activeFlowResolution
	flowCacheSize int
}

type flowKey struct {
	domain  string
	id      string
	version int
}

type activeFlowResolution struct {
	version int
	expires time.Time
}

func NewManager(ctx context.Context, calls *telephony.Manager, nodes *esl.NodeManager, logger *slog.Logger, opts ...Option) *Manager {
	if logger == nil {
		logger = slog.Default()
	}
	m := &Manager{
		ctx:           ctx,
		calls:         calls,
		nodes:         nodes,
		logger:        logger,
		actors:        make(map[telephony.CallKey]*Actor),
		starting:      make(map[telephony.CallKey]struct{}),
		flowCacheSize: defaultFlowCacheSize,
		activeFlows:   make(map[flowKey]activeFlowResolution),
		runStore:      newMemoryRunStore(),
		session:       eslSession{},
	}
	for _, opt := range opts {
		opt(m)
	}
	m.flows = newFlowCache(m.flowCacheSize)
	m.runWriter = newRunWriter(m.runStore, m.logger)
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
		actor.StopForCallEnd()
	}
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
	if !ok || !node.Connected() || (m.calls != nil && !m.calls.NodeReady(key.Node)) {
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

	// A channel carrying a run id belongs to an earlier execution on this
	// process (or one persisted before a crash). Terminal runs must never
	// restart when the call parks again after a handoff.
	sameBinding := func(run *FlowRun) bool {
		return run.FlowID == flow.ID && run.FlowVersion == flow.Version
	}
	ioCtx, cancelIO := context.WithTimeout(m.ctx, 5*time.Second)
	defer cancelIO()
	runID := park.Get("variable_cc_flow_run_id")
	var existing *FlowRun
	if runID != "" {
		loaded, loadErr := m.loadRunKnown(ioCtx, runID)
		if loadErr == nil {
			if loaded.Status.IsTerminal() {
				// Only the same flow binding is already finished. A new flow
				// marker (including a new version) on the same call is a new
				// invocation and must get its own run, even though the
				// channel still carries the previous run id.
				if sameBinding(loaded) {
					m.logger.Info("flow run already finished", "call_id", key.ID, "run_id", runID,
						"status", loaded.Status)
					return
				}
			} else if sameBinding(loaded) {
				existing = loaded
			}
		} else if !errors.Is(loadErr, ErrRunNotFound) {
			m.logger.Warn("load flow run failed", "call_id", key.ID, "run_id", runID, "error", loadErr)
		}
	}
	if existing == nil {
		// Fallback for a park that lost the channel variable (or a test
		// harness that builds a fresh event): a terminal latest run for this
		// call must still prevent replaying the same flow binding after a
		// handoff.
		if loaded, loadErr := m.runStore.LoadActiveRun(ioCtx, key.Node, key.ID); loadErr == nil {
			if pending := m.runWriter.lookup(loaded.ID); pending != nil {
				loaded = pending
			}
			if loaded.Status.IsTerminal() {
				if sameBinding(loaded) {
					m.logger.Info("flow run already finished", "call_id", key.ID, "run_id", loaded.ID,
						"status", loaded.Status)
					return
				}
			} else if sameBinding(loaded) {
				existing = loaded
			}
		}
	}
	if existing == nil {
		now := time.Now()
		existing = &FlowRun{
			ID:          uuid.NewString(),
			Domain:      domain,
			Node:        key.Node,
			CallID:      key.ID,
			LegID:       park.UniqueID(),
			FlowID:      flow.ID,
			FlowVersion: flow.Version,
			Status:      RunRunning,
			CurrentNode: flow.Start().ID,
			Variables:   map[string]string{},
			StartedAt:   now,
			UpdatedAt:   now,
		}
		if err := m.runStore.CreateRun(ioCtx, existing); err != nil {
			m.logger.Warn("create flow run failed", "call_id", key.ID, "run_id", existing.ID, "error", err)
		}
		if _, err := node.API(ioCtx, "uuid_setvar "+park.UniqueID()+" cc_flow_run_id "+existing.ID); err != nil {
			m.logger.Warn("set flow run id failed", "call_id", key.ID, "run_id", existing.ID, "error", err)
		}
	}

	leg := flowLeg{
		key:     key,
		call:    callAttributes(park, key.ID, domain),
		legID:   park.UniqueID(),
		binding: parkBinding(park),
		client:  node,
	}
	actor := newActor(m, leg, flow, existing)
	if _, ok := m.calls.Get(key); !ok {
		actor.Stop()
		return
	}
	m.mutex.Lock()
	if m.closed {
		m.mutex.Unlock()
		actor.Stop()
		return
	}
	// CallClosed may have removed the startup reservation while startup I/O
	// was in progress; registering the actor then would leave a zombie.
	if _, ok := m.starting[key]; !ok {
		m.mutex.Unlock()
		actor.Stop()
		return
	}
	m.actors[key] = actor
	m.mutex.Unlock()
	actor.Start()
	m.logger.Info("flow started", "call_id", key.ID, "domain", domain, "node", key.Node,
		"leg_id", leg.legID, "flow_id", flow.ID, "version", flow.Version, "run_id", existing.ID)
}

// loadRunKnown returns the latest in-memory retry snapshot when one exists,
// otherwise the durable row. A failed terminal persist is still pending in
// memory and must win over the older running row in the store.
func (m *Manager) loadRunKnown(ctx context.Context, runID string) (*FlowRun, error) {
	if pending := m.runWriter.lookup(runID); pending != nil {
		return pending, nil
	}
	return m.runStore.GetRun(ctx, runID)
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
// compiled flow; only new calls load again. A zero version resolves the active
// release through the resolver when available, with a short-lived fallback
// cache for providers that only expose LoadFlow.
func (m *Manager) loadFlow(domain, flowID string, version int) (*Flow, error) {
	domain = telephony.NormalizeDomain(domain)
	if domain == "" {
		domain = m.defaultDomain
	}
	requestedActive := version <= 0
	if requestedActive {
		if active, ok := m.resolveActiveFlow(domain, flowID); ok {
			version = active
		}
	}
	if version > 0 {
		key := flowKey{domain: domain, id: flowID, version: version}
		m.flowMutex.Lock()
		cached := m.flows.get(key)
		m.flowMutex.Unlock()
		if cached != nil {
			return cached, nil
		}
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
	if version > 0 {
		def.Version = version
	} else if def.Version <= 0 {
		def.Version = 1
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
	key := flowKey{domain: domain, id: flow.ID, version: flow.Version}
	m.flowMutex.Lock()
	m.flows.put(key, flow)
	if requestedActive {
		m.cacheActiveFlowLocked(domain, flowID, flow.Version)
	}
	m.flowMutex.Unlock()
	return flow, nil
}

// activeFlowResolutionTTL bounds how long a provider-only active lookup may
// reuse a version without a resolver. Deployments wire ConfigSnapshot as the
// resolver, which updates immediately on publish.
var activeFlowResolutionTTL = time.Second

func (m *Manager) resolveActiveFlow(domain, flowID string) (int, bool) {
	if m.activeResolver != nil {
		if active, ok := m.activeResolver.ResolveFlowActive(m.ctx, domain, flowID); ok && active > 0 {
			return active, true
		}
	}
	m.flowMutex.Lock()
	defer m.flowMutex.Unlock()
	entry, ok := m.activeFlows[flowKey{domain: domain, id: flowID}]
	if !ok {
		return 0, false
	}
	if time.Now().After(entry.expires) {
		delete(m.activeFlows, flowKey{domain: domain, id: flowID})
		return 0, false
	}
	return entry.version, true
}

func (m *Manager) cacheActiveFlowLocked(domain, flowID string, version int) {
	now := time.Now()
	if len(m.activeFlows) >= 1024 {
		for key, entry := range m.activeFlows {
			if now.After(entry.expires) {
				delete(m.activeFlows, key)
			}
		}
	}
	m.activeFlows[flowKey{domain: domain, id: flowID}] = activeFlowResolution{
		version: version,
		expires: now.Add(activeFlowResolutionTTL),
	}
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
	m.runWriter.close(2 * time.Second)
}
