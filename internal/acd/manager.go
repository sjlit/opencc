package acd

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/metrics"
	"github.com/sjlit/opencc/internal/telephony"
)

var agentPattern = regexp.MustCompile(`^[A-Za-z0-9_+*#.\-]{1,64}$`)

var errMediaStopped = errors.New("queue media stopped")

const (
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
	dispatchInterval       = 500 * time.Millisecond

	queueReloadRetryInterval = 5 * time.Second
	queueReloadRetryMaxDelay = time.Minute
	queueReloadTimeout       = 5 * time.Second
)

type queueKey struct {
	Domain string
	Name   string
}

type agentKey struct {
	Domain       string
	UserID       uint64
	DeviceNumber string
}

type waiter struct {
	id               uint64
	attemptID        string
	req              Request
	deadline         time.Time
	timer            *time.Timer
	queued           bool
	canceled         bool
	done             bool
	hasAgent         bool
	agent            agentKey
	activeConnect    string
	attempts         int
	retryDelay       time.Duration
	ringTimeout      time.Duration
	maxWait          time.Duration
	serviceLevel     time.Duration
	wrapUp           time.Duration
	attemptResult    QueueAttemptResult
	answeredLeg      string
	dequeuedAt       time.Time
	moh              string
	ttsEngine        string
	ttsVoice         string
	announceTemplate string
	announceInterval time.Duration
	announceTimer    *time.Timer
	announceFallback *time.Timer
	announcePlaying  bool
	answered         bool
	enqueuedAt       time.Time
	mediaMutex       sync.Mutex
	mohActive        bool
	mediaGeneration  uint64
	stats            *QueueStats
	once             sync.Once
}

type queueState struct {
	waiters []*waiter
	cursor  int
	def     *QueueDefinition
	stats   QueueStats
}

type expiredWaiter struct {
	w        *waiter
	agent    agentKey
	hadAgent bool
	// err is nil for a max-wait expiry and ErrQueueCanceled when the caller
	// disappeared before the waiter could be assigned.
	err error
}

