package acd

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/metrics"
	"github.com/sjlit/opencc/internal/telephony"
)

var errMediaStopped = errors.New("queue media stopped")

const (
	dispatchInterval    = 500 * time.Millisecond
	sweepInterval       = 5 * time.Second // liveness fallback sweep
	replyTimeout        = 2 * time.Second // Enqueue / QueueState / Reload* actor reply bound
	mediaCommandTimeout = 2 * time.Second // single media command ESL timeout
	stopWaitLimit       = 3 * time.Second // shutdown: bound on waiting for stop-media results
	mediaWorkers        = 8
	offerWorkers        = 8
	callbackWorkers     = 4
	callbackStopWait    = 2 * time.Second
	mohRetryBackoff     = 200 * time.Millisecond // doubles per attempt
	mohMaxRetries       = 3

	defaultMaxWait     = 120 * time.Second
	defaultRingTimeout = 30 * time.Second
	defaultRetryDelay  = 5 * time.Second
	// MaxQueueWait is the longest wait the ACD allows, whatever a queue or a
	// caller asks for.
	MaxQueueWait   = 3600 * time.Second
	maxRingTimeout = 55 * time.Second
	maxRetryDelay  = 60 * time.Second
	maxWrapUp      = 5 * time.Minute
	// A queue with max_waiting_calls=0 derives its admission limit from the
	// enabled member count: two waiting callers per agent, clamped to a sane
	// range. -1 disables the per-queue limit.
	autoMaxWaitingPerAgent = 2
	minAutoMaxWaiting      = 20
	maxAutoMaxWaiting      = 1000

	queueReloadRetryInterval = 5 * time.Second
	queueReloadRetryMaxDelay = time.Minute
	queueReloadTimeout       = 5 * time.Second
)

// mediaFinishTimeout bounds how long finish() waits for the stop-media
// result before force-completing (lost-result fallback; normally the result
// arrives in milliseconds). A var so tests can shorten it.
var mediaFinishTimeout = 10 * time.Second

type queueKey struct {
	Domain string
	Name   string
}

type agentKey struct {
	Domain       string
	UserID       uint64
	DeviceNumber string
}

// manager is the public facade. All mutable queue/waiter state lives in the
// actor (actorState, owned by the run goroutine); the facade only posts
// messages and waits for replies. The one exception is the dirty-queue retry
// bookkeeping below, which is guarded by reloadMutex and never touches actor
// state directly (it goes through ReloadQueue).
type manager struct {
	ctx     context.Context
	cancel  context.CancelFunc
	calls   *telephony.Manager
	devices *telephony.DeviceAPI
	connect *telephony.ConnectManager
	logger  *slog.Logger

	provider    QueueProvider
	attemptSink QueueAttemptSink
	assignSink  AssignmentSink
	media       QueueMedia
	waitingSink WaitingChangeSink
	// maxWaitingCallsPerDomain bounds waiting callers across all queues in one
	// domain. Zero disables the domain-level guard.
	maxWaitingCallsPerDomain int
	mediaWorkerCount         int
	offerWorkerCount         int

	box       *mailbox
	done      chan struct{}
	stopOnce  sync.Once
	nextID    atomic.Uint64
	offers    *workerPool
	mediaPool *mediaPool
	callbacks *callbackRunner // flow OnDone callbacks
	attempts  *callbackRunner // ordered attempt sink delivery

	reloadMutex sync.Mutex
	reloadOpMu  sync.Mutex // serializes ReloadQueue load+apply sequences
	dirtyQueues map[queueKey]queueReloadState
	retrying    bool
}

// queueReloadState tracks a failed ReloadQueue so the manager can retry it in
// the background. A database write has already committed at this point, so
// dropping the reload would leave the ACD on a stale definition.
type queueReloadState struct {
	next     time.Time
	attempts int
}

type Option func(*manager)

// WithQueueProvider supplies the domain-scoped queue repository used by
// ReloadQueue. Enqueue/QueueState do not need a provider: definitions are
// seeded into memory at startup and refreshed after writes.
func WithQueueProvider(provider QueueProvider) Option {
	return func(m *manager) {
		m.provider = provider
	}
}

