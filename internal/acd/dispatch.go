package acd

import (
	"context"
	"math/rand/v2"
	"sort"
	"sync"
	"time"

	"github.com/google/uuid"
	tpcontrol "github.com/sjlit/opencc/internal/telephony/control"
	tpregistry "github.com/sjlit/opencc/internal/telephony/registry"
	tptypes "github.com/sjlit/opencc/internal/telephony/types"
)

// workerPool is a fixed-size work pool. reserve() takes a slot without
// blocking; submit() hands fn to a worker, which returns the slot when fn
// ends. The queue is buffered with the worker count and the actor only
// submits after a successful reserve, so submit never blocks the actor:
// at most `workers` functions are ever in flight (running + queued).
type workerPool struct {
	slots     chan struct{}
	queue     chan func()
	wg        sync.WaitGroup
	closeOnce sync.Once
}

func newWorkerPool(n int) *workerPool {
	if n <= 0 {
		n = 1
	}
	p := &workerPool{
		slots: make(chan struct{}, n),
		queue: make(chan func(), n),
	}
	for i := 0; i < n; i++ {
		p.wg.Add(1)
		go func() {
			defer p.wg.Done()
			for fn := range p.queue {
				fn()
				<-p.slots
			}
		}()
	}
	return p
}

func (p *workerPool) reserve() bool {
	select {
	case p.slots <- struct{}{}:
		return true
	default:
		return false
	}
}

func (p *workerPool) release() {
	select {
	case <-p.slots:
	default:
	}
}

// submit queues fn for a worker. A submit racing pool close drops the work
// and returns the slot instead of panicking on a closed channel.
func (p *workerPool) submit(fn func()) {
	defer func() {
		if recover() != nil {
			p.release()
		}
	}()
	p.queue <- fn
}

// close stops accepting work; queued functions drain through the workers
// (their Connect calls fail fast once the manager context is cancelled).
func (p *workerPool) close() {
	p.closeOnce.Do(func() { close(p.queue) })
}

type dispatchOutcome uint8

const (
	dispatchIdle dispatchOutcome = iota
	dispatchProgress
	dispatchNoAgent
	dispatchPoolFull
)

// dispatchOne tries to offer an agent to the head of one queue. It never
// blocks: offer submission runs in the offer pool.
func (s *actorState) dispatchOne(qk queueKey) dispatchOutcome {
	if s.closed {
		return dispatchIdle
	}
	qs := s.queues[qk]
	if qs == nil || qs.def == nil || !qs.def.Enabled {
		return dispatchIdle
	}
	front := qs.waiters.Front()
	if front == nil {
		return dispatchIdle
	}
	w := front.Value.(*waiter)
	if s.m.calls != nil && !s.m.calls.NodeReady(w.req.CallKey.Node) {
		return dispatchNoAgent
	}
	if time.Until(w.deadline) <= 0 {
		s.finish(w, QueueAttemptTimeout, ErrQueueTimeout, faultNone)
		return dispatchProgress
	}
	if !s.m.offers.reserve() {
		return dispatchPoolFull // pool full: next tick or offer result retries
	}
	agent, ok := s.pick(qs, w)
	if !ok {
		s.m.offers.release()
		return dispatchNoAgent
	}
	s.offer(qs, w, agent)
	return dispatchProgress
}

// dispatchAll assigns agents in global arrival order across queues. At each
// step it considers queues sorted by their head caller's arrival sequence,
// skips a head that currently has no eligible agent, and stops once no queue
// can make progress. This makes a shared idle agent go to the oldest caller
// that can actually use it, rather than to whichever queue a map iteration
// visited first.
func (s *actorState) dispatchAll() {
	type readyQueue struct {
		key      queueKey
		priority bool
		oldest   uint64
	}
	for {
		ready := make([]readyQueue, 0, len(s.queues))
		for qk, qs := range s.queues {
			if qs == nil {
				continue
			}
			front := qs.waiters.Front()
			if front == nil {
				continue
			}
			head := front.Value.(*waiter)
			ready = append(ready, readyQueue{key: qk, priority: head.priority, oldest: head.seq})
		}
		if len(ready) == 0 {
			return
		}
		sort.Slice(ready, func(i, j int) bool {
			if ready[i].priority != ready[j].priority {
				return ready[i].priority
			}
			if ready[i].oldest != ready[j].oldest {
				return ready[i].oldest < ready[j].oldest
			}
			if ready[i].key.Domain != ready[j].key.Domain {
				return ready[i].key.Domain < ready[j].key.Domain
			}
			return ready[i].key.Name < ready[j].key.Name
		})
		progressed := false
		for _, q := range ready {
			switch s.dispatchOne(q.key) {
			case dispatchProgress:
				progressed = true
			case dispatchPoolFull:
				return
			}
			if progressed {
				break // re-sort: this queue's head may have changed
			}
		}
		if !progressed {
			return
		}
	}
}

