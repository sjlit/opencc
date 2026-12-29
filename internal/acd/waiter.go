package acd

import (
	"container/list"
	"errors"
	"sync"
	"time"

	"github.com/sjlit/opencc/internal/metrics"
	tpcontrol "github.com/sjlit/opencc/internal/telephony/control"
	tptypes "github.com/sjlit/opencc/internal/telephony/types"
)

type waiterPhase uint8

const (
	phaseQueued    waiterPhase = iota // in the waiting list
	phaseOffering                     // agent selected, Connect in flight or ringing
	phaseFinishing                    // finished, waiting for the media-stop result before OnDone
	phaseDone
)

type waiter struct {
	id        uint64
	attemptID string
	req       Request
	element   *list.Element // position in queueState.waiters; nil when not queued
	phase     waiterPhase

	seq        uint64 // global arrival order; preserved across offer retries
	priority   bool   // priority callers are ordered before normal callers
	enqueuedAt time.Time
	deadline   time.Time
	dequeuedAt time.Time

	// Snapshotted at enqueue. ringTimeout / retryDelay are refreshed from the
	// queue's latest definition on every acquire.
	maxWait, serviceLevel                      time.Duration
	ringTimeout, retryDelay                    time.Duration
	moh, ttsEngine, ttsVoice, announceTemplate string
	announceInterval                           time.Duration

	expireTimer *time.Timer
	finishTimer *time.Timer // phaseFinishing lost-media-result fallback
	offerSeq    uint64      // current offer sequence, incremented per offer()

	agent       agentKey
	connectID   string
	offeredAt   time.Time
	answeredLeg string
	caller      string
	callee      string
	direction   string
	result      QueueAttemptResult
	doneErr     error
	stats       *QueueStats

	// The fields below are also touched by the prepareBridge goroutine
	// (via mediaPool.stopNow), hence mediaMu. Timers and announcePlaying
	// are actor-owned.
	mediaMu          sync.Mutex
	mohActive        bool
	mediaUsed        bool // a media command was submitted and not yet confirmed stopped
	answered         bool // prepareBridge began stopping media (agent answered); blocks new announcements
	announceTimer    *time.Timer
	announceFallback *time.Timer
	announcePlaying  bool
}

// finish is the only way a waiter ends. result and fault are supplied by the
// caller per end reason, so the same reason always yields the same CDR
// result and the same agent accounting.
func (s *actorState) finish(w *waiter, result QueueAttemptResult, err error, fault offerFault) {
	if w.phase == phaseDone || w.phase == phaseFinishing {
		return
	}
	// Answered skips endOffer: MarkConnected already made ReleaseOffer a
	// no-op and the Connect pending is gone; skipping avoids depending on
	// those two idempotency coincidences.
	if w.phase == phaseOffering && result != QueueAttemptAnswered {
		if !s.offerWasAnswered(w) {
			s.emitOfferEnded(w, string(result), time.Now())
		}
		s.endOffer(w, fault)
	}
	s.detach(w)
	s.stopTimers(w)
	w.result, w.doneErr = result, err
	w.dequeuedAt = time.Now()
	s.record(w)
	s.emit(finishedAttempt(w))
	w.phase = phaseFinishing
	s.finishing[w.id] = w
	// OnDone fires only after the stop-media result returns, so the flow's
	// next node cannot race uuid_break.
	if !s.m.mediaPool.stop(w) {
		s.complete(w)
		return
	}
	w.finishTimer = time.AfterFunc(mediaFinishTimeout, func() {
		s.m.post(message{kind: msgFinishTimeout, id: w.id})
	})
}

func (s *actorState) complete(w *waiter) {
	if w.finishTimer != nil {
		w.finishTimer.Stop()
		w.finishTimer = nil
	}
	delete(s.finishing, w.id)
	w.phase = phaseDone
	if w.req.OnDone != nil {
		onDone, doneErr := w.req.OnDone, w.doneErr
		if s.m.callbacks != nil {
			s.m.callbacks.submit(func() { onDone(doneErr) })
		} else {
			onDone(doneErr)
		}
	}
}

