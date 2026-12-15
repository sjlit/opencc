package acd

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/sjlit/opencc/internal/telephony"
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

// dispatch offers agents to queued callers head-first until the head cannot
// get an agent or the offer pool is full. FIFO order is preserved: a head
// that cannot be served blocks the queue rather than being skipped.
func (s *actorState) dispatch(qk queueKey) {
	if s.closed {
		return
	}
	qs := s.queues[qk]
	if qs == nil || qs.def == nil || !qs.def.Enabled {
		return
	}
	for {
		front := qs.waiters.Front()
		if front == nil {
			return
		}
		w := front.Value.(*waiter)
		if time.Until(w.deadline) <= 0 {
			s.finish(w, QueueAttemptTimeout, ErrQueueTimeout, faultNone)
			continue
		}
		if !s.m.offers.reserve() {
			return // pool full: next tick or offer result retries
		}
		agent, ok := s.pick(qs, w)
		if !ok {
			s.m.offers.release()
			return
		}
		s.offer(qs, w, agent)
	}
}

func (s *actorState) dispatchAll() {
	for qk, qs := range s.queues {
		if qs != nil && qs.waiters.Len() > 0 {
			s.dispatch(qk)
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
	userID uint64
	idle   time.Time // eligible-since; earlier wins for longest-idle
}

// pick selects from the lowest available penalty group: round-robin scans
// the fixed member list from the cursor (busy members are skipped, order is
// stable across candidate-set changes); longest-idle sorts the group by
// idleSince. Both fall through TryAcquireForACD, which re-checks atomically.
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
		if since, ok := idle[member.UserID]; ok && member.Penalty == best {
			order = append(order, candidate{userID: member.UserID, idle: since})
		}
	}
	sort.SliceStable(order, func(i, j int) bool { return order[i].idle.Before(order[j].idle) })
	for _, c := range order {
		if agent, ok := s.acquire(qs, w, c.userID); ok {
			return agent, true
		}
	}
	return agentKey{}, false
}

func (s *actorState) acquire(qs *queueState, w *waiter, userID uint64) (agentKey, bool) {
	key := agentKey{Domain: qs.def.Domain, UserID: userID}
	info, err := s.m.devices.TryAcquireForACD(key.Domain, key.UserID, telephony.AcquireRequest{
		QueueName:  qs.def.Name,
		CallKey:    w.req.CallKey,
		WrapUp:     qs.def.WrapUp,
		RetryDelay: qs.def.RetryDelay,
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
	timeout := min(w.ringTimeout, time.Until(w.deadline))
	id := w.id
	w.offerSeq++
	seq := w.offerSeq
	req := telephony.ConnectRequest{
		CallKey:            w.req.CallKey,
		SourceLegID:        w.req.CallerLegID,
		TargetDomain:       w.req.Domain,
		TargetDeviceNumber: agent.DeviceNumber,
		TargetUserID:       agent.UserID,
		Timeout:            timeout,
		LegRole:            "agent",
		PreReserved:        true,
		Vars:               queueConnectVars(w.req.Vars, w.attemptID, w.req.QueueName),
		PrepareBridge: func(ctx context.Context, _ telephony.ConnectResult) error {
			return s.m.prepareBridge(ctx, w)
		},
		OnComplete: func(result telephony.ConnectResult, err error) {
			s.m.post(message{kind: msgOfferDone, id: id, seq: seq, result: result, err: err})
		},
	}
	s.m.offers.submit(func() {
		result, err := s.m.connect.Connect(s.m.ctx, req)
		s.m.post(message{kind: msgOfferSubmitted, id: id, seq: seq, result: result, err: err})
	})
}

func queueConnectVars(exported map[string]string, attemptID, queueName string) map[string]string {
	vars := make(map[string]string, len(exported)+2)
	for key, value := range exported {
		vars[key] = value
	}
	vars["cc_queue_attempt_id"] = attemptID
	vars["cc_queue_name"] = queueName
	return vars
}
