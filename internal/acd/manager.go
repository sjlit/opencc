package acd

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/telephony"
)

var agentPattern = regexp.MustCompile(`^[A-Za-z0-9_+*#.\-]{1,64}$`)

const (
	defaultMaxWait     = 120 * time.Second
	defaultRingTimeout = 30 * time.Second
	defaultRetryDelay  = 5 * time.Second
	maxQueueWait       = 3600 * time.Second
	maxRingTimeout     = 55 * time.Second
	maxRetryDelay      = 60 * time.Second
	maxWrapUp          = 5 * time.Minute
	dispatchInterval   = 500 * time.Millisecond
)

type queueKey struct {
	Domain string
	Name   string
}

type agentKey struct {
	Domain    string
	Extension string
}

type waiter struct {
	id            uint64
	req           Request
	deadline      time.Time
	timer         *time.Timer
	queued        bool
	canceled      bool
	done          bool
	hasAgent      bool
	agent         agentKey
	activeConnect string
	attempts      int
	once          sync.Once
}

func (w *waiter) finish(err error) {
	if w == nil {
		return
	}
	w.once.Do(func() {
		if w.req.OnDone != nil {
			w.req.OnDone(err)
		}
	})
}

type queueState struct {
	waiters []*waiter
	cursor  int
}

type expiredWaiter struct {
	w        *waiter
	agent    agentKey
	hadAgent bool
}

type manager struct {
	ctx     context.Context
	calls   *telephony.Manager
	devices *telephony.DeviceRegistry
	connect *telephony.ConnectManager
	logger  *slog.Logger
	stop    chan struct{}

	mutex       sync.Mutex
	closed      bool
	stopOnce    sync.Once
	nextID      uint64
	waiters     map[uint64]*waiter
	queues      map[queueKey]*queueState
	dispatching map[queueKey]bool
	dirty       map[queueKey]bool
}