// finishTimeout is the lost-media-result fallback: force-complete a waiter
// still waiting for its stop-media result.
func (s *actorState) finishTimeout(id uint64) {
	if w := s.finishing[id]; w != nil {
		s.complete(w)
	}
}

// endOffer closes an in-flight offer: release the agent per fault attribution
// and cancel a possibly still-ringing agent leg.
func (s *actorState) endOffer(w *waiter, fault offerFault) {
	cooldown, missed := offerPenalty(fault, w)
	s.m.devices.ReleaseOffer(w.req.Domain, w.agent.UserID, w.req.CallKey, cooldown, missed)
	s.m.connect.CancelCall(w.req.CallKey)
}

// detach removes the waiter from the waiting list, the queue's live set, the
// global table and the by-call index, and maintains the waiting counters.
func (s *actorState) detach(w *waiter) {
	qs := s.queues[queueKey{Domain: w.req.Domain, Name: w.req.QueueName}]
	if qs != nil {
		if w.element != nil {
			qs.waiters.Remove(w.element)
			w.element = nil
			s.m.notifyWaitingChanged(w.req.Domain)
		}
		delete(qs.live, w.id)
		s.setWaiting(qs, qs.waiters.Len())
	}
	delete(s.waiters, w.id)
	if set := s.byCall[w.req.CallKey]; set != nil {
		delete(set, w.id)
		if len(set) == 0 {
			delete(s.byCall, w.req.CallKey)
		}
	}
	s.domainWait[w.req.Domain]--
}

func (s *actorState) setWaiting(qs *queueState, n int) {
	if qs.gauge != nil {
		qs.gauge.Store(int64(n))
	}
}

func (s *actorState) stopTimers(w *waiter) {
	if w.expireTimer != nil {
		w.expireTimer.Stop()
		w.expireTimer = nil
	}
	if w.announceTimer != nil {
		w.announceTimer.Stop()
		w.announceTimer = nil
	}
	if w.announceFallback != nil {
		w.announceFallback.Stop()
		w.announceFallback = nil
	}
}

// record updates queue counters and metrics. It is the only place that
// writes QueueStats for finished waiters (overflow is counted at enqueue).
func (s *actorState) record(w *waiter) {
	if w == nil {
		return
	}
	wait := w.dequeuedAt.Sub(w.enqueuedAt)
	if wait < 0 {
		wait = 0
	}
	metrics.ObserveDuration("acd_wait_seconds", map[string]string{
		"domain":     w.req.Domain,
		"queue_name": w.req.QueueName,
		"result":     string(w.result),
	}, wait)
	if w.stats == nil {
		return
	}
	labels := map[string]string{"domain": w.req.Domain, "queue_name": w.req.QueueName}
	metric := ""
	switch w.result {
	case QueueAttemptAnswered:
		w.stats.Answered++
		metric = "acd_answered_total"
	case QueueAttemptTimeout:
		w.stats.Timeout++
		metric = "acd_timeout_total"
	case QueueAttemptNodeRestart:
		w.stats.NodeRestart++
		metric = "acd_node_restart_total"
	case QueueAttemptAbandoned:
		w.stats.Abandoned++
		metric = "acd_abandoned_total"
	case QueueAttemptCanceled:
		w.stats.Canceled++
		metric = "acd_canceled_total"
	case QueueAttemptUnavailable:
		w.stats.Unavailable++
		metric = "acd_unavailable_total"
	}
	if metric != "" {
		metrics.Counter(metric, labels).Add(1)
	}
}

func startedAttempt(w *waiter) QueueAttempt {
	return QueueAttempt{
		ID:            w.attemptID,
		Domain:        w.req.Domain,
		Node:          w.req.CallKey.Node,
		CallID:        w.req.CallKey.ID,
		QueueName:     w.req.QueueName,
		CallStartedAt: w.req.CallStartedAt,
		EnqueuedAt:    w.enqueuedAt,
		MaxWait:       w.maxWait,
		ServiceLevel:  w.serviceLevel,
		Result:        QueueAttemptInProgress,
	}
}

