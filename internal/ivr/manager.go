package ivr

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/sjlit/opencc/internal/acd"
	"github.com/sjlit/opencc/internal/cdr"
	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/flow"
	tpcontrol "github.com/sjlit/opencc/internal/telephony/control"
	tpdomain "github.com/sjlit/opencc/internal/telephony/domain"
	tpruntime "github.com/sjlit/opencc/internal/telephony/runtime"
	tptypes "github.com/sjlit/opencc/internal/telephony/types"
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
	Connect(ctx context.Context, req tpcontrol.ConnectRequest) (tpcontrol.ConnectResult, error)
	// CancelCall abandons a connect that is still pending.
	CancelCall(key tptypes.CallKey)
}

type QueueService interface {
	Enqueue(ctx context.Context, req acd.Request) (acd.Handle, error)
}

// CalendarResolver evaluates a named domain calendar at a given instant.
// found is false when the calendar does not exist.
type CalendarResolver interface {
	CalendarOpen(domain, name string, at time.Time) (open bool, found bool, err error)
}

// CallerListResolver checks membership in a named domain caller list. found
// is false when the list does not exist.
type CallerListResolver interface {
	InCallerList(domain, name, number string) (member bool, found bool, err error)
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
		m.defaultDomain = tpdomain.NormalizeDomain(domain)
	}
}

