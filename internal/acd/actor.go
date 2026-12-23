package acd

import (
	"container/list"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/sjlit/opencc/internal/metrics"
	"github.com/sjlit/opencc/internal/telephony"
)

// mailbox is the actor's unbounded mailbox. post never blocks and never
// drops: callers include the global call event loop, which must not wait,
// and call-end signals, which must not be lost. Memory is bounded by the
// number of in-flight signals, each freed once handled.
type mailbox struct {
	mu     sync.Mutex
	queue  []message
	signal chan struct{} // capacity 1
	closed bool
}

func newMailbox() *mailbox {
	return &mailbox{signal: make(chan struct{}, 1)}
}

func (b *mailbox) post(msg message) bool {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return false
	}
	b.queue = append(b.queue, msg)
	b.mu.Unlock()
	select {
	case b.signal <- struct{}{}:
	default:
	}
	return true
}

func (b *mailbox) pop() (message, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.queue) == 0 {
		return message{}, false
	}
	msg := b.queue[0]
	b.queue[0] = message{}
	b.queue = b.queue[1:]
	if len(b.queue) == 0 {
		b.queue = nil
	}
	return msg, true
}

func (b *mailbox) close() {
	b.mu.Lock()
	b.closed = true
	b.mu.Unlock()
}

func (b *mailbox) depth() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return int64(len(b.queue))
}

type msgKind uint8

const (
	msgEnqueue msgKind = iota + 1
	msgCancel
	msgCallerHungUp
	msgCallClosed
	msgMarkRestart
	msgOfferSubmitted // Connect submitted (offer worker -> actor)
	msgOfferDone      // Connect completed (OnComplete -> actor)
	msgExpire
	msgMediaResult
	msgMediaRetry
	msgAnnounce
	msgAnnounceDone
	msgAnnounceStopped
	msgApplyQueue
	msgRemoveQueue
	msgReloadAll
	msgQueueState
	msgWaitingCalls
	msgFinishTimeout
	msgClose
)

type message struct {
	kind    msgKind
	id      uint64 // waiter id
	qk      queueKey
	key     telephony.CallKey
	leg     string
	reason  CancelReason
	end     string // Call end reason
	err     error
	result  telephony.ConnectResult
	req     *Request
	def     *QueueDefinition
	defs    []QueueDefinition
	keys    map[telephony.CallKey]struct{}
	media   mediaCommandKind
	attempt int
	seq     uint64 // offer attempt sequence (msgOfferSubmitted / msgOfferDone)
	gen     uint64 // ReloadAll snapshot generation
	reply   chan reply
}

type reply struct {
	err     error
	state   QueueState
	def     *QueueDefinition
	waiting []WaitingCall
}

// actorState is owned exclusively by the run goroutine: no locks needed.
type actorState struct {
	m            *manager
	queues       map[queueKey]*queueState
	waiters      map[uint64]*waiter
	byCall       map[telephony.CallKey]map[uint64]*waiter
	finishing    map[uint64]*waiter // finished, waiting for the media-stop result before OnDone
	restartCalls map[telephony.CallKey]time.Time
	domainWait   map[string]int // live waiters (queued + offering) per domain
	reloadGen    uint64         // last applied ReloadAll generation (0 = none yet)
	nextWaitSeq  uint64         // global arrival sequence for queued callers
	lastSweep    time.Time
	closed       bool
}

type queueState struct {
	waiters  list.List // only phaseQueued waiters, FIFO
	live     map[uint64]*waiter
	def      *QueueDefinition
	members  []QueueMember // enabled members of def, stable (penalty, user_id) order
	rrCursor int           // round-robin cursor: index into members
	stats    QueueStats
	gauge    *atomic.Int64 // acd_waiting
}

func newActorState(m *manager) *actorState {
	return &actorState{
		m:            m,
		queues:       make(map[queueKey]*queueState),
		waiters:      make(map[uint64]*waiter),
		byCall:       make(map[telephony.CallKey]map[uint64]*waiter),
		finishing:    make(map[uint64]*waiter),
		restartCalls: make(map[telephony.CallKey]time.Time),
		domainWait:   make(map[string]int),
	}
}

func (s *actorState) queue(qk queueKey) *queueState {
	qs := s.queues[qk]
	if qs == nil {
		qs = &queueState{
			live: make(map[uint64]*waiter),
			gauge: metrics.Gauge("acd_waiting", map[string]string{
				"domain": qk.Domain, "queue_name": qk.Name,
			}),
		}
		s.queues[qk] = qs
	}
	return qs
}