func finishedAttempt(w *waiter) QueueAttempt {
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
		CallStartedAt: w.req.CallStartedAt,
		EnqueuedAt:    w.enqueuedAt,
		DequeuedAt:    w.dequeuedAt,
		Wait:          wait,
		MaxWait:       w.maxWait,
		ServiceLevel:  w.serviceLevel,
		Result:        w.result,
		AnsweredLegID: w.answeredLeg,
		Finished:      true,
	}
	if w.result == QueueAttemptAnswered {
		attempt.UserID = w.agent.UserID
		attempt.DeviceNumber = w.agent.DeviceNumber
	}
	return attempt
}

// callerHungUp finishes every waiter of the hung-up caller leg as abandoned.
// Waiting for CallClosed would delay abandonment by the Call actor's close
// grace and let the dispatcher offer dead callers to agents.
func (s *actorState) callerHungUp(key tptypes.CallKey, leg string) {
	var matched []*waiter
	for _, w := range s.byCall[key] {
		if w.req.CallerLegID == leg {
			matched = append(matched, w)
		}
	}
	for _, w := range matched {
		s.finish(w, QueueAttemptAbandoned, ErrQueueCanceled, faultCaller)
	}
	s.dispatchAll()
}

func (s *actorState) cancel(id uint64, reason CancelReason) {
	w := s.waiters[id]
	if w == nil {
		return
	}
	switch {
	case s.isNodeRestart(w):
		delete(s.restartCalls, w.req.CallKey)
		s.finish(w, QueueAttemptNodeRestart, ErrQueueCanceled, faultPlatform)
	case reason == CancelCallerHangup:
		s.finish(w, QueueAttemptAbandoned, ErrQueueCanceled, faultCaller)
	default:
		s.finish(w, QueueAttemptCanceled, ErrQueueCanceled, faultPlatform)
	}
	s.dispatchAll()
}

func (s *actorState) callClosed(key tptypes.CallKey, reason string) {
	_, marked := s.restartCalls[key]
	delete(s.restartCalls, key)
	var matched []*waiter
	for _, w := range s.byCall[key] {
		matched = append(matched, w)
	}
	for _, w := range matched {
		if marked || reason == "node_reconnect" {
			s.finish(w, QueueAttemptNodeRestart, ErrQueueCanceled, faultPlatform)
			continue
		}
		s.finish(w, QueueAttemptAbandoned, ErrQueueCanceled, faultCaller)
	}
	// A non-ACD call freeing a device must also wake queues.
	s.dispatchAll()
}

func (s *actorState) expire(id uint64) {
	w := s.waiters[id]
	if w == nil {
		return
	}
	// Expiry interrupting a ringing offer is not the agent's fault, but a
	// retry-delay cooldown still applies so the just-torn-down leg is not
	// immediately re-rung for the next caller.
	s.finish(w, QueueAttemptTimeout, ErrQueueTimeout, faultTimeout)
	s.dispatchAll()
}

// offerFault says why an offer ended; it decides missed/cooldown accounting.
type offerFault uint8

const (
	faultNone     offerFault = iota
	faultAgent               // no answer, busy, rejected
	faultCaller              // caller left
	faultTimeout             // wait expiry interrupted ringing
	faultPlatform            // opencc / ESL / bridge failure
)

// classifyConnectFailure attributes one Connect failure.
func classifyConnectFailure(err error) offerFault {
	switch {
	case errors.Is(err, tptypes.ErrCallNotFound), errors.Is(err, tptypes.ErrCallNotActive):
		return faultCaller
	case errors.Is(err, tpcontrol.ErrConnectTargetNoAnswer),
		errors.Is(err, tpcontrol.ErrConnectTargetBusy),
		errors.Is(err, tpcontrol.ErrConnectTimeout):
		return faultAgent
	default:
		return faultPlatform
	}
}

func offerPenalty(fault offerFault, w *waiter) (cooldown time.Duration, missed bool) {
	switch fault {
	case faultAgent:
		return w.retryDelay, true
	case faultCaller:
		return 0, false
	default: // timeout / flow end / platform: not the agent's miss, still cool down
		return w.retryDelay, false
	}
}