// WithWaitingChangeSink registers a non-blocking notification sink for
// changes to the waiting-call projection.
func WithWaitingChangeSink(sink WaitingChangeSink) Option {
	return func(m *manager) {
		m.waitingSink = sink
	}
}

func (m *manager) notifyWaitingChanged(domain string) {
	if m == nil || m.waitingSink == nil || domain == "" {
		return
	}
	m.waitingSink.WaitingChanged(domain)
}

// WithQueueAttemptSink records queue attempt lifecycle events. The sink runs
// on the actor goroutine and must be non-blocking.
func WithQueueAttemptSink(sink QueueAttemptSink) Option {
	return func(m *manager) {
		m.attemptSink = sink
	}
}

// WithAssignmentSink receives successful ACD offer events. The sink is invoked
// on the actor goroutine after an agent leg has been originated successfully;
// implementations must never block.
func WithAssignmentSink(sink AssignmentSink) Option {
	return func(m *manager) {
		m.assignSink = sink
	}
}

// WithMaxWaitingCallsPerDomain bounds the total number of waiting callers in
// one domain across all queues. Zero disables the domain-level limit; the
// per-queue limit remains active.
func WithMaxWaitingCallsPerDomain(limit int) Option {
	return func(m *manager) {
		m.maxWaitingCallsPerDomain = limit
	}
}

// QueueMedia is implemented by telephony.QueueMedia. ACD invokes it from the
// media worker pool so ESL commands never block the actor.
type QueueMedia interface {
	Start(ctx context.Context, callKey telephony.CallKey, leg, sound string) error
	Stop(ctx context.Context, callKey telephony.CallKey, leg string) error
	Announce(ctx context.Context, callKey telephony.CallKey, leg, engine, voice, text string) error
}

func WithQueueMedia(media QueueMedia) Option {
	return func(m *manager) {
		m.media = media
	}
}

// NewManager creates the in-memory ACD and starts its actor goroutine. Queue
// definitions must be seeded with ReloadAll before Enqueue can succeed;
// agent availability lives in the telephony Runtime, never here.
func NewManager(ctx context.Context, calls *telephony.Manager, connect *telephony.ConnectManager, logger *slog.Logger, opts ...Option) Manager {
	if logger == nil {
		logger = slog.Default()
	}
	if ctx == nil {
		ctx = context.Background()
	}
	mgrCtx, cancel := context.WithCancel(ctx)
	var devices *telephony.DeviceAPI
	if calls != nil {
		devices = calls.Devices()
	}
	m := &manager{
		ctx:              mgrCtx,
		cancel:           cancel,
		calls:            calls,
		devices:          devices,
		connect:          connect,
		logger:           logger,
		dirtyQueues:      make(map[queueKey]queueReloadState),
		done:             make(chan struct{}),
		mediaWorkerCount: mediaWorkers,
		offerWorkerCount: offerWorkers,
	}
	for _, opt := range opts {
		opt(m)
	}
	m.box = newMailbox()
	metrics.GaugeFunc("acd_mailbox_depth", nil, m.box.depth)
	m.offers = newWorkerPool(m.offerWorkerCount)
	if m.media != nil {
		m.mediaPool = newMediaPool(m, m.mediaWorkerCount)
	}
	m.callbacks = newCallbackRunner(callbackWorkers, logger)
	m.attempts = newCallbackRunner(1, logger)
	go newActorState(m).run()
	return m
}

func (m *manager) post(msg message) bool {
	if m == nil || m.box == nil {
		return false
	}
	return m.box.post(msg)
}

type handle struct {
	manager *manager
	id      uint64
}

func (h *handle) Cancel(reason CancelReason) {
	if h == nil || h.manager == nil {
		return
	}
	h.manager.post(message{kind: msgCancel, id: h.id, reason: reason})
}