func (s *actorState) run() {
	defer close(s.m.done)
	dispatchTick := time.NewTicker(dispatchInterval)
	reloadTick := time.NewTicker(queueReloadRetryInterval)
	defer dispatchTick.Stop()
	defer reloadTick.Stop()
	for {
		// Tick checks sit between messages so ticks cannot starve while the
		// mailbox stays non-empty: a pending tick is handled before the
		// next message, i.e. at most one message of delay.
		select {
		case <-dispatchTick.C:
			s.onTick(time.Now())
			continue
		case <-reloadTick.C:
			go s.m.retryDirtyQueues() // database reads stay off the actor
			continue
		default:
		}
		if msg, ok := s.m.box.pop(); ok {
			s.handle(msg)
			if s.closed {
				return
			}
			continue
		}
		select {
		case <-s.m.ctx.Done():
			s.shutdown()
			return
		case <-dispatchTick.C:
			s.onTick(time.Now())
		case <-reloadTick.C:
			go s.m.retryDirtyQueues()
		case <-s.m.box.signal:
		}
	}
}

func (s *actorState) handle(msg message) {
	switch msg.kind {
	case msgEnqueue:
		s.replyTo(msg, s.enqueue(msg))
	case msgQueueState:
		s.replyTo(msg, s.state(msg.qk))
	case msgWaitingCalls:
		s.replyTo(msg, reply{waiting: s.waitingCalls(msg.qk.Domain)})
	case msgApplyQueue:
		s.applyQueue(msg.def)
		s.replyTo(msg, reply{})
	case msgRemoveQueue:
		s.removeQueue(msg.qk)
		s.replyTo(msg, reply{})
	case msgReloadAll:
		s.reloadAll(msg.defs, msg.gen)
		s.replyTo(msg, reply{})
	case msgCancel:
		s.cancel(msg.id, msg.reason)
	case msgCallerHungUp:
		s.callerHungUp(msg.key, msg.leg)
	case msgCallClosed:
		s.callClosed(msg.key, msg.end)
	case msgMarkRestart:
		s.markRestart(msg.keys)
	case msgOfferSubmitted:
		s.offerSubmitted(msg.id, msg.seq, msg.result, msg.err)
	case msgOfferDone:
		s.offerDone(msg.id, msg.seq, msg.result, msg.err)
	case msgExpire:
		s.expire(msg.id)
	case msgFinishTimeout:
		s.finishTimeout(msg.id)
	case msgMediaResult, msgMediaRetry:
		s.onMedia(msg)
	case msgAnnounce, msgAnnounceDone, msgAnnounceStopped:
		s.onAnnounce(msg)
	case msgClose:
		s.shutdown()
	}
}

func (s *actorState) replyTo(msg message, r reply) {
	if msg.reply != nil {
		msg.reply <- r
	}
}

func (s *actorState) emit(attempt QueueAttempt) {
	s.m.emitQueueAttempt(attempt)
}

func (s *actorState) enqueue(msg message) reply {
	if s.closed {
		return reply{err: ErrQueueUnavailable}
	}
	qs := s.queues[msg.qk]
	if qs == nil || qs.def == nil {
		return reply{err: ErrQueueNotFound}
	}
	def, req := qs.def, msg.req
	if !def.Enabled {
		return reply{err: ErrQueueUnavailable}
	}
	maxWait := def.MaxWait
	if req.MaxWait > 0 {
		maxWait = req.MaxWait
	}
	maxWait = min(maxWait, MaxQueueWait)
	limit := effectiveMaxWaitingCalls(def)
	domainFull := s.m.maxWaitingCallsPerDomain > 0 &&
		s.domainWait[req.Domain] >= s.m.maxWaitingCallsPerDomain
	if (limit > 0 && qs.waiters.Len() >= limit) || domainFull {
		qs.stats.Overflow++
		reason := "queue_full"
		if domainFull {
			reason = "domain_full"
		}
		metrics.Counter("acd_overflow_total", map[string]string{
			"domain": req.Domain, "queue_name": req.QueueName, "reason": reason,
		}).Add(1)
		s.emit(overflowAttempt(req, maxWait, def.ServiceLevelTarget))
		return reply{err: ErrQueueFull}
	}
	now := time.Now()
	s.nextWaitSeq++
	w := &waiter{
		id: msg.id, seq: s.nextWaitSeq, attemptID: uuid.NewString(), req: *req, phase: phaseQueued,
		enqueuedAt: now, deadline: now.Add(maxWait),
		maxWait: maxWait, serviceLevel: def.ServiceLevelTarget,
		moh: queueMediaSound(def.MOH), ttsEngine: def.TTSEngine, ttsVoice: def.TTSVoice,
		announceTemplate: def.AnnounceTemplate, announceInterval: def.AnnounceInterval,
		caller: req.Caller, callee: req.Callee, direction: req.Direction,
		stats: &qs.stats,
	}
	s.attach(w, qs)
	s.m.notifyWaitingChanged(req.Domain)
	qs.stats.Enqueued++
	id := w.id
	w.expireTimer = time.AfterFunc(maxWait, func() { s.m.post(message{kind: msgExpire, id: id}) })
	s.emit(startedAttempt(w))
	s.m.mediaPool.startMOH(w, 0)
	s.scheduleAnnounce(w)
	metrics.Counter("acd_enqueued_total", map[string]string{
		"domain": req.Domain, "queue_name": req.QueueName,
	}).Add(1)
	s.m.logger.Info("queue enqueued",
		"call_id", req.CallKey.ID, "queue_attempt_id", w.attemptID,
		"queue_name", req.QueueName, "members", len(def.Members), "strategy", def.Strategy,
		"max_wait", maxWait)
	s.dispatchAll()
	return reply{}
}