// NewManager creates the in-memory ACD. Queue definitions (agent lists and
// strategy) currently come from the queue Flow node; a MySQL-backed queue
// repository can replace this later without changing the Flow interface.
// Agent availability is never stored here: it lives in DeviceRegistry.
func NewManager(ctx context.Context, calls *telephony.Manager, connect *telephony.ConnectManager, logger *slog.Logger) Manager {
	if logger == nil {
		logger = slog.Default()
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var devices *telephony.DeviceRegistry
	if calls != nil {
		devices = calls.Devices()
	}
	m := &manager{
		ctx:         ctx,
		calls:       calls,
		devices:     devices,
		connect:     connect,
		logger:      logger,
		stop:        make(chan struct{}),
		waiters:     make(map[uint64]*waiter),
		queues:      make(map[queueKey]*queueState),
		dispatching: make(map[queueKey]bool),
		dirty:       make(map[queueKey]bool),
	}
	go m.run()
	return m
}

func (m *manager) run() {
	ticker := time.NewTicker(dispatchInterval)
	defer ticker.Stop()
	for {
		select {
		case <-m.ctx.Done():
			return
		case <-m.stop:
			return
		case <-ticker.C:
			m.dispatchWaiting()
		}
	}
}

func (m *manager) dispatchWaiting() {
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

func (m *manager) Enqueue(_ context.Context, req Request) (Handle, error) {
	if m == nil || m.calls == nil || m.devices == nil || m.connect == nil {
		return nil, ErrQueueUnavailable
	}
	domain := telephony.NormalizeDomain(req.Domain)
	if domain == "" {
		return nil, fmt.Errorf("%w: domain is required", telephony.ErrInvalidArgument)
	}
	queueName := strings.TrimSpace(req.Queue)
	if queueName == "" {
		return nil, fmt.Errorf("%w: queue is required", telephony.ErrInvalidArgument)
	}
	agents := normalizeAgents(req.Agents)
	if len(agents) == 0 {
		return nil, fmt.Errorf("%w: queue has no agents", telephony.ErrInvalidArgument)
	}
	if req.CallKey.ID == "" || req.CallKey.Node == "" || req.CallerLeg == "" {
		return nil, fmt.Errorf("%w: missing caller", telephony.ErrInvalidArgument)
	}
	strategy := Strategy(strings.ToLower(strings.TrimSpace(string(req.Strategy))))
	switch strategy {
	case "":
		strategy = StrategyLongestIdle
	case StrategyLongestIdle, StrategyRoundRobin:
	default:
		return nil, fmt.Errorf("%w: invalid strategy %q", telephony.ErrInvalidArgument, req.Strategy)
	}
	maxWait := req.MaxWait
	if maxWait <= 0 {
		maxWait = defaultMaxWait
	}
	if maxWait > maxQueueWait {
		maxWait = maxQueueWait
	}
	ringTimeout := req.RingTimeout
	if ringTimeout <= 0 {
		ringTimeout = defaultRingTimeout
	}
	if ringTimeout > maxRingTimeout {
		ringTimeout = maxRingTimeout
	}
	retryDelay := req.RetryDelay
	if retryDelay <= 0 {
		retryDelay = defaultRetryDelay
	}
	if retryDelay > maxRetryDelay {
		retryDelay = maxRetryDelay
	}
	wrapUp := req.WrapUp
	if wrapUp < 0 {
		wrapUp = 0
	}
	if wrapUp > maxWrapUp {
		wrapUp = maxWrapUp
	}
	req.Domain = domain
	req.Queue = queueName
	req.Agents = agents
	req.Strategy = strategy
	req.MaxWait = maxWait
	req.RingTimeout = ringTimeout
	req.RetryDelay = retryDelay
	req.WrapUp = wrapUp

	qk := queueKey{Domain: domain, Name: queueName}
	m.mutex.Lock()
	if m.closed {
		m.mutex.Unlock()
		return nil, ErrQueueUnavailable
	}
	m.nextID++
	w := &waiter{
		id:       m.nextID,
		req:      req,
		deadline: time.Now().Add(maxWait),
		queued:   true,
	}
	m.waiters[w.id] = w
	qs := m.queueLocked(qk)
	qs.waiters = append(qs.waiters, w)
	w.timer = time.AfterFunc(maxWait, func() { m.expire(w.id) })
	m.mutex.Unlock()
	m.logger.Info("queue enqueued",
		"call_id", req.CallKey.ID, "domain", domain, "queue", queueName,
		"agents", len(agents), "strategy", strategy, "max_wait", maxWait)
	m.dispatch(qk)
	return &handle{manager: m, id: w.id, qk: qk}, nil
}

func (m *manager) CallEvent(telephony.CallKey, *esl.Event) {}

func (m *manager) CallClosed(key telephony.CallKey) {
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
		hadAgent := w.hasAgent
		w.hasAgent = false
		m.removeWaiterLocked(w)
		delete(m.waiters, id)
		finished = append(finished, canceled{w: w, hadAgent: hadAgent})
	}
	keys := make([]queueKey, 0, len(m.queues))
	for qk, qs := range m.queues {
		if len(qs.waiters) > 0 {
			keys = append(keys, qk)
		}
	}
	m.mutex.Unlock()
	for _, item := range finished {
		m.cancelTimer(item.w)
		if item.hadAgent {
			// DeviceRegistry.ReleaseCall already ran before CallClosed was
			// delivered; cancel the in-flight originate if it is still there.
			m.connect.CancelCall(item.w.req.CallKey)
		}
		item.w.finish(ErrQueueCanceled)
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
	m.mutex.Lock()
	if m.closed {
		m.mutex.Unlock()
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
		hadAgent := w.hasAgent
		w.hasAgent = false
		finished = append(finished, closedWaiter{w: w, hadAgent: hadAgent})
		delete(m.waiters, id)
	}
	m.queues = make(map[queueKey]*queueState)
	m.mutex.Unlock()
	for _, item := range finished {
		m.cancelTimer(item.w)
		if item.hadAgent {
			m.connect.CancelCall(item.w.req.CallKey)
		}
		item.w.finish(ErrQueueCanceled)
	}
}

func (m *manager) dispatch(qk queueKey) {
	m.mutex.Lock()
	if m.closed {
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
	go m.dispatchLoop(qk)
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
		expired := m.expireWaitersLocked(qk)
		if len(expired) > 0 {
			m.mutex.Unlock()
			for _, item := range expired {
				m.cancelTimer(item.w)
				if item.hadAgent {
					m.devices.ReleaseOffer(item.w.req.Domain, item.agent.Extension, item.w.req.CallKey, 0, false)
					m.connect.CancelCall(item.w.req.CallKey)
				}
				item.w.finish(ErrQueueTimeout)
			}
			continue
		}
		w, agent, ok := m.pickLocked(qk)
		if !ok {
			m.dispatching[qk] = false
			dirty := m.dirty[qk]
			m.mutex.Unlock()
			if dirty {
				m.dispatch(qk)
			}
			return
		}
		timeout := w.req.RingTimeout
		remaining := time.Until(w.deadline)
		if remaining <= 0 {
			m.devices.ReleaseOffer(w.req.Domain, agent.Extension, w.req.CallKey, 0, false)
			w.hasAgent = false
			w.done = true
			m.removeWaiterLocked(w)
			delete(m.waiters, w.id)
			m.mutex.Unlock()
			m.cancelTimer(w)
			w.finish(ErrQueueTimeout)
			continue
		}
		if remaining < timeout {
			timeout = remaining
		}
		m.mutex.Unlock()

		result, err := m.connect.Connect(m.ctx, telephony.ConnectRequest{
			CallKey:         w.req.CallKey,
			SourceLeg:       w.req.CallerLeg,
			TargetDomain:    w.req.Domain,
			TargetExtension: agent.Extension,
			Timeout:         timeout,
			Role:            "agent",
			PreReserved:     true,
			OnComplete: func(_ telephony.ConnectResult, err error) {
				m.connectDone(w, agent, err)
			},
		})
		m.mutex.Lock()
		if err != nil {
			m.devices.ReleaseOffer(w.req.Domain, agent.Extension, w.req.CallKey, w.req.RetryDelay, true)
			w.hasAgent = false
			w.activeConnect = ""
			w.attempts++
			if !w.canceled && !w.done {
				w.queued = true
				qs := m.queueLocked(qk)
				qs.waiters = append([]*waiter{w}, qs.waiters...)
			}
			m.mutex.Unlock()
			m.logger.Warn("queue agent originate failed",
				"call_id", w.req.CallKey.ID, "queue", qk.Name, "agent", agent.Extension, "error", err)
			continue
		}
		if w.canceled {
			m.mutex.Unlock()
			m.connect.CancelCall(w.req.CallKey)
			m.devices.ReleaseOffer(w.req.Domain, agent.Extension, w.req.CallKey, 0, false)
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
		m.devices.SetConnectID(w.req.Domain, agent.Extension, w.req.CallKey, result.ConnectID)
		m.mutex.Unlock()
		m.logger.Info("queue agent ringing",
			"call_id", w.req.CallKey.ID, "queue", qk.Name, "agent", agent.Extension,
			"connect_id", result.ConnectID)
	}
}

func (m *manager) connectDone(w *waiter, agent agentKey, err error) {
	m.mutex.Lock()
	if m.closed || w == nil || w.done {
		m.mutex.Unlock()
		return
	}
	if err != nil {
		if call, ok := m.calls.Get(w.req.CallKey); ok && call.Snapshot().State == telephony.StateBridged.String() {
			err = nil
		}
	}
	if err != nil {
		m.devices.ReleaseOffer(w.req.Domain, agent.Extension, w.req.CallKey, w.req.RetryDelay, true)
		w.hasAgent = false
		w.activeConnect = ""
		w.attempts++
		if w.canceled || w.done {
			m.mutex.Unlock()
			return
		}
		if time.Now().After(w.deadline) {
			w.done = true
			m.removeWaiterLocked(w)
			delete(m.waiters, w.id)
			m.mutex.Unlock()
			m.cancelTimer(w)
			w.finish(ErrQueueTimeout)
			return
		}
		w.queued = true
		qk := queueKey{Domain: w.req.Domain, Name: w.req.Queue}
		qs := m.queueLocked(qk)
		qs.waiters = append([]*waiter{w}, qs.waiters...)
		m.mutex.Unlock()
		m.logger.Warn("queue agent failed",
			"call_id", w.req.CallKey.ID, "queue", w.req.Queue, "agent", agent.Extension, "error", err)
		m.dispatch(qk)
		return
	}
	m.devices.MarkConnected(w.req.Domain, agent.Extension, w.req.CallKey)
	w.done = true
	w.hasAgent = false
	w.queued = false
	m.removeWaiterLocked(w)
	delete(m.waiters, w.id)
	m.mutex.Unlock()
	m.cancelTimer(w)
	m.logger.Info("queue connected",
		"call_id", w.req.CallKey.ID, "queue", w.req.Queue, "agent", agent.Extension)
	w.finish(nil)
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

func (m *manager) pickLocked(qk queueKey) (*waiter, agentKey, bool) {
	qs := m.queueLocked(qk)
	for len(qs.waiters) > 0 {
		w := qs.waiters[0]
		if w == nil || w.done || w.canceled {
			qs.waiters = qs.waiters[1:]
			continue
		}
		agent, ok := m.pickAgentLocked(qs, w)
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

func (m *manager) pickAgentLocked(qs *queueState, w *waiter) (agentKey, bool) {
	if len(w.req.Agents) == 0 {
		return agentKey{}, false
	}
	order := m.candidateOrderLocked(qs, w)
	for _, index := range order {
		key := agentKey{Domain: w.req.Domain, Extension: w.req.Agents[index]}
		if !m.devices.AgentAvailable(key.Domain, key.Extension) {
			continue
		}
		if _, err := m.devices.TryAcquireForACD(key.Domain, key.Extension, telephony.AcquireRequest{
			Queue:   w.req.Queue,
			CallKey: w.req.CallKey,
			WrapUp:  w.req.WrapUp,
		}); err != nil {
			continue
		}
		if w.req.Strategy == StrategyRoundRobin {
			qs.cursor = (index + 1) % len(w.req.Agents)
		}
		return key, true
	}
	return agentKey{}, false
}

func (m *manager) candidateOrderLocked(qs *queueState, w *waiter) []int {
	order := make([]int, 0, len(w.req.Agents))
	if w.req.Strategy == StrategyRoundRobin {
		start := qs.cursor % len(w.req.Agents)
		for i := 0; i < len(w.req.Agents); i++ {
			order = append(order, (start+i)%len(w.req.Agents))
		}
		return order
	}
	type candidate struct {
		index int
		last  time.Time
	}
	candidates := make([]candidate, 0, len(w.req.Agents))
	for i, extension := range w.req.Agents {
		if !m.devices.AgentAvailable(w.req.Domain, extension) {
			continue
		}
		var last time.Time
		if info, ok := m.devices.AgentInfo(w.req.Domain, extension); ok && info.LastAssignedAt != nil {
			last = *info.LastAssignedAt
		}
		candidates = append(candidates, candidate{index: i, last: last})
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		return candidates[i].last.Before(candidates[j].last)
	})
	for _, item := range candidates {
		order = append(order, item.index)
	}
	return order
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
	qk := queueKey{Domain: w.req.Domain, Name: w.req.Queue}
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
	if hadAgent {
		m.devices.ReleaseOffer(w.req.Domain, agent.Extension, w.req.CallKey, w.req.RetryDelay, true)
		m.connect.CancelCall(w.req.CallKey)
	}
	w.finish(ErrQueueTimeout)
	m.dispatch(queueKey{Domain: w.req.Domain, Name: w.req.Queue})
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
	hadAgent := w.hasAgent
	agent := w.agent
	w.hasAgent = false
	m.removeWaiterLocked(w)
	delete(m.waiters, id)
	m.mutex.Unlock()
	m.cancelTimer(w)
	if hadAgent {
		m.devices.ReleaseOffer(w.req.Domain, agent.Extension, w.req.CallKey, w.req.RetryDelay, false)
		m.connect.CancelCall(w.req.CallKey)
	}
	w.finish(ErrQueueCanceled)
	m.dispatch(queueKey{Domain: w.req.Domain, Name: w.req.Queue})
}

func (m *manager) cancelTimer(w *waiter) {
	if w != nil && w.timer != nil {
		w.timer.Stop()
	}
}

func normalizeAgents(agents []string) []string {
	seen := make(map[string]struct{}, len(agents))
	out := make([]string, 0, len(agents))
	for _, raw := range agents {
		extension := strings.TrimSpace(raw)
		if extension == "" || !agentPattern.MatchString(extension) {
			continue
		}
		if _, ok := seen[extension]; ok {
			continue
		}
		seen[extension] = struct{}{}
		out = append(out, extension)
	}
	return out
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