// Enqueue posts an enqueue request to the actor and waits for its reply.
// Database access never happens here.
func (m *manager) Enqueue(ctx context.Context, req Request) (Handle, error) {
	if m == nil || m.calls == nil || m.devices == nil || m.connect == nil {
		return nil, ErrQueueUnavailable
	}
	domain := telephony.NormalizeDomain(req.Domain)
	if domain == "" {
		return nil, fmt.Errorf("%w: domain is required", telephony.ErrInvalidArgument)
	}
	queueName := strings.TrimSpace(req.QueueName)
	if queueName == "" {
		return nil, fmt.Errorf("%w: queue is required", telephony.ErrInvalidArgument)
	}
	if req.CallKey.ID == "" || req.CallKey.Node == "" || req.CallerLegID == "" {
		return nil, fmt.Errorf("%w: missing caller", telephony.ErrInvalidArgument)
	}
	if m.calls != nil && !m.calls.NodeReady(req.CallKey.Node) {
		return nil, ErrQueueUnavailable
	}
	req.Domain = domain
	req.QueueName = queueName
	// Capture immutable caller display fields before posting to the actor so
	// waiting-call projections never need to touch the call manager from the
	// actor goroutine.
	if call, ok := m.calls.Get(req.CallKey); ok {
		info := call.Snapshot()
		if req.Caller == "" {
			req.Caller = info.Caller
		}
		if req.Callee == "" {
			req.Callee = info.Callee
		}
		if req.Direction == "" {
			req.Direction = info.Direction
		}
	}
	h := &handle{manager: m, id: m.nextID.Add(1)}
	rep := make(chan reply, 1)
	if !m.post(message{kind: msgEnqueue, id: h.id, qk: queueKey{Domain: domain, Name: queueName}, req: &req, reply: rep}) {
		return nil, ErrQueueUnavailable
	}
	select {
	case r := <-rep:
		if r.err != nil {
			return nil, r.err
		}
		return h, nil
	case <-ctx.Done():
		h.Cancel(CancelByFlow)
		return nil, ctx.Err()
	case <-time.After(replyTimeout):
		// The mailbox is FIFO: a Cancel posted right after this Enqueue
		// finishes any waiter the actor may still admit from it.
		h.Cancel(CancelByFlow)
		return nil, ErrQueueUnavailable
	}
}

// WaitingCalls asks the actor for the current queued waiters of one domain.
func (m *manager) WaitingCalls(ctx context.Context, domain string) ([]WaitingCall, error) {
	if m == nil {
		return nil, ErrQueueUnavailable
	}
	domain = telephony.NormalizeDomain(domain)
	if domain == "" {
		return nil, fmt.Errorf("%w: domain is required", telephony.ErrInvalidArgument)
	}
	rep := make(chan reply, 1)
	if !m.post(message{kind: msgWaitingCalls, qk: queueKey{Domain: domain}, reply: rep}) {
		return nil, ErrQueueUnavailable
	}
	var r reply
	select {
	case r = <-rep:
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(replyTimeout):
		return nil, ErrQueueUnavailable
	}
	if r.err != nil {
		return nil, r.err
	}
	return r.waiting, nil
}

// QueueState asks the actor for the queue snapshot (waiting count, longest
// wait, stats, definition), then counts agent states on the caller goroutine
// by reading the registry.
func (m *manager) QueueState(ctx context.Context, domain, name string) (QueueState, error) {
	if m == nil || m.devices == nil {
		return QueueState{}, ErrQueueUnavailable
	}
	domain = telephony.NormalizeDomain(domain)
	name = strings.TrimSpace(name)
	if domain == "" || name == "" {
		return QueueState{}, fmt.Errorf("%w: domain and queue are required", telephony.ErrInvalidArgument)
	}
	rep := make(chan reply, 1)
	if !m.post(message{kind: msgQueueState, qk: queueKey{Domain: domain, Name: name}, reply: rep}) {
		return QueueState{}, ErrQueueUnavailable
	}
	var r reply
	select {
	case r = <-rep:
	case <-ctx.Done():
		return QueueState{}, ctx.Err()
	case <-time.After(replyTimeout):
		return QueueState{}, ErrQueueUnavailable
	}
	if r.err != nil {
		return QueueState{}, r.err
	}
	if r.def == nil {
		return QueueState{}, ErrQueueNotFound
	}
	state := r.state
	def := r.def
	for _, member := range def.Members {
		if !member.Enabled {
			continue
		}
		state.Agents.Total++
		info, ok := m.devices.AgentInfo(domain, member.UserID)
		if !ok {
			state.Agents.LoggedOut++
			continue
		}
		if info.Assignment != nil && info.Assignment.QueueName == name {
			state.AssignedAgents++
			state.Agents.Busy++
			continue
		}
		if m.devices.RegistrationRequired() && info.ACDState == telephony.AcdAvailable && !info.Registered {
			state.Agents.NotReady++
			continue
		}
		if m.devices.AgentAvailable(domain, member.UserID, "") {
			state.Agents.Available++
			continue
		}
		switch info.ACDState {
		case telephony.AcdPaused:
			state.Agents.Paused++
		case telephony.AcdWrapUp:
			state.Agents.WrapUp++
		case telephony.AcdLoggedOut:
			state.Agents.LoggedOut++
		default:
			state.Agents.Busy++
		}
	}
	return state, nil
}