// onTick is the periodic wakeup: a low-frequency liveness sweep (in case a
// hangup event was lost) plus a dispatch pass (cooldowns/wrap-ups expiry).
func (s *actorState) onTick(now time.Time) {
	if now.Sub(s.lastSweep) >= sweepInterval {
		s.lastSweep = now
		var stale []*waiter
		for _, w := range s.waiters {
			if w.phase == phaseQueued && !s.callerAlive(w) {
				stale = append(stale, w)
			}
		}
		for _, w := range stale {
			s.finish(w, QueueAttemptAbandoned, ErrQueueCanceled, faultCaller)
		}
	}
	s.dispatchAll()
}

type candidate struct {
	userID   uint64
	idle     time.Time // eligible-since; earlier wins ties
	answered uint64
	talk     int64
}

// pickCandidateIndex is replaceable in tests so the random strategy can be
// asserted deterministically.
var pickCandidateIndex = rand.IntN

// pick selects from the lowest available penalty group: round-robin scans
// the fixed member list from the cursor (busy members are skipped, order is
// stable across candidate-set changes); the other strategies order the group
// by their metric. All fall through TryAcquireForACD, which re-checks
// atomically.
func (s *actorState) pick(qs *queueState, w *waiter) (agentKey, bool) {
	def := qs.def
	ids := make([]uint64, 0, len(qs.members))
	for _, member := range qs.members {
		ids = append(ids, member.UserID)
	}
	idle := s.m.devices.AvailableIdle(def.Domain, ids, w.req.CallKey.Node)
	if len(idle) == 0 {
		return agentKey{}, false
	}
	best := -1
	for _, member := range qs.members {
		if _, ok := idle[member.UserID]; ok && (best == -1 || member.Penalty < best) {
			best = member.Penalty
		}
	}
	if def.Strategy == StrategyRoundRobin {
		for i := range qs.members {
			index := (qs.rrCursor + i) % len(qs.members)
			member := qs.members[index]
			if _, ok := idle[member.UserID]; !ok || member.Penalty != best {
				continue
			}
			if agent, ok := s.acquire(qs, w, member.UserID); ok {
				qs.rrCursor = (index + 1) % len(qs.members)
				return agent, true
			}
		}
		return agentKey{}, false
	}
	order := make([]candidate, 0, len(idle))
	for _, member := range qs.members {
		info, ok := idle[member.UserID]
		if !ok || member.Penalty != best {
			continue
		}
		order = append(order, candidate{
			userID:   member.UserID,
			idle:     info.IdleSince,
			answered: info.Answered,
			talk:     info.TalkSeconds,
		})
	}
	if len(order) == 0 {
		return agentKey{}, false
	}
	if def.Strategy == StrategyRandom {
		index := 0
		if len(order) > 1 && pickCandidateIndex != nil {
			index = pickCandidateIndex(len(order))
		}
		if index < 0 || index >= len(order) {
			index = 0
		}
		order[0], order[index] = order[index], order[0]
	}
	if def.Strategy != StrategyRandom {
		sort.SliceStable(order, func(i, j int) bool {
			switch def.Strategy {
			case StrategyFewestCalls:
				if order[i].answered != order[j].answered {
					return order[i].answered < order[j].answered
				}
			case StrategyLeastTalkTime:
				if order[i].talk != order[j].talk {
					return order[i].talk < order[j].talk
				}
			}
			return order[i].idle.Before(order[j].idle)
		})
	}
	limit := len(order)
	if def.Strategy == StrategyRandom {
		// Try the randomly chosen agent first, then fall back to the rest so
		// an atomically unavailable candidate does not discard the offer.
		limit = 1
	}
	for i := 0; i < limit; i++ {
		if agent, ok := s.acquire(qs, w, order[i].userID); ok {
			return agent, true
		}
	}
	if def.Strategy == StrategyRandom {
		for _, c := range order[1:] {
			if agent, ok := s.acquire(qs, w, c.userID); ok {
				return agent, true
			}
		}
	}
	return agentKey{}, false
}