func faultLabel(fault offerFault) string {
	switch fault {
	case faultAgent:
		return "agent"
	case faultCaller:
		return "caller"
	default:
		return "platform"
	}
}

// The two offer messages arrive from different goroutines (the offer worker
// after Connect returns, and ConnectManager's notify goroutine), so their
// order is not guaranteed. seq identifies the offer attempt: a stale result
// arriving while a newer offer for the same waiter is in flight is ignored;
// a stale result for an already-finished waiter tears down the (possibly
// already-originated) agent leg via the result's own agent identity.

// offerSubmitted handles Connect having returned (originate accepted or not).
func (s *actorState) offerSubmitted(id uint64, seq uint64, result tpcontrol.ConnectResult, err error) {
	defer s.dispatchAll()
	w := s.waiters[id]
	if w == nil || w.phase != phaseOffering {
		// Waiter already finished but Connect was submitted: tear the
		// possibly-originated agent leg down using the result's agent.
		if err == nil {
			key := tptypes.CallKey{Node: result.Node, ID: result.CallID}
			s.m.connect.CancelCall(key)
			s.m.devices.ReleaseOffer(result.Domain, result.UserID, key, 0, false)
		}
		return
	}
	if seq != w.offerSeq {
		return // stale attempt result; a newer offer is in flight
	}
	if err != nil {
		if errors.Is(err, tptypes.ErrCallNotFound) || errors.Is(err, tptypes.ErrCallNotActive) {
			s.finish(w, QueueAttemptAbandoned, ErrQueueCanceled, faultCaller)
			return
		}
		s.requeue(w, classifyConnectFailure(err), err)
		return
	}
	w.connectID = result.ConnectID
	s.m.devices.SetConnectID(w.req.Domain, w.agent.UserID, w.req.CallKey, result.ConnectID)
	s.m.logger.Info("queue agent ringing",
		"call_id", w.req.CallKey.ID, "domain", w.req.Domain, "queue_attempt_id", w.attemptID,
		"queue_name", w.req.QueueName, "user_id", w.agent.UserID, "connect_id", result.ConnectID)
}

// offerDone handles the Connect completion callback.
func (s *actorState) offerDone(id uint64, seq uint64, result tpcontrol.ConnectResult, err error) {
	defer s.dispatchAll()
	w := s.waiters[id]
	if w == nil || w.phase != phaseOffering {
		// Waiter already finished; tear down a possibly-established leg.
		if err == nil {
			key := tptypes.CallKey{Node: result.Node, ID: result.CallID}
			s.m.connect.CancelCall(key)
			s.m.devices.ReleaseOffer(result.Domain, result.UserID, key, 0, false)
		}
		return
	}
	if seq != w.offerSeq {
		return // stale attempt result; a newer offer is in flight
	}
	if err != nil {
		if call, ok := s.m.calls.Get(w.req.CallKey); ok && call.Snapshot().HasBridgedLeg(result.TargetLegID) {
			err = nil // the bridge actually exists
		}
	}
	if err == nil {
		s.m.devices.MarkConnected(w.req.Domain, w.agent.UserID, w.req.CallKey) // idempotent backstop
		w.answeredLeg = result.TargetLegID
		s.m.logger.Info("queue connected",
			"call_id", w.req.CallKey.ID, "queue_attempt_id", w.attemptID, "queue_name", w.req.QueueName,
			"user_id", w.agent.UserID, "connect_id", result.ConnectID)
		s.finish(w, QueueAttemptAnswered, nil, faultNone)
		return
	}
	if !s.callerAlive(w) {
		s.finish(w, QueueAttemptAbandoned, ErrQueueCanceled, faultCaller)
		return
	}
	s.requeue(w, classifyConnectFailure(err), err)
}