// WithRegistry injects an explicit node kind registry.
func WithRegistry(registry *Registry) Option {
	return func(m *Manager) {
		if registry != nil {
			m.registry = registry
		}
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

// WithCalendarResolver wires the schedule node's calendar lookup.
func WithCalendarResolver(resolver CalendarResolver) Option {
	return func(m *Manager) {
		m.calendars = resolver
	}
}

// WithCallerListResolver wires the in_list expression function.
func WithCallerListResolver(resolver CallerListResolver) Option {
	return func(m *Manager) {
		m.callerLists = resolver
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

// WithFlowRunSpoolDir stores terminal run summaries until the database write
// succeeds, so a crash during a database outage can replay the final outcome.
func WithFlowRunSpoolDir(dir string) Option {
	return func(m *Manager) {
		m.runSpoolDir = dir
	}
}

// Manager owns all per-call Flow Actors. It is wired into tpruntime.Manager as
// a CallEventSink and starts a flow when a call with cc_flow_id parks.
type Manager struct {
	ctx            context.Context
	calls          *tpruntime.Manager
	nodes          *esl.NodeManager
	logger         *slog.Logger
	provider       FlowProvider
	activeResolver ActiveFlowResolver
	flowSink       FlowSink
	connect        ConnectService
	queue          QueueService
	calendars      CalendarResolver
	callerLists    CallerListResolver
	session        Session
	defaultDomain  string
	registry       *Registry

	mutex     sync.Mutex
	actors    map[tptypes.CallKey]*Actor
	starting  map[tptypes.CallKey]struct{}
	completed map[tptypes.CallKey]completedFlow
	closed    bool

	runStore    FlowRunStore
	runSpoolDir string
	runWriter   *runWriter

	flowMutex     sync.Mutex
	flows         *flowCache
	flowCacheSize int
}

type flowKey struct {
	domain  string
	id      string
	version int
}

// completedFlow records the last flow binding that reached a terminal state
// for a call. It is runtime-only and prevents a repeated CHANNEL_PARK after a
// handoff from starting the same binding again.
type completedFlow struct {
	flowID      string
	flowVersion int
	runID       string
}

func NewManager(ctx context.Context, calls *tpruntime.Manager, nodes *esl.NodeManager, logger *slog.Logger, opts ...Option) *Manager {
	if logger == nil {
		logger = slog.Default()
	}
	m := &Manager{
		ctx:           ctx,
		calls:         calls,
		nodes:         nodes,
		logger:        logger,
		actors:        make(map[tptypes.CallKey]*Actor),
		starting:      make(map[tptypes.CallKey]struct{}),
		completed:     make(map[tptypes.CallKey]completedFlow),
		flowCacheSize: defaultFlowCacheSize,
		runStore:      newMemoryRunStore(),
		session:       eslSession{},
		registry:      BuiltinRegistry(),
	}
	for _, opt := range opts {
		opt(m)
	}
	m.flows = newFlowCache(m.flowCacheSize)
	m.runWriter = newRunWriter(m.runStore, m.logger, m.runSpoolDir)
	m.runWriter.start()
	if m.defaultDomain == "" {
		m.defaultDomain = tpdomain.DefaultDomain
	}
	return m
}

func (m *Manager) CallEvent(key tptypes.CallKey, event *esl.Event) {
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

func (m *Manager) CallClosed(key tptypes.CallKey) {
	m.mutex.Lock()
	delete(m.starting, key)
	delete(m.completed, key)
	actor := m.actors[key]
	delete(m.actors, key)
	m.mutex.Unlock()
	if actor != nil {
		actor.StopForCallEnd()
	}
}

// forceCloseCall force-closes the call when legID is still up. The call's own
// teardown then hangs up its legs and records reason as the end reason.
func (m *Manager) forceCloseCall(key tptypes.CallKey, legID, reason string) {
	if m.calls == nil {
		return
	}
	call, ok := m.calls.Get(key)
	if !ok {
		return
	}
	info := call.Snapshot()
	if info.State == tptypes.StateEnded.String() {
		return
	}
	for _, leg := range info.Legs {
		if leg.LegID == legID && leg.State != string(tptypes.LegEnded) {
			call.ForceClose(reason)
			return
		}
	}
}

func (m *Manager) startFlow(key tptypes.CallKey, park *esl.Event) {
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
	domain := tpdomain.DomainFromEvent(park, m.defaultDomain)
	call, ok := m.calls.Get(key)
	if !ok {
		m.failStart(key, park.UniqueID(), "call not found")
		return
	}
	callInfo := call.Snapshot()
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

	// A repeated park after a handoff carries the same flow marker and run
	// id. Suppress only the same binding for this live call; a new flow
	// version or a different flow is a new invocation. This is runtime
	// state only: clean-slate recovery never resumes a previous process.
	m.mutex.Lock()
	done, finished := m.completed[key]
	if finished && done.flowID == flow.ID && done.flowVersion == flow.Version {
		m.mutex.Unlock()
		m.logger.Info("flow run already finished", "call_id", key.ID, "run_id", done.runID,
			"flow_id", flow.ID, "version", flow.Version)
		return
	}
	m.mutex.Unlock()

	ioCtx, cancelIO := context.WithTimeout(m.ctx, 5*time.Second)
	defer cancelIO()
	now := time.Now()
	run := &FlowRun{
		ID:          uuid.NewString(),
		Domain:      domain,
		Node:        key.Node,
		CallID:      key.ID,
		LegID:       park.UniqueID(),
		FlowID:      flow.ID,
		FlowVersion: flow.Version,
		Status:      RunRunning,
		CurrentNode: flow.Start().ID,
		StartedAt:   now,
		UpdatedAt:   now,
	}
	// Observability persistence is asynchronous and never gates call flow.
	m.runWriter.enqueueRun(cloneRun(run))
	if _, err := node.API(ioCtx, "uuid_setvar "+park.UniqueID()+" cc_flow_run_id "+run.ID); err != nil {
		m.logger.Warn("set flow run id failed", "call_id", key.ID, "run_id", run.ID, "error", err)
	}

	callAttrs := callAttributes(park, key.ID, domain)
	if !callInfo.StartedAt.IsZero() {
		callAttrs.CallStartedAt = callInfo.StartedAt
	}
	leg := flowLeg{
		key:     key,
		call:    callAttrs,
		legID:   park.UniqueID(),
		binding: parkBinding(park),
		client:  node,
	}
	actor := newActor(m, leg, flow, run)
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
		"leg_id", leg.legID, "flow_id", flow.ID, "version", flow.Version, "run_id", run.ID)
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
	domain = tpdomain.NormalizeDomain(domain)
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
		def = flow.DefaultFlow()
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
	flow, lint := Compile(def, m.registry)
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
	m.flowMutex.Unlock()
	return flow, nil
}

func (m *Manager) resolveActiveFlow(domain, flowID string) (int, bool) {
	if m.activeResolver == nil {
		return 0, false
	}
	active, ok := m.activeResolver.ResolveFlowActive(m.ctx, domain, flowID)
	if !ok || active <= 0 {
		return 0, false
	}
	return active, true
}

func (m *Manager) failStart(key tptypes.CallKey, legID, reason string) {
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

func (m *Manager) actorDone(key tptypes.CallKey, actor *Actor) {
	m.mutex.Lock()
	if m.actors[key] == actor {
		delete(m.actors, key)
	}
	m.mutex.Unlock()
}

// markFlowFinished remembers the terminal flow binding for a live call so a
// repeated park cannot restart it. CallClosed clears the entry.
func (m *Manager) markFlowFinished(key tptypes.CallKey, flowID string, version int, runID string) {
	m.mutex.Lock()
	m.completed[key] = completedFlow{flowID: flowID, flowVersion: version, runID: runID}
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
	m.actors = make(map[tptypes.CallKey]*Actor)
	m.starting = make(map[tptypes.CallKey]struct{})
	m.completed = make(map[tptypes.CallKey]completedFlow)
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