type manager struct {
	ctx       context.Context
	cancelRun context.CancelFunc
	calls     *telephony.Manager
	devices   *telephony.DeviceRegistry
	connect   *telephony.ConnectManager
	logger    *slog.Logger
	stop      chan struct{}

	mutex       sync.Mutex
	closed      bool
	stopOnce    sync.Once
	wg          sync.WaitGroup
	nextID      uint64
	provider    QueueProvider
	attemptSink QueueAttemptSink
	media       QueueMedia
	// maxWaitingCallsPerDomain bounds waiting callers across all queues in one
	// domain. Zero disables the domain-level guard.
	maxWaitingCallsPerDomain int
	mediaCmds                chan mediaCommand
	mediaMutex               sync.Mutex
	mediaClosed              bool
	waiters                  map[uint64]*waiter
	queues                   map[queueKey]*queueState
	dispatching              map[queueKey]bool
	dirty                    map[queueKey]bool
	restartCalls             map[telephony.CallKey]time.Time

	reloadMutex sync.Mutex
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

// WithQueueProvider supplies the domain-scoped queue repository. Without a
// provider Enqueue returns ErrQueueUnavailable.
func WithQueueProvider(provider QueueProvider) Option {
	return func(m *manager) {
		m.provider = provider
	}
}

// WithQueueAttemptSink records queue attempt lifecycle events. The sink runs
// outside the queue lock and must be non-blocking.
func WithQueueAttemptSink(sink QueueAttemptSink) Option {
	return func(m *manager) {
		m.attemptSink = sink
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

// QueueMedia is implemented by telephony.QueueMedia. ACD invokes it from a
// dedicated worker so ESL commands never block queue state transitions.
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

type mediaCommandKind int

const (
	mediaStart mediaCommandKind = iota + 1
	mediaStop
	mediaAnnounce
)

type mediaCommand struct {
	kind       mediaCommandKind
	key        telephony.CallKey
	leg        string
	sound      string
	engine     string
	voice      string
	text       string
	generation uint64
	done       chan error
}

// NewManager creates the in-memory ACD. Queue definitions come from the
// domain-scoped QueueProvider; agent availability is never stored here: it
// lives in DeviceRegistry.
func NewManager(ctx context.Context, calls *telephony.Manager, connect *telephony.ConnectManager, logger *slog.Logger, opts ...Option) Manager {
	if logger == nil {
		logger = slog.Default()
	}
	if ctx == nil {
		ctx = context.Background()
	}
	mgrCtx, cancel := context.WithCancel(ctx)
	var devices *telephony.DeviceRegistry
	if calls != nil {
		devices = calls.Devices()
	}
	m := &manager{
		ctx:          mgrCtx,
		cancelRun:    cancel,
		calls:        calls,
		devices:      devices,
		connect:      connect,
		logger:       logger,
		stop:         make(chan struct{}),
		waiters:      make(map[uint64]*waiter),
		queues:       make(map[queueKey]*queueState),
		dispatching:  make(map[queueKey]bool),
		dirty:        make(map[queueKey]bool),
		restartCalls: make(map[telephony.CallKey]time.Time),
		dirtyQueues:  make(map[queueKey]queueReloadState),
	}
	for _, opt := range opts {
		opt(m)
	}
	if m.media != nil {
		m.mediaCmds = make(chan mediaCommand, 128)
		m.runAsync(m.runMedia)
	}
	m.runAsync(m.run)
	return m
}

// runAsync starts a manager goroutine and tracks it for Close. It refuses new
// work once the manager is closed.
func (m *manager) runAsync(fn func()) bool {
	m.mutex.Lock()
	if m.closed {
		m.mutex.Unlock()
		return false
	}
	m.wg.Add(1)
	m.mutex.Unlock()
	go func() {
		defer m.wg.Done()
		fn()
	}()
	return true
}

func (m *manager) runMedia() {
	defer m.drainMedia()
	for {
		select {
		case <-m.ctx.Done():
			return
		case <-m.stop:
			return
		case cmd := <-m.mediaCmds:
			ctx, cancel := context.WithTimeout(m.ctx, 3*time.Second)
			var err error
			switch cmd.kind {
			case mediaStart:
				err = m.media.Start(ctx, cmd.key, cmd.leg, cmd.sound)
			case mediaStop:
				err = m.media.Stop(ctx, cmd.key, cmd.leg)
			case mediaAnnounce:
				err = m.media.Announce(ctx, cmd.key, cmd.leg, cmd.engine, cmd.voice, cmd.text)
			}
			cancel()
			if isGoneChannelError(err) {
				// The caller hung up before the stop/start command reached
				// FreeSWITCH. This is expected teardown, not a media failure.
				m.logger.Debug("queue media skipped for gone channel",
					"call_id", cmd.key.ID, "leg_id", cmd.leg, "kind", cmd.kind, "error", err)
				err = nil
			}
			signalMediaDone(cmd, err)
			if err != nil {
				m.logger.Warn("queue media command failed",
					"call_id", cmd.key.ID, "leg_id", cmd.leg, "kind", cmd.kind, "error", err)
			}
		}
	}
}

// drainMedia releases commands left in the queue after the worker stops so
// their result waiters do not leak.
func (m *manager) drainMedia() {
	for {
		select {
		case cmd := <-m.mediaCmds:
			signalMediaDone(cmd, errMediaStopped)
		default:
			return
		}
	}
}

func isGoneChannelError(err error) bool {
	return err != nil && strings.Contains(err.Error(), "No such channel")
}

func signalMediaDone(cmd mediaCommand, err error) {
	if cmd.done == nil {
		return
	}
	select {
	case cmd.done <- err:
	default:
	}
}

func (m *manager) startMedia(w *waiter) {
	if m == nil || m.media == nil || w == nil || w.moh == "" {
		return
	}
	w.mediaMutex.Lock()
	if w.mohActive {
		w.mediaMutex.Unlock()
		return
	}
	w.mohActive = true
	w.mediaGeneration++
	generation := w.mediaGeneration
	w.mediaMutex.Unlock()
	done := make(chan error, 1)
	m.enqueueMedia(mediaCommand{
		kind:       mediaStart,
		key:        w.req.CallKey,
		leg:        w.req.CallerLegID,
		sound:      w.moh,
		generation: generation,
		done:       done,
	})
	go m.mediaStartResult(w, generation, done)
}

func (m *manager) mediaStartResult(w *waiter, generation uint64, done <-chan error) {
	if err := <-done; err != nil {
		w.mediaMutex.Lock()
		if w.mediaGeneration == generation {
			w.mohActive = false
		}
		w.mediaMutex.Unlock()
	}
}

func (m *manager) stopMedia(w *waiter) {
	if m == nil || m.media == nil || w == nil || w.moh == "" {
		return
	}
	w.mediaMutex.Lock()
	if !w.mohActive {
		w.mediaMutex.Unlock()
		return
	}
	w.mohActive = false
	w.mediaGeneration++
	w.mediaMutex.Unlock()
	m.enqueueMedia(mediaCommand{
		kind: mediaStop,
		key:  w.req.CallKey,
		leg:  w.req.CallerLegID,
	})
}

// stopWaitingMedia stops both MOH and an in-flight TTS announcement. Unlike
// stopMedia it is not gated on mohActive: announce() sets mohActive=false
// before speaking, so answer/cancel must still send a uuid_break.
// final marks the waiter as answered so late announce timers cannot restart
// media; a recoverable connect failure passes final=false.
func (m *manager) stopWaitingMedia(w *waiter, final bool) {
	m.stopWaitingMediaWithDone(w, final, nil)
}

func (m *manager) stopWaitingMediaWithDone(w *waiter, final bool, done chan error) {
	if m == nil || m.media == nil || w == nil {
		signalMediaDone(mediaCommand{done: done}, nil)
		return
	}
	m.mutex.Lock()
	w.answered = final
	if w.announceTimer != nil {
		w.announceTimer.Stop()
		w.announceTimer = nil
	}
	if w.announceFallback != nil {
		w.announceFallback.Stop()
		w.announceFallback = nil
	}
	w.announcePlaying = false
	m.mutex.Unlock()

	w.mediaMutex.Lock()
	w.mohActive = false
	w.mediaGeneration++
	w.mediaMutex.Unlock()
	m.enqueueMedia(mediaCommand{
		kind: mediaStop,
		key:  w.req.CallKey,
		leg:  w.req.CallerLegID,
		done: done,
	})
}

// prepareBridge stops queue MOH/TTS and waits for the media worker to
// acknowledge. ConnectManager calls it after the agent leg parks, immediately
// before uuid_bridge.
func (m *manager) prepareBridge(ctx context.Context, w *waiter) error {
	if m == nil || m.media == nil || w == nil {
		return nil
	}
	done := make(chan error, 1)
	m.stopWaitingMediaWithDone(w, true, done)
	select {
	case err := <-done:
		if err != nil && !errors.Is(err, errMediaStopped) {
			return fmt.Errorf("stop queue media: %w", err)
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (m *manager) enqueueMedia(cmd mediaCommand) {
	if m.mediaCmds == nil {
		signalMediaDone(cmd, errMediaStopped)
		return
	}
	m.mediaMutex.Lock()
	if m.mediaClosed {
		m.mediaMutex.Unlock()
		signalMediaDone(cmd, errMediaStopped)
		return
	}
	select {
	case m.mediaCmds <- cmd:
		m.mediaMutex.Unlock()
	default:
		m.mediaMutex.Unlock()
		signalMediaDone(cmd, fmt.Errorf("queue media queue is full"))
		m.logger.Warn("queue media queue full", "call_id", cmd.key.ID, "leg_id", cmd.leg, "kind", cmd.kind)
	}
}

func (m *manager) scheduleAnnounce(w *waiter) {
	if m == nil || m.media == nil || w == nil || w.announceInterval <= 0 || w.announceTemplate == "" {
		return
	}
	m.mutex.Lock()
	defer m.mutex.Unlock()
	if m.waiters[w.id] != w || w.done || w.canceled || w.answered || w.announcePlaying {
		return
	}
	w.announceTimer = time.AfterFunc(w.announceInterval, func() { m.announce(w.id) })
}

func (m *manager) announce(id uint64) {
	m.mutex.Lock()
	w := m.waiters[id]
	if w == nil || w.done || w.canceled || w.answered || w.announceInterval <= 0 {
		m.mutex.Unlock()
		return
	}
	w.announceTimer = nil
	if w.announcePlaying {
		// The previous TTS is still playing; try again next interval.
		w.announceTimer = time.AfterFunc(w.announceInterval, func() { m.announce(id) })
		m.mutex.Unlock()
		return
	}
	position := m.positionLocked(w)
	waitSeconds := max(int(time.Since(w.enqueuedAt)/time.Second), 0)
	text := renderAnnouncement(w.announceTemplate, position, waitSeconds, w.req.QueueName)
	engine, voice := w.ttsEngine, w.ttsVoice
	w.announcePlaying = true
	duration := estimateAnnounceDuration(text)
	w.announceFallback = time.AfterFunc(duration, func() { m.announceDone(id) })
	// Enqueue stop + announce while holding the state lock. A concurrent
	// cancel/assign then enqueues any further media command after these.
	m.stopMedia(w)
	done := make(chan error, 1)
	m.enqueueMedia(mediaCommand{
		kind:   mediaAnnounce,
		key:    w.req.CallKey,
		leg:    w.req.CallerLegID,
		engine: engine,
		voice:  voice,
		text:   text,
		done:   done,
	})
	m.mutex.Unlock()
	go m.announceResult(w, done)
}

func (m *manager) announceResult(w *waiter, done <-chan error) {
	if err := <-done; err == nil {
		return
	}
	m.mutex.Lock()
	if m.waiters[w.id] != w || w.done || w.canceled || w.answered || !w.announcePlaying {
		m.mutex.Unlock()
		return
	}
	w.announcePlaying = false
	if w.announceFallback != nil {
		w.announceFallback.Stop()
		w.announceFallback = nil
	}
	m.mutex.Unlock()
	m.startMedia(w)
	m.scheduleAnnounce(w)
	m.logger.Warn("queue tts announcement failed",
		"call_id", w.req.CallKey.ID, "queue_name", w.req.QueueName, "leg_id", w.req.CallerLegID)
}

func (m *manager) announceDone(id uint64) {
	m.mutex.Lock()
	w := m.waiters[id]
	if w == nil || w.done || w.canceled || !w.announcePlaying {
		m.mutex.Unlock()
		return
	}
	if w.answered {
		w.announcePlaying = false
		if w.announceFallback != nil {
			w.announceFallback.Stop()
			w.announceFallback = nil
		}
		m.mutex.Unlock()
		return
	}
	w.announcePlaying = false
	if w.announceFallback != nil {
		w.announceFallback.Stop()
		w.announceFallback = nil
	}
	interval := w.announceInterval
	// Restart MOH under the state lock; a concurrent cancel will enqueue its
	// stop after this start.
	m.startMedia(w)
	m.mutex.Unlock()

	if interval > 0 {
		m.scheduleAnnounce(w)
	}
}

func (m *manager) announceStopped(key telephony.CallKey, leg string) {
	var ids []uint64
	m.mutex.Lock()
	for id, w := range m.waiters {
		if w.req.CallKey != key || w.req.CallerLegID != leg || !w.announcePlaying {
			continue
		}
		ids = append(ids, id)
	}
	m.mutex.Unlock()
	for _, id := range ids {
		m.announceDone(id)
	}
}

func (m *manager) positionLocked(w *waiter) int {
	if w == nil {
		return 1
	}
	qs := m.queues[queueKey{Domain: w.req.Domain, Name: w.req.QueueName}]
	if qs == nil {
		return 1
	}
	position := 0
	for _, item := range qs.waiters {
		if item == nil || item.done || item.canceled {
			continue
		}
		position++
		if item == w {
			return position
		}
	}
	return 1
}

func renderAnnouncement(template string, position, waitSeconds int, queue string) string {
	return strings.NewReplacer(
		"{position}", strconv.Itoa(position),
		"{wait_seconds}", strconv.Itoa(waitSeconds),
		"{queue}", queue,
	).Replace(template)
}

func estimateAnnounceDuration(text string) time.Duration {
	runes := utf8.RuneCountInString(text)
	d := max(3*time.Second+time.Duration(runes)*350*time.Millisecond, 4*time.Second)
	if d > 30*time.Second {
		d = 30 * time.Second
	}
	return d
}

func (m *manager) run() {
	ticker := time.NewTicker(dispatchInterval)
	defer ticker.Stop()
	reloadTicker := time.NewTicker(queueReloadRetryInterval)
	defer reloadTicker.Stop()
	for {
		select {
		case <-m.ctx.Done():
			return
		case <-m.stop:
			return
		case <-ticker.C:
			m.dispatchWaiting()
		case <-reloadTicker.C:
			// Never let a slow database block the dispatch tick. A guard in
			// retryDirtyQueues keeps at most one retry pass in flight.
			go m.retryDirtyQueues()
		}
	}
}

// retryDirtyQueues reloads queue definitions whose last ReloadQueue failed.
// A committed queue write must eventually reach the ACD even if the first
// reload hit a transient database error.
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

func (m *manager) dispatchWaiting() {
	m.publishQueueMetrics()
	m.mutex.Lock()
	if m.closed {
		m.mutex.Unlock()
		return
	}
	keys := make([]queueKey, 0, len(m.queues))
	for qk, qs := range m.queues {
		if len(qs.waiters) > 0 {
			keys = append(keys, qk)
		}
	}
	m.mutex.Unlock()
	for _, qk := range keys {
		m.dispatch(qk)
	}
}

// publishQueueMetrics refreshes the per-queue waiting gauge. It runs on the
// dispatch tick so the gauge follows every enqueue/cancel/assign path without
// adding a metrics update to each state transition.
func (m *manager) publishQueueMetrics() {
	type waitingSnapshot struct {
		key     queueKey
		waiting int
	}
	m.mutex.Lock()
	snapshots := make([]waitingSnapshot, 0, len(m.queues))
	for qk, qs := range m.queues {
		if qs == nil {
			continue
		}
		waiting := 0
		for _, w := range qs.waiters {
			if w != nil && !w.done && !w.canceled {
				waiting++
			}
		}
		snapshots = append(snapshots, waitingSnapshot{key: qk, waiting: waiting})
	}
	m.mutex.Unlock()
	for _, snapshot := range snapshots {
		metrics.Gauge("acd_waiting", map[string]string{
			"domain":     snapshot.key.Domain,
			"queue_name": snapshot.key.Name,
		}).Store(int64(snapshot.waiting))
	}
}

// effectiveMaxWaitingCalls resolves the queue's waiting-call limit. A
// positive value is explicit; 0 derives two waiting slots per enabled member
// (clamped to [20,1000]); -1 disables the per-queue limit.
func effectiveMaxWaitingCalls(def *QueueDefinition) int {
	if def == nil {
		return 0
	}
	if def.MaxWaitingCalls < 0 {
		return -1
	}
	if def.MaxWaitingCalls > 0 {
		return def.MaxWaitingCalls
	}
	members := 0
	for _, member := range def.Members {
		if member.Enabled {
			members++
		}
	}
	limit := members * autoMaxWaitingPerAgent
	if limit < minAutoMaxWaiting {
		limit = minAutoMaxWaiting
	}
	if limit > maxAutoMaxWaiting {
		limit = maxAutoMaxWaiting
	}
	return limit
}

// waitingCallsForDomainLocked counts live waiters in one domain. The caller
// must hold m.mutex.
func (m *manager) waitingCallsForDomainLocked(domain string) int {
	total := 0
	for qk, qs := range m.queues {
		if qk.Domain != domain || qs == nil {
			continue
		}
		for _, w := range qs.waiters {
			if w != nil && !w.done && !w.canceled {
				total++
			}
		}
	}
	return total
}

func (m *manager) Enqueue(ctx context.Context, req Request) (Handle, error) {
	if m == nil || m.calls == nil || m.devices == nil || m.connect == nil || m.provider == nil {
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
	qk := queueKey{Domain: domain, Name: queueName}
	def, err := m.queueDefinition(ctx, qk)
	if err != nil {
		return nil, err
	}
	if def == nil || !def.Enabled {
		return nil, ErrQueueUnavailable
	}
	req.Domain = domain
	req.QueueName = queueName

	m.mutex.Lock()
	if m.closed {
		m.mutex.Unlock()
		return nil, ErrQueueUnavailable
	}
	qs := m.queueLocked(qk)
	if qs.def != nil {
		def = qs.def
	} else {
		qs.def = def
	}
	if def == nil || !def.Enabled {
		m.mutex.Unlock()
		return nil, ErrQueueUnavailable
	}
	maxWait := def.MaxWait
	if req.MaxWait > 0 {
		maxWait = req.MaxWait
	}
	if maxWait > MaxQueueWait {
		maxWait = MaxQueueWait
	}
	req.MaxWait = maxWait
	queueLimit := effectiveMaxWaitingCalls(def)
	domainFull := m.maxWaitingCallsPerDomain > 0 &&
		m.waitingCallsForDomainLocked(domain) >= m.maxWaitingCallsPerDomain
	if (queueLimit > 0 && len(qs.waiters) >= queueLimit) || domainFull {
		qs.stats.Overflow++
		reason := "queue_full"
		if domainFull {
			reason = "domain_full"
		}
		metrics.Counter("acd_overflow_total", map[string]string{
			"domain": domain, "queue_name": queueName, "reason": reason,
		}).Add(1)
		m.mutex.Unlock()
		m.emitQueueAttempt(QueueAttempt{
			ID:           uuid.NewString(),
			Domain:       domain,
			Node:         req.CallKey.Node,
			CallID:       req.CallKey.ID,
			QueueName:    queueName,
			EnqueuedAt:   time.Now(),
			DequeuedAt:   time.Now(),
			MaxWait:      maxWait,
			ServiceLevel: def.ServiceLevelTarget,
			Result:       QueueAttemptOverflow,
			Finished:     true,
		})
		return nil, ErrQueueFull
	}
	m.nextID++
	enqueuedAt := time.Now()
	w := &waiter{
		id:               m.nextID,
		attemptID:        uuid.NewString(),
		req:              req,
		deadline:         enqueuedAt.Add(maxWait),
		queued:           true,
		retryDelay:       def.RetryDelay,
		wrapUp:           def.WrapUp,
		maxWait:          maxWait,
		serviceLevel:     def.ServiceLevelTarget,
		moh:              queueMediaSound(def.MOH),
		ttsEngine:        def.TTSEngine,
		ttsVoice:         def.TTSVoice,
		announceTemplate: def.AnnounceTemplate,
		announceInterval: def.AnnounceInterval,
		enqueuedAt:       enqueuedAt,
		stats:            &qs.stats,
	}
	m.waiters[w.id] = w
	qs.waiters = append(qs.waiters, w)
	qs.stats.Enqueued++
	w.timer = time.AfterFunc(maxWait, func() { m.expire(w.id) })
	// Start MOH under the state lock so a concurrent cancel/assign observes
	// mohActive and enqueues its stop after this start.
	m.startMedia(w)
	m.mutex.Unlock()
	m.emitQueueAttemptStarted(w)
	m.scheduleAnnounce(w)
	metrics.Counter("acd_enqueued_total", map[string]string{"domain": domain, "queue_name": queueName}).Add(1)
	m.logger.Info("queue enqueued",
		"call_id", req.CallKey.ID, "domain", domain, "queue_name", queueName,
		"members", len(def.Members), "strategy", def.Strategy, "max_wait", maxWait)
	m.dispatch(qk)
	return &handle{manager: m, id: w.id, qk: qk}, nil
}

// ReloadQueue refreshes one queue definition after a repository write. If the
// queue was deleted or disabled, queued callers are released with
// ErrQueueUnavailable, which the flow routes as @error.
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
	def, err := m.provider.LoadQueue(ctx, domain, name)
	if err != nil {
		if errors.Is(err, ErrQueueNotFound) {
			m.removeQueue(qk)
			return nil
		}
		m.markQueueDirty(qk)
		return err
	}
	if err := NormalizeQueueDefinition(def); err != nil {
		return err
	}
	m.mutex.Lock()
	if m.closed {
		m.mutex.Unlock()
		return ErrQueueUnavailable
	}
	qs := m.queueLocked(qk)
	qs.def = def
	var canceled []canceledQueueWaiter
	if !def.Enabled {
		canceled = m.takeQueueWaitersLocked(qk)
	}
	m.mutex.Unlock()
	m.clearQueueDirty(qk)
	m.finishQueueWaiters(canceled, ErrQueueUnavailable)
	if def.Enabled {
		m.dispatch(qk)
	}
	return nil
}

// QueueState returns a live snapshot for one queue. It is read-only and safe
// to call while calls are being queued or connected.
func (m *manager) QueueState(ctx context.Context, domain, name string) (QueueState, error) {
	if m == nil || m.provider == nil || m.devices == nil {
		return QueueState{}, ErrQueueUnavailable
	}
	domain = telephony.NormalizeDomain(domain)
	name = strings.TrimSpace(name)
	if domain == "" || name == "" {
		return QueueState{}, fmt.Errorf("%w: domain and queue are required", telephony.ErrInvalidArgument)
	}
	qk := queueKey{Domain: domain, Name: name}
	def, err := m.queueDefinition(ctx, qk)
	if err != nil {
		return QueueState{}, err
	}
	state := QueueState{
		Domain:          def.Domain,
		Name:            def.Name,
		Enabled:         def.Enabled,
		Strategy:        def.Strategy,
		MaxWaitingCalls: effectiveMaxWaitingCalls(def),
	}

	now := time.Now()
	var longest time.Duration
	m.mutex.Lock()
	if qs := m.queues[qk]; qs != nil {
		for _, w := range qs.waiters {
			if w == nil || w.done || w.canceled {
				continue
			}
			state.WaitingCalls++
			wait := now.Sub(w.enqueuedAt)
			if wait > longest {
				longest = wait
			}
		}
		state.Stats = qs.stats
	}
	m.mutex.Unlock()
	if longest > 0 {
		state.LongestWaitSeconds = int64(longest / time.Second)
	}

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

func (m *manager) removeQueue(qk queueKey) {
	m.clearQueueDirty(qk)
	m.mutex.Lock()
	delete(m.queues, qk)
	canceled := m.takeQueueWaitersLocked(qk)
	m.mutex.Unlock()
	m.finishQueueWaiters(canceled, ErrQueueUnavailable)
}

type canceledQueueWaiter struct {
	w        *waiter
	hadAgent bool
}

func (m *manager) takeQueueWaitersLocked(qk queueKey) []canceledQueueWaiter {
	if qs := m.queues[qk]; qs != nil {
		qs.waiters = nil
	}
	canceled := make([]canceledQueueWaiter, 0)
	for id, w := range m.waiters {
		if w == nil || w.req.Domain != qk.Domain || w.req.QueueName != qk.Name {
			continue
		}
		w.done = true
		w.canceled = true
		hadAgent := w.hasAgent
		w.hasAgent = false
		delete(m.waiters, id)
		canceled = append(canceled, canceledQueueWaiter{w: w, hadAgent: hadAgent})
	}
	return canceled
}

func (m *manager) finishQueueWaiters(canceled []canceledQueueWaiter, err error) {
	for _, item := range canceled {
		item.w.attemptResult = queueAttemptResult(err)
		m.cancelTimer(item.w)
		m.stopWaitingMedia(item.w, true)
		if item.hadAgent {
			m.devices.ReleaseOffer(item.w.req.Domain, item.w.agent.UserID, item.w.req.CallKey, item.w.retryDelay, false)
			m.connect.CancelCall(item.w.req.CallKey)
		}
		m.finishWaiter(item.w, err)
	}
}

// finishWaiter records exactly one terminal result and then invokes the
// caller's OnDone callback. It is the only place queue counters are updated.
func (m *manager) finishWaiter(w *waiter, err error) {
	if w == nil {
		return
	}
	w.once.Do(func() {
		if w.dequeuedAt.IsZero() {
			w.dequeuedAt = time.Now()
		}
		if w.attemptResult == "" {
			w.attemptResult = queueAttemptResult(err)
		}
		m.recordWaiterResult(w, err)
		m.emitQueueAttemptFinished(w)
		if w.req.OnDone != nil {
			w.req.OnDone(err)
		}
	})
}

func (m *manager) recordWaiterResult(w *waiter, err error) {
	if w.stats == nil {
		return
	}
	labels := map[string]string{"domain": w.req.Domain, "queue_name": w.req.QueueName}
	metricName := ""
	result := w.attemptResult
	if result == "" {
		result = queueAttemptResult(err)
	}
	m.mutex.Lock()
	switch result {
	case QueueAttemptAnswered:
		w.stats.Answered++
		metricName = "acd_answered_total"
	case QueueAttemptTimeout:
		w.stats.Timeout++
		metricName = "acd_timeout_total"
	case QueueAttemptNodeRestart:
		w.stats.NodeRestart++
		metricName = "acd_node_restart_total"
	case QueueAttemptAbandoned, QueueAttemptCanceled:
		w.stats.Abandoned++
		metricName = "acd_abandoned_total"
	case QueueAttemptOverflow, QueueAttemptUnavailable:
		w.stats.Overflow++
		metricName = "acd_overflow_total"
		labels["reason"] = "queue_unavailable"
	}
	m.mutex.Unlock()
	if metricName != "" {
		metrics.Counter(metricName, labels).Add(1)
	}
}

func queueAttemptResult(err error) QueueAttemptResult {
	switch {
	case err == nil:
		return QueueAttemptAnswered
	case errors.Is(err, ErrQueueTimeout):
		return QueueAttemptTimeout
	case errors.Is(err, ErrQueueCanceled):
		return QueueAttemptAbandoned
	case errors.Is(err, ErrQueueUnavailable), errors.Is(err, ErrQueueFull), errors.Is(err, ErrQueueNotFound):
		return QueueAttemptOverflow
	default:
		return QueueAttemptError
	}
}

func (m *manager) emitQueueAttempt(attempt QueueAttempt) {
	if m == nil || m.attemptSink == nil || attempt.ID == "" {
		return
	}
	m.attemptSink.EnqueueQueueAttempt(attempt)
}

func (m *manager) emitQueueAttemptStarted(w *waiter) {
	if w == nil {
		return
	}
	m.emitQueueAttempt(QueueAttempt{
		ID:           w.attemptID,
		Domain:       w.req.Domain,
		Node:         w.req.CallKey.Node,
		CallID:       w.req.CallKey.ID,
		QueueName:    w.req.QueueName,
		EnqueuedAt:   w.enqueuedAt,
		MaxWait:      w.maxWait,
		ServiceLevel: w.serviceLevel,
		Result:       QueueAttemptInProgress,
	})
}

func (m *manager) emitQueueAttemptFinished(w *waiter) {
	if w == nil || w.attemptID == "" {
		return
	}
	wait := w.dequeuedAt.Sub(w.enqueuedAt)
	if wait < 0 {
		wait = 0
	}
	attempt := QueueAttempt{
		ID:            w.attemptID,
		Domain:        w.req.Domain,
		Node:          w.req.CallKey.Node,
		CallID:        w.req.CallKey.ID,
		QueueName:     w.req.QueueName,
		EnqueuedAt:    w.enqueuedAt,
		DequeuedAt:    w.dequeuedAt,
		Wait:          wait,
		MaxWait:       w.maxWait,
		ServiceLevel:  w.serviceLevel,
		Result:        w.attemptResult,
		AnsweredLegID: w.answeredLeg,
		Finished:      true,
	}
	if w.attemptResult == QueueAttemptAnswered {
		attempt.UserID = w.agent.UserID
		attempt.DeviceNumber = w.agent.DeviceNumber
	}
	m.emitQueueAttempt(attempt)
}

func (m *manager) queueDefinition(ctx context.Context, qk queueKey) (*QueueDefinition, error) {
	m.mutex.Lock()
	if qs := m.queues[qk]; qs != nil && qs.def != nil {
		def := qs.def
		m.mutex.Unlock()
		return def, nil
	}
	m.mutex.Unlock()

	def, err := m.provider.LoadQueue(ctx, qk.Domain, qk.Name)
	if err != nil {
		return nil, err
	}
	if err = NormalizeQueueDefinition(def); err != nil {
		return nil, err
	}
	m.mutex.Lock()
	qs := m.queueLocked(qk)
	qs.def = def
	m.mutex.Unlock()
	return def, nil
}

func (m *manager) CallEvent(key telephony.CallKey, event *esl.Event) {
	if event == nil {
		return
	}
	if event.Name() == "CHANNEL_HANGUP_COMPLETE" {
		m.callerHungUp(key, event.UniqueID())
		return
	}
	switch event.Name() {
	case "PLAYBACK_STOP", "CHANNEL_EXECUTE_COMPLETE":
	default:
		return
	}
	application := strings.ToLower(strings.TrimSpace(event.Get("Application")))
	if application == "" {
		application = strings.ToLower(strings.TrimSpace(event.Get("variable_current_application")))
	}
	if application == "" {
		application = strings.ToLower(strings.TrimSpace(event.Get("variable_last_app")))
	}
	playbackFile := strings.ToLower(event.Get("Playback-File"))
	if application != "speak" && !strings.Contains(playbackFile, "speak:") {
		return
	}
	m.announceStopped(key, event.UniqueID())
}

// callerHungUp removes waiters for a caller leg as soon as FreeSWITCH reports
// the hangup. Waiting for CallClosed would delay abandonment by the Call
// actor's close grace (30s), keep dead callers in the waiting list, and let
// the dispatcher try to assign agents to a call that no longer exists.
func (m *manager) callerHungUp(key telephony.CallKey, legID string) {
	if legID == "" {
		return
	}
	type canceled struct {
		w        *waiter
		hadAgent bool
	}
	keys := make(map[queueKey]struct{})
	m.mutex.Lock()
	finished := make([]canceled, 0)
	for id, w := range m.waiters {
		if w.req.CallKey != key || w.req.CallerLegID != legID {
			continue
		}
		w.done = true
		w.canceled = true
		w.attemptResult = QueueAttemptAbandoned
		hadAgent := w.hasAgent
		w.hasAgent = false
		m.removeWaiterLocked(w)
		delete(m.waiters, id)
		finished = append(finished, canceled{w: w, hadAgent: hadAgent})
		keys[queueKey{Domain: w.req.Domain, Name: w.req.QueueName}] = struct{}{}
	}
	m.mutex.Unlock()
	for _, item := range finished {
		m.cancelTimer(item.w)
		m.stopWaitingMedia(item.w, true)
		if item.hadAgent {
			m.devices.ReleaseOffer(item.w.req.Domain, item.w.agent.UserID, item.w.req.CallKey, 0, false)
			m.connect.CancelCall(item.w.req.CallKey)
		}
		m.finishWaiter(item.w, ErrQueueCanceled)
	}
	for qk := range keys {
		m.dispatch(qk)
	}
}

func (m *manager) CallClosed(key telephony.CallKey) {
	m.callClosed(key, "")
}

// CallClosedWithReason implements telephony.CallClosedReasonSink. A node
// reconnect is a platform event, not a caller abandonment; keeping it separate
// avoids inflating the queue abandon rate and CDR queue-attempt result.
func (m *manager) CallClosedWithReason(key telephony.CallKey, reason string) {
	m.callClosed(key, reason)
}

// MarkNodeRestartCalls tells ACD which Calls are being closed by an ESL
// reconnect. FlowActor shutdown can call Handle.Cancel before
// CallClosedWithReason is delivered, so this explicit marker prevents that
// cancellation from being recorded as a caller abandon.
func (m *manager) MarkNodeRestartCalls(calls map[telephony.CallKey]struct{}) {
	if len(calls) == 0 {
		return
	}
	now := time.Now()
	m.mutex.Lock()
	if m.restartCalls == nil {
		m.restartCalls = make(map[telephony.CallKey]time.Time)
	}
	for key := range calls {
		m.restartCalls[key] = now
	}
	for key, at := range m.restartCalls {
		if now.Sub(at) > 5*time.Minute {
			delete(m.restartCalls, key)
		}
	}
	m.mutex.Unlock()
}

func (m *manager) isNodeRestartWaiterLocked(w *waiter) bool {
	if w == nil {
		return false
	}
	_, ok := m.restartCalls[w.req.CallKey]
	return ok
}

func (m *manager) callClosed(key telephony.CallKey, reason string) {
	attemptResult := QueueAttemptAbandoned
	switch reason {
	case "node_reconnect", "fs_restart":
		attemptResult = QueueAttemptNodeRestart
	}
	type canceled struct {
		w        *waiter
		hadAgent bool
	}
	m.mutex.Lock()
	finished := make([]canceled, 0)
	for id, w := range m.waiters {
		if w.req.CallKey != key {
			continue
		}
		w.done = true
		w.canceled = true
		w.attemptResult = attemptResult
		if m.isNodeRestartWaiterLocked(w) {
			w.attemptResult = QueueAttemptNodeRestart
		}
		hadAgent := w.hasAgent
		w.hasAgent = false
		m.removeWaiterLocked(w)
		delete(m.waiters, id)
		finished = append(finished, canceled{w: w, hadAgent: hadAgent})
	}
	delete(m.restartCalls, key)
	keys := make([]queueKey, 0, len(m.queues))
	for qk, qs := range m.queues {
		if len(qs.waiters) > 0 {
			keys = append(keys, qk)
		}
	}
	m.mutex.Unlock()
	for _, item := range finished {
		m.cancelTimer(item.w)
		m.stopWaitingMedia(item.w, true)
		if item.hadAgent {
			// DeviceRegistry.ReleaseCall already ran before CallClosed was
			// delivered; cancel the in-flight originate if it is still there.
			m.connect.CancelCall(item.w.req.CallKey)
		}
		m.finishWaiter(item.w, ErrQueueCanceled)
	}
	// A non-ACD call freeing a device must also wake queues: the registry no
	// longer has a per-agent copy that could notify us.
	for _, qk := range keys {
		m.dispatch(qk)
	}
}

func (m *manager) Close() {
	if m == nil {
		return
	}
	m.stopOnce.Do(func() {
		close(m.stop)
	})
	m.mediaMutex.Lock()
	m.mediaClosed = true
	m.mediaMutex.Unlock()
	m.cancelRun()
	m.mutex.Lock()
	if m.closed {
		m.mutex.Unlock()
		m.waitWorkers()
		return
	}
	m.closed = true
	type closedWaiter struct {
		w        *waiter
		hadAgent bool
	}
	finished := make([]closedWaiter, 0, len(m.waiters))
	for id, w := range m.waiters {
		w.done = true
		w.canceled = true
		w.attemptResult = QueueAttemptCanceled
		hadAgent := w.hasAgent
		w.hasAgent = false
		finished = append(finished, closedWaiter{w: w, hadAgent: hadAgent})
		delete(m.waiters, id)
	}
	m.queues = make(map[queueKey]*queueState)
	m.mutex.Unlock()
	for _, item := range finished {
		m.cancelTimer(item.w)
		m.stopWaitingMedia(item.w, true)
		if item.hadAgent {
			m.connect.CancelCall(item.w.req.CallKey)
		}
		m.finishWaiter(item.w, ErrQueueCanceled)
	}
	m.waitWorkers()
}

func (m *manager) waitWorkers() {
	done := make(chan struct{})
	go func() {
		m.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		m.logger.Warn("acd workers did not stop in time")
	}
}

func (m *manager) dispatch(qk queueKey) {
	m.mutex.Lock()
	if m.closed || m.queues[qk] == nil {
		m.mutex.Unlock()
		return
	}
	if m.dispatching[qk] {
		m.dirty[qk] = true
		m.mutex.Unlock()
		return
	}
	m.dispatching[qk] = true
	m.mutex.Unlock()
	if !m.runAsync(func() { m.dispatchLoop(qk) }) {
		m.mutex.Lock()
		m.dispatching[qk] = false
		m.mutex.Unlock()
	}
}

func (m *manager) dispatchLoop(qk queueKey) {
	for {
		m.mutex.Lock()
		if m.closed {
			m.dispatching[qk] = false
			m.mutex.Unlock()
			return
		}
		m.dirty[qk] = false
		qs := m.queues[qk]
		if qs == nil || qs.def == nil {
			m.dispatching[qk] = false
			m.mutex.Unlock()
			return
		}
		def := qs.def
		if !def.Enabled {
			m.dispatching[qk] = false
			m.mutex.Unlock()
			return
		}
		expired := m.expireWaitersLocked(qk)
		if len(expired) > 0 {
			m.mutex.Unlock()
			for _, item := range expired {
				result := item.err
				if result == nil {
					result = ErrQueueTimeout
				}
				m.cancelTimer(item.w)
				m.stopWaitingMedia(item.w, true)
				if item.hadAgent {
					m.devices.ReleaseOffer(item.w.req.Domain, item.agent.UserID, item.w.req.CallKey, 0, false)
					m.connect.CancelCall(item.w.req.CallKey)
				}
				m.finishWaiter(item.w, result)
			}
			continue
		}
		w, agent, ok := m.pickLocked(qk, def)
		if !ok {
			m.dispatching[qk] = false
			dirty := m.dirty[qk]
			m.mutex.Unlock()
			if dirty {
				m.dispatch(qk)
			}
			return
		}
		timeout := w.ringTimeout
		remaining := time.Until(w.deadline)
		if remaining <= 0 {
			m.devices.ReleaseOffer(w.req.Domain, agent.UserID, w.req.CallKey, 0, false)
			w.hasAgent = false
			w.done = true
			w.attemptResult = QueueAttemptTimeout
			m.removeWaiterLocked(w)
			delete(m.waiters, w.id)
			m.mutex.Unlock()
			m.cancelTimer(w)
			m.stopWaitingMedia(w, true)
			m.finishWaiter(w, ErrQueueTimeout)
			continue
		}
		if remaining < timeout {
			timeout = remaining
		}
		m.mutex.Unlock()

		result, err := m.connect.Connect(m.ctx, telephony.ConnectRequest{
			CallKey:            w.req.CallKey,
			SourceLegID:        w.req.CallerLegID,
			TargetDomain:       w.req.Domain,
			TargetDeviceNumber: agent.DeviceNumber,
			TargetUserID:       agent.UserID,
			Timeout:            timeout,
			LegRole:            "agent",
			PreReserved:        true,
			Vars: map[string]string{
				"cc_queue_attempt_id": w.attemptID,
				"cc_queue_name":       w.req.QueueName,
			},
			PrepareBridge: func(ctx context.Context, _ telephony.ConnectResult) error {
				// Stop MOH/TTS and wait for the media worker before bridging.
				// On bridge failure the error path restarts waiting media.
				return m.prepareBridge(ctx, w)
			},
			OnComplete: func(result telephony.ConnectResult, err error) {
				m.connectDone(w, agent, result, err)
			},
		})
		m.mutex.Lock()
		if err != nil {
			if errors.Is(err, telephony.ErrCallNotFound) || errors.Is(err, telephony.ErrCallNotActive) {
				// The caller disappeared before the agent could be reached.
				// Do not put the agent on retry cooldown and do not requeue a
				// waiter whose call no longer exists.
				m.devices.ReleaseOffer(w.req.Domain, agent.UserID, w.req.CallKey, 0, false)
				w.hasAgent = false
				w.activeConnect = ""
				w.done = true
				w.canceled = true
				w.attemptResult = QueueAttemptAbandoned
				m.removeWaiterLocked(w)
				delete(m.waiters, w.id)
				m.mutex.Unlock()
				m.cancelTimer(w)
				m.stopWaitingMedia(w, true)
				m.finishWaiter(w, ErrQueueCanceled)
				continue
			}
			m.devices.ReleaseOffer(w.req.Domain, agent.UserID, w.req.CallKey, w.retryDelay, true)
			w.hasAgent = false
			w.activeConnect = ""
			w.attempts++
			requeued := !w.canceled && !w.done
			if requeued {
				w.queued = true
				qs := m.queueLocked(qk)
				qs.waiters = append([]*waiter{w}, qs.waiters...)
			}
			m.mutex.Unlock()
			if requeued {
				m.stopWaitingMedia(w, false)
				m.startMedia(w)
				m.scheduleAnnounce(w)
			} else {
				m.stopWaitingMedia(w, true)
			}
			metrics.Counter("acd_connect_failures_total", map[string]string{
				"domain":     qk.Domain,
				"queue_name": qk.Name,
			}).Add(1)
			m.logger.Warn("queue agent originate failed",
				"call_id", w.req.CallKey.ID, "queue_name", qk.Name, "user_id", agent.UserID, "error", err)
			continue
		}
		if w.canceled {
			m.mutex.Unlock()
			m.stopWaitingMedia(w, true)
			m.connect.CancelCall(w.req.CallKey)
			m.devices.ReleaseOffer(w.req.Domain, agent.UserID, w.req.CallKey, 0, false)
			continue
		}
		if w.done {
			// connectDone may have completed before Connect returned. The
			// assignment already belongs to the connected call; do not tear
			// it down here.
			m.mutex.Unlock()
			continue
		}
		w.activeConnect = result.ConnectID
		m.devices.SetConnectID(w.req.Domain, agent.UserID, w.req.CallKey, result.ConnectID)
		m.mutex.Unlock()
		m.logger.Info("queue agent ringing",
			"call_id", w.req.CallKey.ID, "queue_name", qk.Name, "user_id", agent.UserID,
			"connect_id", result.ConnectID)
	}
}

func (m *manager) connectDone(w *waiter, agent agentKey, result telephony.ConnectResult, err error) {
	m.mutex.Lock()
	if m.closed || w == nil || w.done {
		m.mutex.Unlock()
		return
	}
	if err != nil {
		if call, ok := m.calls.Get(w.req.CallKey); ok && call.Snapshot().HasBridgedLeg(result.TargetLegID) {
			err = nil
		}
	}
	if err != nil && !m.waiterCallAlive(w) {
		// The caller hung up while the agent was ringing or bridging. Cancel
		// the waiter without penalizing the agent; the call-level cleanup
		// already released the device binding.
		m.devices.ReleaseOffer(w.req.Domain, agent.UserID, w.req.CallKey, 0, false)
		w.hasAgent = false
		w.activeConnect = ""
		w.done = true
		w.canceled = true
		w.attemptResult = QueueAttemptAbandoned
		m.removeWaiterLocked(w)
		delete(m.waiters, w.id)
		m.mutex.Unlock()
		m.cancelTimer(w)
		m.stopWaitingMedia(w, true)
		m.finishWaiter(w, ErrQueueCanceled)
		return
	}
	if err != nil {
		m.devices.ReleaseOffer(w.req.Domain, agent.UserID, w.req.CallKey, w.retryDelay, true)
		w.hasAgent = false
		w.activeConnect = ""
		w.attempts++
		if w.canceled || w.done {
			m.mutex.Unlock()
			m.stopWaitingMedia(w, true)
			return
		}
		if time.Now().After(w.deadline) {
			w.done = true
			w.attemptResult = QueueAttemptTimeout
			m.removeWaiterLocked(w)
			delete(m.waiters, w.id)
			m.mutex.Unlock()
			m.cancelTimer(w)
			m.stopWaitingMedia(w, true)
			m.finishWaiter(w, ErrQueueTimeout)
			return
		}
		w.queued = true
		qk := queueKey{Domain: w.req.Domain, Name: w.req.QueueName}
		qs := m.queueLocked(qk)
		qs.waiters = append([]*waiter{w}, qs.waiters...)
		m.mutex.Unlock()
		m.stopWaitingMedia(w, false)
		m.startMedia(w)
		m.scheduleAnnounce(w)
		metrics.Counter("acd_connect_failures_total", map[string]string{
			"domain":     w.req.Domain,
			"queue_name": w.req.QueueName,
		}).Add(1)
		m.logger.Warn("queue agent failed",
			"call_id", w.req.CallKey.ID, "queue_name", w.req.QueueName, "user_id", agent.UserID, "error", err)
		m.dispatch(qk)
		return
	}
	m.devices.MarkConnected(w.req.Domain, agent.UserID, w.req.CallKey)
	w.done = true
	w.hasAgent = false
	w.queued = false
	w.attemptResult = QueueAttemptAnswered
	w.answeredLeg = result.TargetLegID
	w.dequeuedAt = time.Now()
	m.removeWaiterLocked(w)
	delete(m.waiters, w.id)
	m.mutex.Unlock()
	m.cancelTimer(w)
	m.stopMedia(w)
	m.logger.Info("queue connected",
		"call_id", w.req.CallKey.ID, "queue_name", w.req.QueueName, "user_id", agent.UserID)
	m.finishWaiter(w, nil)
}

func (m *manager) expireWaitersLocked(qk queueKey) []expiredWaiter {
	qs := m.queues[qk]
	if qs == nil || len(qs.waiters) == 0 {
		return nil
	}
	now := time.Now()
	keep := make([]*waiter, 0, len(qs.waiters))
	expired := make([]expiredWaiter, 0)
	for _, w := range qs.waiters {
		if w == nil || w.done || w.canceled {
			continue
		}
		if !m.waiterCallAlive(w) {
			w.done = true
			w.canceled = true
			w.attemptResult = QueueAttemptAbandoned
			delete(m.waiters, w.id)
			item := expiredWaiter{w: w, agent: w.agent, hadAgent: w.hasAgent, err: ErrQueueCanceled}
			w.hasAgent = false
			expired = append(expired, item)
			continue
		}
		if now.After(w.deadline) {
			w.done = true
			delete(m.waiters, w.id)
			item := expiredWaiter{w: w, agent: w.agent, hadAgent: w.hasAgent}
			w.hasAgent = false
			expired = append(expired, item)
			continue
		}
		keep = append(keep, w)
	}
	qs.waiters = keep
	return expired
}

// waiterCallAlive reports whether the caller leg is still active. A leg that
// has not been observed yet is treated as alive so an event-order race cannot
// cancel a valid call; Connect will return ErrCallNotActive if it is gone.
func (m *manager) waiterCallAlive(w *waiter) bool {
	if m == nil || w == nil {
		return false
	}
	call, ok := m.calls.Get(w.req.CallKey)
	if !ok {
		return false
	}
	info := call.Snapshot()
	if info.State == telephony.StateEnded.String() {
		return false
	}
	for _, leg := range info.Legs {
		if leg.LegID == w.req.CallerLegID {
			return leg.State != string(telephony.LegEnded)
		}
	}
	return true
}

func (m *manager) pickLocked(qk queueKey, def *QueueDefinition) (*waiter, agentKey, bool) {
	qs := m.queueLocked(qk)
	for len(qs.waiters) > 0 {
		w := qs.waiters[0]
		if w == nil || w.done || w.canceled {
			qs.waiters = qs.waiters[1:]
			continue
		}
		agent, ok := m.pickAgentLocked(qs, w, def)
		if !ok {
			return nil, agentKey{}, false
		}
		qs.waiters = qs.waiters[1:]
		w.queued = false
		w.hasAgent = true
		w.agent = agent
		return w, agent, true
	}
	return nil, agentKey{}, false
}

type queueCandidate struct {
	userID  uint64
	penalty int
	last    time.Time
}

func (m *manager) pickAgentLocked(qs *queueState, w *waiter, def *QueueDefinition) (agentKey, bool) {
	candidates := m.queueCandidatesLocked(def, w.req.CallKey.Node)
	if len(candidates) == 0 {
		return agentKey{}, false
	}
	order := make([]int, 0, len(candidates))
	if def.Strategy == StrategyRoundRobin {
		start := qs.cursor % len(candidates)
		for i := range candidates {
			order = append(order, (start+i)%len(candidates))
		}
	} else {
		indices := make([]int, 0, len(candidates))
		for i := range candidates {
			indices = append(indices, i)
		}
		sort.SliceStable(indices, func(i, j int) bool {
			return candidates[indices[i]].last.Before(candidates[indices[j]].last)
		})
		order = indices
	}
	for _, index := range order {
		candidate := candidates[index]
		key := agentKey{Domain: def.Domain, UserID: candidate.userID}
		if !m.devices.AgentAvailable(key.Domain, key.UserID, w.req.CallKey.Node) {
			continue
		}
		info, err := m.devices.TryAcquireForACD(key.Domain, key.UserID, telephony.AcquireRequest{
			QueueName: def.Name,
			CallKey:   w.req.CallKey,
			WrapUp:    def.WrapUp,
		})
		if err != nil {
			continue
		}
		key.DeviceNumber = info.CurrentDeviceNumber
		w.retryDelay = def.RetryDelay
		w.ringTimeout = def.RingTimeout
		w.wrapUp = def.WrapUp
		qs.cursor = (index + 1) % len(candidates)
		return key, true
	}
	return agentKey{}, false
}

// queueCandidatesLocked returns enabled, currently available members in the
// lowest available penalty group. Lower penalty wins; a busy group falls
// through to the next penalty instead of blocking the queue.
func (m *manager) queueCandidatesLocked(def *QueueDefinition, node string) []queueCandidate {
	var (
		candidates  []queueCandidate
		bestPenalty = -1
	)
	for _, member := range def.Members {
		if !member.Enabled || !m.devices.AgentAvailable(def.Domain, member.UserID, node) {
			continue
		}
		if bestPenalty == -1 || member.Penalty < bestPenalty {
			bestPenalty = member.Penalty
		}
		var last time.Time
		if info, ok := m.devices.AgentInfo(def.Domain, member.UserID); ok && info.LastAssignedAt != nil {
			last = *info.LastAssignedAt
		}
		candidates = append(candidates, queueCandidate{
			userID:  member.UserID,
			penalty: member.Penalty,
			last:    last,
		})
	}
	if bestPenalty == -1 {
		return nil
	}
	filtered := candidates[:0]
	for _, candidate := range candidates {
		if candidate.penalty == bestPenalty {
			filtered = append(filtered, candidate)
		}
	}
	return filtered
}

func (m *manager) queueLocked(qk queueKey) *queueState {
	qs := m.queues[qk]
	if qs == nil {
		qs = &queueState{}
		m.queues[qk] = qs
	}
	return qs
}

func (m *manager) removeWaiterLocked(w *waiter) {
	if w == nil {
		return
	}
	qk := queueKey{Domain: w.req.Domain, Name: w.req.QueueName}
	qs := m.queues[qk]
	if qs == nil {
		return
	}
	for i, item := range qs.waiters {
		if item == w {
			qs.waiters = append(qs.waiters[:i], qs.waiters[i+1:]...)
			return
		}
	}
}

func (m *manager) expire(id uint64) {
	m.mutex.Lock()
	w := m.waiters[id]
	if w == nil || w.done || w.canceled {
		m.mutex.Unlock()
		return
	}
	w.done = true
	w.canceled = true
	hadAgent := w.hasAgent
	agent := w.agent
	w.hasAgent = false
	m.removeWaiterLocked(w)
	delete(m.waiters, id)
	m.mutex.Unlock()
	m.cancelTimer(w)
	m.stopWaitingMedia(w, true)
	if hadAgent {
		m.devices.ReleaseOffer(w.req.Domain, agent.UserID, w.req.CallKey, w.retryDelay, true)
		m.connect.CancelCall(w.req.CallKey)
	}
	m.finishWaiter(w, ErrQueueTimeout)
	m.dispatch(queueKey{Domain: w.req.Domain, Name: w.req.QueueName})
}

func (m *manager) cancel(id uint64) {
	m.mutex.Lock()
	w := m.waiters[id]
	if w == nil || w.done {
		m.mutex.Unlock()
		return
	}
	w.done = true
	w.canceled = true
	w.attemptResult = QueueAttemptCanceled
	if m.isNodeRestartWaiterLocked(w) {
		w.attemptResult = QueueAttemptNodeRestart
	}
	delete(m.restartCalls, w.req.CallKey)
	hadAgent := w.hasAgent
	agent := w.agent
	w.hasAgent = false
	m.removeWaiterLocked(w)
	delete(m.waiters, id)
	m.mutex.Unlock()
	m.cancelTimer(w)
	m.stopWaitingMedia(w, true)
	if hadAgent {
		m.devices.ReleaseOffer(w.req.Domain, agent.UserID, w.req.CallKey, w.retryDelay, false)
		m.connect.CancelCall(w.req.CallKey)
	}
	m.finishWaiter(w, ErrQueueCanceled)
	m.dispatch(queueKey{Domain: w.req.Domain, Name: w.req.QueueName})
}

func (m *manager) cancelTimer(w *waiter) {
	if w == nil {
		return
	}
	if w.timer != nil {
		w.timer.Stop()
	}
	m.mutex.Lock()
	if w.announceTimer != nil {
		w.announceTimer.Stop()
		w.announceTimer = nil
	}
	if w.announceFallback != nil {
		w.announceFallback.Stop()
		w.announceFallback = nil
	}
	m.mutex.Unlock()
}

type handle struct {
	manager *manager
	id      uint64
	qk      queueKey
}

func (h *handle) Cancel() {
	if h == nil || h.manager == nil {
		return
	}
	h.manager.cancel(h.id)
}