// offerWasAnswered reports whether an agent already answered the in-flight
// offer. Answered calls are finalized by the call lifecycle event sink; ACD
// only emits the unanswered hangup itself.
func (s *actorState) offerWasAnswered(w *waiter) bool {
	if w == nil {
		return false
	}
	w.mediaMu.Lock()
	answered := w.answered
	w.mediaMu.Unlock()
	if answered {
		return true
	}
	if s.m.calls == nil {
		return false
	}
	call, ok := s.m.calls.Get(w.req.CallKey)
	if !ok {
		return false
	}
	for _, leg := range call.Snapshot().Legs {
		if leg.UserID == w.agent.UserID && leg.AnsweredAt != nil {
			return true
		}
	}
	return false
}

func (s *actorState) emitOfferEnded(w *waiter, reason string, now time.Time) {
	if w == nil || w.agent.UserID == 0 {
		return
	}
	assignedAt := w.offeredAt
	if assignedAt.IsZero() {
		assignedAt = now
	}
	s.m.emitEnded(EndedCall{
		Domain:         w.req.Domain,
		QueueName:      w.req.QueueName,
		QueueAttemptID: w.attemptID,
		CallID:         w.req.CallKey.ID,
		Node:           w.req.CallKey.Node,
		UserID:         w.agent.UserID,
		DeviceNumber:   w.agent.DeviceNumber,
		Caller:         w.caller,
		Callee:         w.callee,
		Direction:      w.direction,
		AssignedAt:     assignedAt,
		HangupAt:       now,
		EndReason:      reason,
	})
}

// requeue puts a failed-offer caller back at the head of the queue (keeping
// its place), restarts waiting media, and continues dispatch. The Connect
// operation already ended, so only the agent offer is released — no
// CancelCall. dispatchAll is left to the caller's defer.
func (s *actorState) requeue(w *waiter, fault offerFault, cause error) {
	now := time.Now()
	qk := queueKey{Domain: w.req.Domain, Name: w.req.QueueName}
	qs := s.queues[qk]
	if qs == nil {
		s.finish(w, QueueAttemptUnavailable, ErrQueueUnavailable, fault)
		return
	}
	cooldown, missed := offerPenalty(fault, w)
	if w.phase == phaseOffering && !s.offerWasAnswered(w) {
		s.emitOfferEnded(w, faultLabel(fault), now)
	}
	userID := w.agent.UserID
	s.m.devices.ReleaseOffer(w.req.Domain, userID, w.req.CallKey, cooldown, missed)
	w.phase, w.agent, w.connectID, w.offeredAt = phaseQueued, agentKey{}, "", time.Time{}
	// A failed bridge attempt may have set answered via prepareBridge;
	// the requeued waiter is waiting again, so announcements resume.
	w.mediaMu.Lock()
	w.answered = false
	w.mediaMu.Unlock()
	s.insertOrdered(w, qs)
	s.setWaiting(qs, qs.waiters.Len())
	s.m.notifyWaitingChanged(w.req.Domain)
	if time.Now().After(w.deadline) {
		s.finish(w, QueueAttemptTimeout, ErrQueueTimeout, faultNone)
		return
	}
	metrics.Counter("acd_connect_failures_total", map[string]string{
		"domain": qk.Domain, "queue_name": qk.Name, "reason": faultLabel(fault),
	}).Add(1)
	s.m.logger.Warn("queue agent connect failed",
		"call_id", w.req.CallKey.ID, "domain", w.req.Domain, "queue_attempt_id", w.attemptID, "queue_name", qk.Name,
		"user_id", userID, "reason", faultLabel(fault), "error", cause)
	s.m.mediaPool.startMOH(w, 0)
	s.scheduleAnnounce(w)
}

// callerAlive reports whether the caller leg still exists and has not ended.
// A leg not yet observed is treated as alive so an event-order race cannot
// cancel a valid call.
func (s *actorState) callerAlive(w *waiter) bool {
	if w == nil {
		return false
	}
	call, ok := s.m.calls.Get(w.req.CallKey)
	if !ok {
		return false
	}
	info := call.Snapshot()
	if info.State == tptypes.StateEnded.String() {
		return false
	}
	for _, leg := range info.Legs {
		if leg.LegID == w.req.CallerLegID {
			return leg.State != string(tptypes.LegEnded)
		}
	}
	return true
}