// insertOrdered puts w into the waiting list according to its arrival
// sequence. Retries keep the original sequence, so they cannot jump ahead of
// callers that have already waited longer.
func (s *actorState) insertOrdered(w *waiter, qs *queueState) {
	for e := qs.waiters.Front(); e != nil; e = e.Next() {
		other := e.Value.(*waiter)
		if other.seq > w.seq {
			w.element = qs.waiters.InsertBefore(w, e)
			return
		}
	}
	w.element = qs.waiters.PushBack(w)
}

// attach registers a waiter in every actor index. detach is its inverse.
func (s *actorState) attach(w *waiter, qs *queueState) {
	if w.element == nil {
		s.insertOrdered(w, qs)
	}
	s.waiters[w.id] = w
	qs.live[w.id] = w
	set := s.byCall[w.req.CallKey]
	if set == nil {
		set = make(map[uint64]*waiter)
		s.byCall[w.req.CallKey] = set
	}
	set[w.id] = w
	s.domainWait[w.req.Domain]++
	s.setWaiting(qs, qs.waiters.Len())
}

func overflowAttempt(req *Request, maxWait, serviceLevel time.Duration) QueueAttempt {
	now := time.Now()
	return QueueAttempt{
		ID:           uuid.NewString(),
		Domain:       req.Domain,
		Node:         req.CallKey.Node,
		CallID:       req.CallKey.ID,
		QueueName:    req.QueueName,
		EnqueuedAt:   now,
		DequeuedAt:   now,
		MaxWait:      maxWait,
		ServiceLevel: serviceLevel,
		Result:       QueueAttemptOverflow,
		Finished:     true,
	}
}

func (s *actorState) state(qk queueKey) reply {
	qs := s.queues[qk]
	if qs == nil || qs.def == nil {
		return reply{err: ErrQueueNotFound}
	}
	def := qs.def
	state := QueueState{
		Domain:          def.Domain,
		Name:            def.Name,
		Enabled:         def.Enabled,
		Strategy:        def.Strategy,
		MaxWaitingCalls: effectiveMaxWaitingCalls(def),
		WaitingCalls:    qs.waiters.Len(),
		Stats:           qs.stats,
	}
	now := time.Now()
	var longest time.Duration
	for e := qs.waiters.Front(); e != nil; e = e.Next() {
		if w, ok := e.Value.(*waiter); ok && w != nil {
			if wait := now.Sub(w.enqueuedAt); wait > longest {
				longest = wait
			}
		}
	}
	if longest > 0 {
		state.LongestWaitSeconds = int64(longest / time.Second)
	}
	return reply{state: state, def: def}
}

// waitingCalls returns queued waiters of one domain ordered by queue name and
// arrival sequence. Waiters in the offering phase are excluded.
func (s *actorState) waitingCalls(domain string) []WaitingCall {
	queues := make([]*queueState, 0, len(s.queues))
	for qk, qs := range s.queues {
		if qk.Domain != domain || qs == nil || qs.def == nil {
			continue
		}
		queues = append(queues, qs)
	}
	sort.Slice(queues, func(i, j int) bool {
		return queues[i].def.Name < queues[j].def.Name
	})
	result := make([]WaitingCall, 0)
	for _, qs := range queues {
		for e := qs.waiters.Front(); e != nil; e = e.Next() {
			w, ok := e.Value.(*waiter)
			if !ok || w == nil || w.phase != phaseQueued {
				continue
			}
			result = append(result, WaitingCall{
				CallID:         w.req.CallKey.ID,
				Node:           w.req.CallKey.Node,
				QueueAttemptID: w.attemptID,
				QueueName:      w.req.QueueName,
				Caller:         w.caller,
				Callee:         w.callee,
				Direction:      w.direction,
				EnqueuedAt:     w.enqueuedAt,
				MaxWait:        w.maxWait,
				Sequence:       w.seq,
			})
		}
	}
	return result
}