// ReloadQueue refreshes one queue definition after a repository write. The
// database load happens here, on the caller goroutine; only the resulting
// definition is posted to the actor. If the queue was deleted or disabled,
// queued callers are released with ErrQueueUnavailable (flow routes @error).
func (m *manager) ReloadQueue(ctx context.Context, domain, name string) error {
	if m == nil || m.provider == nil {
		return ErrQueueUnavailable
	}
	domain = telephony.NormalizeDomain(domain)
	name = strings.TrimSpace(name)
	if domain == "" || name == "" {
		return fmt.Errorf("%w: domain and queue are required", telephony.ErrInvalidArgument)
	}
	qk := queueKey{Domain: domain, Name: name}
	// Reloads are read-then-apply operations. Serializing them prevents an
	// older load from being applied after a later delete/update has already
	// been reflected in the actor.
	m.reloadOpMu.Lock()
	defer m.reloadOpMu.Unlock()
	def, err := m.provider.LoadQueue(ctx, domain, name)
	switch {
	case errors.Is(err, ErrQueueNotFound):
		err = m.apply(ctx, message{kind: msgRemoveQueue, qk: qk})
	case err != nil:
	default:
		if err = NormalizeQueueDefinition(def); err == nil {
			err = m.apply(ctx, message{kind: msgApplyQueue, def: def})
		}
	}
	if err != nil {
		m.markQueueDirty(qk)
		return err
	}
	m.clearQueueDirty(qk)
	return nil
}

// ReloadAll replaces the in-memory queue set with defs (already the database's
// complete view), removing queues that are absent. generation guards against
// stale snapshots resurrecting deleted queues; 0 always applies.
func (m *manager) ReloadAll(ctx context.Context, defs []QueueDefinition, generation uint64) error {
	if m == nil {
		return ErrQueueUnavailable
	}
	normalized := make([]QueueDefinition, 0, len(defs))
	for i := range defs {
		def := defs[i]
		if err := NormalizeQueueDefinition(&def); err != nil {
			return err
		}
		normalized = append(normalized, def)
	}
	return m.apply(ctx, message{kind: msgReloadAll, defs: normalized, gen: generation})
}

// apply posts a definition-changing message and waits for the actor reply.
func (m *manager) apply(ctx context.Context, msg message) error {
	rep := make(chan reply, 1)
	msg.reply = rep
	if !m.post(msg) {
		return ErrQueueUnavailable
	}
	select {
	case r := <-rep:
		return r.err
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(replyTimeout):
		return ErrQueueUnavailable
	}
}

// Close posts the close message and waits (bounded) for the actor to drain
// and stop. Safe to call more than once and on a nil manager.
func (m *manager) Close() {
	if m == nil {
		return
	}
	m.stopOnce.Do(func() {
		m.post(message{kind: msgClose})
		select {
		case <-m.done:
		case <-time.After(5 * time.Second):
			m.logger.Warn("acd actor did not stop in time")
		}
		m.box.close()
		m.callbacks.close()
		m.attempts.close()
		if !m.callbacks.wait(callbackStopWait) || !m.attempts.wait(callbackStopWait) {
			m.logger.Warn("acd callbacks did not drain in time")
		}
		m.cancel()
	})
}

// CallEvent is a CallEventSink. It only posts to the mailbox: it runs on the
// global call event loop and must never block or mutate state there.
func (m *manager) CallEvent(key telephony.CallKey, event *esl.Event) {
	if event == nil {
		return
	}
	switch event.Name() {
	case "CHANNEL_HANGUP_COMPLETE":
		m.post(message{kind: msgCallerHungUp, key: key, leg: event.UniqueID()})
	case "PLAYBACK_STOP", "CHANNEL_EXECUTE_COMPLETE":
		if isSpeakEvent(event) {
			m.post(message{kind: msgAnnounceStopped, key: key, leg: event.UniqueID()})
		}
	}
}

