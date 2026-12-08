package acd

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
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
	maxQueueWait       = 3600 * time.Second
	maxRingTimeout     = 55 * time.Second
)

type queueKey struct {
	Domain string
	Name   string
}

type agentKey struct {
	Domain    string
	Extension string
}

type agentState struct {
	lastAssigned time.Time
	ringing      bool
	talking      bool
	callKey      telephony.CallKey
	connectID    string
	queue        queueKey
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

type manager struct {
	ctx     context.Context
	calls   *telephony.Manager
	connect *telephony.ConnectManager
	logger  *slog.Logger

	mutex       sync.Mutex
	closed      bool
	nextID      uint64
	waiters     map[uint64]*waiter
	queues      map[queueKey]*queueState
	agents      map[agentKey]*agentState
	dispatching map[queueKey]bool
	dirty       map[queueKey]bool
}

// NewManager creates the in-memory ACD. Queue definitions (agent lists and
// strategy) currently come from the queue Flow node; a MySQL-backed queue
// repository can replace this later without changing the Flow interface.
func NewManager(ctx context.Context, calls *telephony.Manager, connect *telephony.ConnectManager, logger *slog.Logger) Manager {
	if logger == nil {
		logger = slog.Default()
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return &manager{
		ctx:         ctx,
		calls:       calls,
		connect:     connect,
		logger:      logger,
		waiters:     make(map[uint64]*waiter),
		queues:      make(map[queueKey]*queueState),
		agents:      make(map[agentKey]*agentState),
		dispatching: make(map[queueKey]bool),
		dirty:       make(map[queueKey]bool),
	}
}

func (m *manager) Enqueue(_ context.Context, req Request) (Handle, error) {
	if m == nil || m.calls == nil || m.connect == nil {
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
	req.Domain = domain
	req.Queue = queueName
	req.Agents = agents
	req.Strategy = strategy
	req.MaxWait = maxWait
	req.RingTimeout = ringTimeout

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
	m.queueLocked(qk).waiters = append(m.queueLocked(qk).waiters, w)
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
	m.mutex.Lock()
	affected := make(map[queueKey]struct{})
	for ak, state := range m.agents {
		if state.callKey != key {
			continue
		}
		if state.queue.Name != "" {
			affected[state.queue] = struct{}{}
		}
		m.releaseAgentLocked(ak)
	}
	finished := make([]*waiter, 0)
	for id, w := range m.waiters {
		if w.req.CallKey != key {
			continue
		}
		w.done = true
		w.canceled = true
		m.removeWaiterLocked(w)
		if w.hasAgent {
			m.releaseAgentLocked(w.agent)
			w.hasAgent = false
		}
		delete(m.waiters, id)
		finished = append(finished, w)
		if w.req.Queue != "" {
			affected[queueKey{Domain: w.req.Domain, Name: w.req.Queue}] = struct{}{}
		}
	}
	m.mutex.Unlock()
	for _, w := range finished {
		m.cancelTimer(w)
		w.finish(ErrQueueCanceled)
	}
	for qk := range affected {
		m.dispatch(qk)
	}
}

func (m *manager) Close() {
	if m == nil {
		return
	}
	m.mutex.Lock()
	if m.closed {
		m.mutex.Unlock()
		return
	}
	m.closed = true
	finished := make([]*waiter, 0, len(m.waiters))
	for id, w := range m.waiters {
		w.done = true
		w.canceled = true
		finished = append(finished, w)
		delete(m.waiters, id)
	}
	m.queues = make(map[queueKey]*queueState)
	m.agents = make(map[agentKey]*agentState)
	m.mutex.Unlock()
	for _, w := range finished {
		m.cancelTimer(w)
		if w.hasAgent && w.activeConnect != "" {
			m.connect.CancelCall(w.req.CallKey)
		}
		w.finish(ErrQueueCanceled)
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
		now := time.Now()
		state := m.agentStateLocked(agent)
		state.ringing = true
		state.talking = false
		state.callKey = w.req.CallKey
		state.queue = qk
		state.lastAssigned = now
		w.queued = false
		w.hasAgent = true
		w.agent = agent
		timeout := w.req.RingTimeout
		remaining := time.Until(w.deadline)
		if remaining <= 0 {
			m.releaseAgentLocked(agent)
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
			OnComplete: func(_ telephony.ConnectResult, err error) {
				m.connectDone(w, agent, err)
			},
		})
		m.mutex.Lock()
		if err != nil {
			m.releaseAgentLocked(agent)
			w.hasAgent = false
			w.activeConnect = ""
			w.attempts++
			if !w.canceled && !w.done && w.attempts > len(w.req.Agents)*3 {
				w.done = true
				m.removeWaiterLocked(w)
				delete(m.waiters, w.id)
				m.mutex.Unlock()
				m.cancelTimer(w)
				w.finish(ErrQueueUnavailable)
				continue
			}
			if !w.canceled && !w.done {
				w.queued = true
				qs := m.queueLocked(qk)
				qs.waiters = append([]*waiter{w}, qs.waiters...)
			}
			m.mutex.Unlock()
			m.logger.Warn("queue agent originate failed",
				"call_id", w.req.CallKey.ID, "queue", qk.Name, "agent", agent.Extension, "error", err)
			time.Sleep(200 * time.Millisecond)
			continue
		}
		if w.done || w.canceled {
			m.mutex.Unlock()
			continue
		}
		w.activeConnect = result.ConnectID
		state.connectID = result.ConnectID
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
		m.releaseAgentLocked(agent)
		w.hasAgent = false
		w.activeConnect = ""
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
	state := m.agentStateLocked(agent)
	state.ringing = false
	state.talking = true
	state.connectID = ""
	w.done = true
	w.queued = false
	m.mutex.Unlock()
	m.logger.Info("queue connected",
		"call_id", w.req.CallKey.ID, "queue", w.req.Queue, "agent", agent.Extension)
	w.finish(nil)
}

func (m *manager) pickLocked(qk queueKey) (*waiter, agentKey, bool) {
	qs := m.queueLocked(qk)
	for len(qs.waiters) > 0 {
		w := qs.waiters[0]
		if w == nil || w.done || w.canceled {
			qs.waiters = qs.waiters[1:]
			continue
		}
		if time.Now().After(w.deadline) {
			qs.waiters = qs.waiters[1:]
			w.done = true
			m.removeWaiterLocked(w)
			delete(m.waiters, w.id)
			if w.hasAgent {
				m.releaseAgentLocked(w.agent)
				w.hasAgent = false
			}
			m.mutex.Unlock()
			m.cancelTimer(w)
			w.finish(ErrQueueTimeout)
			m.mutex.Lock()
			continue
		}
		agent, ok := m.pickAgentLocked(qs, w)
		if !ok {
			return nil, agentKey{}, false
		}
		qs.waiters = qs.waiters[1:]
		return w, agent, true
	}
	return nil, agentKey{}, false
}

func (m *manager) pickAgentLocked(qs *queueState, w *waiter) (agentKey, bool) {
	if len(w.req.Agents) == 0 {
		return agentKey{}, false
	}
	if w.req.Strategy == StrategyRoundRobin {
		start := qs.cursor % len(w.req.Agents)
		for i := 0; i < len(w.req.Agents); i++ {
			index := (start + i) % len(w.req.Agents)
			key := agentKey{Domain: w.req.Domain, Extension: w.req.Agents[index]}
			if m.agentAvailableLocked(key) {
				qs.cursor = (index + 1) % len(w.req.Agents)
				return key, true
			}
		}
		return agentKey{}, false
	}
	var (
		selected agentKey
		found    bool
		oldest   time.Time
	)
	for _, extension := range w.req.Agents {
		key := agentKey{Domain: w.req.Domain, Extension: extension}
		if !m.agentAvailableLocked(key) {
			continue
		}
		state := m.agentStateLocked(key)
		if !found || state.lastAssigned.Before(oldest) {
			selected = key
			oldest = state.lastAssigned
			found = true
		}
	}
	return selected, found
}

func (m *manager) agentAvailableLocked(key agentKey) bool {
	if m.calls.IsExtensionBusy(key.Domain, key.Extension) {
		return false
	}
	state := m.agents[key]
	if state != nil && (state.ringing || state.talking) {
		return false
	}
	return true
}

func (m *manager) agentStateLocked(key agentKey) *agentState {
	state := m.agents[key]
	if state == nil {
		state = &agentState{}
		m.agents[key] = state
	}
	return state
}

func (m *manager) releaseAgentLocked(key agentKey) {
	state := m.agents[key]
	if state == nil {
		return
	}
	state.ringing = false
	state.talking = false
	state.connectID = ""
	state.callKey = telephony.CallKey{}
	state.queue = queueKey{}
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
	m.removeWaiterLocked(w)
	delete(m.waiters, id)
	if w.hasAgent {
		m.releaseAgentLocked(w.agent)
		w.hasAgent = false
	}
	activeConnect := w.activeConnect
	m.mutex.Unlock()
	m.cancelTimer(w)
	if activeConnect != "" {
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
	m.removeWaiterLocked(w)
	delete(m.waiters, id)
	if w.hasAgent {
		m.releaseAgentLocked(w.agent)
		w.hasAgent = false
	}
	activeConnect := w.activeConnect
	m.mutex.Unlock()
	m.cancelTimer(w)
	if activeConnect != "" {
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