// applyQueue applies one definition. A late older revision is ignored so it
// cannot overwrite a newer reload.
func (s *actorState) applyQueue(def *QueueDefinition) {
	qk := queueKey{Domain: def.Domain, Name: def.Name}
	qs := s.queue(qk)
	if qs.def != nil && qs.def.Revision > def.Revision {
		return
	}
	qs.def, qs.members = def, enabledMembersOf(def)
	if !def.Enabled {
		s.releaseQueue(qs, QueueAttemptUnavailable, ErrQueueUnavailable, faultPlatform)
		return
	}
	s.dispatchAll()
}

func (s *actorState) removeQueue(qk queueKey) {
	qs := s.queues[qk]
	if qs == nil {
		return
	}
	s.releaseQueue(qs, QueueAttemptUnavailable, ErrQueueUnavailable, faultPlatform)
	metrics.RemoveGauge("acd_waiting", map[string]string{"domain": qk.Domain, "queue_name": qk.Name})
	delete(s.queues, qk)
}

// reloadAll treats defs as the database's complete view: apply each, then
// remove queues absent from it. A generation not greater than the applied
// one is ignored entirely (gen 0 = caller supplied none, always applies),
// so a stale snapshot cannot resurrect deleted queues and duplicate pushes
// are idempotent.
func (s *actorState) reloadAll(defs []QueueDefinition, gen uint64) {
	if gen != 0 && gen <= s.reloadGen {
		return
	}
	s.reloadGen = gen
	keep := make(map[queueKey]struct{}, len(defs))
	for i := range defs {
		qk := queueKey{Domain: defs[i].Domain, Name: defs[i].Name}
		keep[qk] = struct{}{}
		s.applyQueue(&defs[i])
	}
	for qk := range s.queues {
		if _, ok := keep[qk]; !ok {
			s.removeQueue(qk)
		}
	}
}

func (s *actorState) releaseQueue(qs *queueState, result QueueAttemptResult, err error, fault offerFault) {
	for _, w := range qs.live {
		s.finish(w, result, err, fault)
	}
}

func enabledMembersOf(def *QueueDefinition) []QueueMember {
	if def == nil {
		return nil
	}
	members := make([]QueueMember, 0, len(def.Members))
	for _, member := range def.Members {
		if member.Enabled {
			members = append(members, member)
		}
	}
	return members
}

func (s *actorState) markRestart(calls map[telephony.CallKey]struct{}) {
	now := time.Now()
	for key := range calls {
		s.restartCalls[key] = now
	}
	for key, at := range s.restartCalls {
		if now.Sub(at) > 5*time.Minute {
			delete(s.restartCalls, key)
		}
	}
}

func (s *actorState) isNodeRestart(w *waiter) bool {
	_, ok := s.restartCalls[w.req.CallKey]
	return ok
}

// shutdown finishes every live waiter and gives in-flight media stops a
// bounded chance to report back before force-completing the rest.
func (s *actorState) shutdown() {
	if s.closed {
		return
	}
	s.closed = true
	for _, w := range s.waiters {
		s.finish(w, QueueAttemptCanceled, ErrQueueCanceled, faultPlatform)
	}
	deadline := time.Now().Add(stopWaitLimit)
	for len(s.finishing) > 0 && time.Now().Before(deadline) {
		msg, ok := s.m.box.pop()
		if !ok {
			time.Sleep(10 * time.Millisecond)
			continue
		}
		s.handle(msg)
	}
	for _, w := range s.finishing {
		s.complete(w)
	}
	s.m.mediaPool.close()
	s.m.offers.close()
}

// effectiveMaxWaitingCalls resolves the queue's waiting-call limit. A
// positive value is explicit; 0 derives two waiting slots per enabled member
// (clamped to [20,1000]); -1 disables the per-queue limit.
func effectiveMaxWaitingCalls(def *QueueDefinition) int {
	if def == nil {
		return 0
	}
	if def.MaxWaitingCalls != 0 {
		return def.MaxWaitingCalls
	}
	enabled := 0
	for _, member := range def.Members {
		if member.Enabled {
			enabled++
		}
	}
	limit := enabled * autoMaxWaitingPerAgent
	if limit < minAutoMaxWaiting {
		return minAutoMaxWaiting
	}
	if limit > maxAutoMaxWaiting {
		return maxAutoMaxWaiting
	}
	return limit
}