func isSpeakEvent(event *esl.Event) bool {
	application := strings.ToLower(strings.TrimSpace(event.Get("Application")))
	if application == "" {
		application = strings.ToLower(strings.TrimSpace(event.Get("variable_current_application")))
	}
	if application == "" {
		application = strings.ToLower(strings.TrimSpace(event.Get("variable_last_app")))
	}
	playbackFile := strings.ToLower(event.Get("Playback-File"))
	return application == "speak" || strings.Contains(playbackFile, "speak:")
}

// CallClosed implements telephony.CallEventSink.
func (m *manager) CallClosed(key telephony.CallKey) {
	m.post(message{kind: msgCallClosed, key: key})
}

// CallClosedWithReason implements telephony.CallClosedReasonSink. A node
// reconnect is a platform event, not a caller abandonment.
func (m *manager) CallClosedWithReason(key telephony.CallKey, reason string) {
	m.post(message{kind: msgCallClosed, key: key, end: reason})
}

// MarkNodeRestartCalls tells ACD which Calls are being closed by an ESL
// reconnect. FlowActor shutdown can call Handle.Cancel before
// CallClosedWithReason is delivered, so this explicit marker prevents that
// cancellation from being recorded as a caller abandon.
func (m *manager) MarkNodeRestartCalls(calls map[telephony.CallKey]struct{}) {
	if len(calls) > 0 {
		m.post(message{kind: msgMarkRestart, keys: calls})
	}
}

func (m *manager) retryDirtyQueues() {
	now := time.Now()
	m.reloadMutex.Lock()
	if m.retrying {
		m.reloadMutex.Unlock()
		return
	}
	m.retrying = true
	keys := make([]queueKey, 0, len(m.dirtyQueues))
	for qk, state := range m.dirtyQueues {
		if now.Before(state.next) {
			continue
		}
		delete(m.dirtyQueues, qk)
		keys = append(keys, qk)
	}
	m.reloadMutex.Unlock()
	defer func() {
		m.reloadMutex.Lock()
		m.retrying = false
		m.reloadMutex.Unlock()
	}()
	for _, qk := range keys {
		ctx, cancel := context.WithTimeout(m.ctx, queueReloadTimeout)
		err := m.ReloadQueue(ctx, qk.Domain, qk.Name)
		cancel()
		if err != nil {
			m.logger.Warn("queue reload retry failed",
				"domain", qk.Domain, "queue_name", qk.Name, "error", err)
		}
	}
}

func (m *manager) markQueueDirty(qk queueKey) {
	m.reloadMutex.Lock()
	if m.dirtyQueues == nil {
		m.dirtyQueues = make(map[queueKey]queueReloadState)
	}
	state := m.dirtyQueues[qk]
	state.attempts++
	delay := queueReloadRetryInterval * time.Duration(1<<min(state.attempts-1, 4))
	if delay > queueReloadRetryMaxDelay {
		delay = queueReloadRetryMaxDelay
	}
	state.next = time.Now().Add(delay)
	m.dirtyQueues[qk] = state
	m.reloadMutex.Unlock()
}

func (m *manager) clearQueueDirty(qk queueKey) {
	m.reloadMutex.Lock()
	delete(m.dirtyQueues, qk)
	m.reloadMutex.Unlock()
}

func (m *manager) emitAssigned(info AssignedCall) {
	if m == nil || m.assignSink == nil {
		return
	}
	m.assignSink.CallAssigned(info)
}

func (m *manager) emitEnded(info EndedCall) {
	if m == nil || m.assignSink == nil {
		return
	}
	m.assignSink.CallEnded(info)
}

func (m *manager) emitQueueAttempt(attempt QueueAttempt) {
	if m == nil || m.attemptSink == nil || attempt.ID == "" {
		return
	}
	sink := m.attemptSink
	if m.attempts != nil {
		m.attempts.submit(func() { sink.EnqueueQueueAttempt(attempt) })
		return
	}
	sink.EnqueueQueueAttempt(attempt)
}