func (s *actorState) acquire(qs *queueState, w *waiter, userID uint64) (agentKey, bool) {
	key := agentKey{Domain: qs.def.Domain, UserID: userID}
	info, err := s.m.devices.TryAcquireForACD(key.Domain, key.UserID, tpregistry.AcquireRequest{
		QueueName:  qs.def.Name,
		CallKey:    w.req.CallKey,
		WrapUp:     qs.def.WrapUp,
		RetryDelay: qs.def.RetryDelay,
		Caller:     w.caller,
		Callee:     w.callee,
		Direction:  w.direction,
		EnqueuedAt: w.enqueuedAt,
	})
	if err != nil {
		return agentKey{}, false
	}
	key.DeviceNumber = info.CurrentDeviceNumber
	w.retryDelay, w.ringTimeout = qs.def.RetryDelay, qs.def.RingTimeout
	return key, true
}

// offer hands the Connect call to the offer pool; the actor performs no ESL
// operations itself. Results return as msgOfferSubmitted / msgOfferDone,
// correlated by seq (see waiter.go).
func (s *actorState) offer(qs *queueState, w *waiter, agent agentKey) {
	qs.waiters.Remove(w.element)
	w.element, w.phase, w.agent = nil, phaseOffering, agent
	s.setWaiting(qs, qs.waiters.Len())
	s.m.notifyWaitingChanged(w.req.Domain)
	timeout := min(w.ringTimeout, time.Until(w.deadline))
	id := w.id
	w.offerSeq++
	seq := w.offerSeq
	connectID := uuid.NewString()
	w.connectID = connectID
	w.offeredAt = time.Now()
	inboundCaller, inboundCallee, inboundDirection := w.caller, w.callee, w.direction
	if call, ok := s.m.calls.Get(w.req.CallKey); ok {
		info := call.Snapshot()
		if inboundCaller == "" {
			inboundCaller = info.Caller
		}
		if inboundCallee == "" {
			inboundCallee = info.Callee
		}
		if inboundDirection == "" {
			inboundDirection = info.Direction
		}
	}
	// The agent's phone shows the customer's number, not the FreeSWITCH default
	// caller ID. A number that cannot travel in the originate command is left
	// out rather than failing the offer.
	callerID := ""
	if inboundCaller != "" && tptypes.CallerIDPattern.MatchString(inboundCaller) {
		callerID = inboundCaller
	}
	// Publish call.assigned before submitting the worker so it always precedes
	// any call.answered derived from the agent leg by the Call actor.
	s.m.emitAssigned(AssignedCall{
		Domain:         w.req.Domain,
		QueueName:      w.req.QueueName,
		QueueAttemptID: w.attemptID,
		ConnectID:      connectID,
		CallID:         w.req.CallKey.ID,
		Node:           w.req.CallKey.Node,
		UserID:         agent.UserID,
		DeviceNumber:   agent.DeviceNumber,
		Caller:         inboundCaller,
		Callee:         inboundCallee,
		Direction:      inboundDirection,
		OfferedAt:      w.offeredAt,
		Attempt:        seq,
		EnqueuedAt:     w.enqueuedAt,
		WaitSeconds:    max(0, int64(w.offeredAt.Sub(w.enqueuedAt)/time.Second)),
	})
	req := tpcontrol.ConnectRequest{
		CallKey:            w.req.CallKey,
		SourceLegID:        w.req.CallerLegID,
		TargetDomain:       w.req.Domain,
		TargetDeviceNumber: agent.DeviceNumber,
		TargetUserID:       agent.UserID,
		CallerIDNumber:     callerID,
		Timeout:            timeout,
		LegRole:            "agent",
		ConnectID:          connectID,
		PreReserved:        true,
		Vars:               copyQueueVars(w.req.Vars),
		QueueAttemptID:     w.attemptID,
		QueueName:          w.req.QueueName,
		PrepareBridge: func(ctx context.Context, _ tpcontrol.ConnectResult) error {
			return s.m.prepareBridge(ctx, w)
		},
		OnComplete: func(result tpcontrol.ConnectResult, err error) {
			s.m.post(message{kind: msgOfferDone, id: id, seq: seq, result: result, err: err})
		},
	}
	s.m.offers.submit(func() {
		result, err := s.m.connect.Connect(s.m.ctx, req)
		s.m.post(message{kind: msgOfferSubmitted, id: id, seq: seq, result: result, err: err})
	})
}

func copyQueueVars(exported map[string]string) map[string]string {
	if len(exported) == 0 {
		return nil
	}
	vars := make(map[string]string, len(exported))
	for key, value := range exported {
		vars[key] = value
	}
	return vars
}
