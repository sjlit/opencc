package telephony

import (
	"context"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/sjlit/opencc/internal/esl"
)

const closedCallTTL = 2 * time.Minute

type Manager struct {
	ctx    context.Context
	cancel context.CancelFunc
	logger *slog.Logger

	mutex       sync.RWMutex
	calls       map[string]*Call
	legToCall   map[string]string
	closedCalls map[string]time.Time
	closed      bool

	closeOnce sync.Once
	wg        sync.WaitGroup
}

func NewManager(ctx context.Context, logger *slog.Logger) *Manager {
	mgrCtx, cancel := context.WithCancel(ctx)
	return &Manager{
		ctx:         mgrCtx,
		cancel:      cancel,
		logger:      logger,
		calls:       make(map[string]*Call),
		legToCall:   make(map[string]string),
		closedCalls: make(map[string]time.Time),
	}
}

// Run 消费 ESL 事件，直到 ctx 结束。
func (m *Manager) Run(ctx context.Context, events <-chan *esl.Event) {
	defer m.Close()
	for {
		select {
		case <-ctx.Done():
			return
		case event, ok := <-events:
			if !ok {
				return
			}
			m.HandleEvent(event)
		}
	}
}

func (m *Manager) HandleEvent(event *esl.Event) {
	if event == nil {
		return
	}
	callID := m.resolveCallID(event)
	if callID == "" {
		m.logger.Debug("event without call id", "event", event.Name(), "leg", event.UniqueID(), "node", event.Node)
		return
	}

	m.mutex.Lock()
	if m.closed {
		m.mutex.Unlock()
		return
	}
	call := m.calls[callID]
	if call == nil {
		// 只有 CHANNEL_CREATE 可以创建 Call。其他事件如果找不到 Call，
		// 通常是迟到事件或 create 丢失，不能重新创建一个僵尸 Call。
		if event.Name() != "CHANNEL_CREATE" {
			m.mutex.Unlock()
			m.logger.Debug("event dropped: call not found",
				"call_id", callID, "event", event.Name(), "leg", event.UniqueID())
			return
		}
		if closedAt, ok := m.closedCalls[callID]; ok {
			if time.Since(closedAt) < closedCallTTL {
				m.mutex.Unlock()
				m.logger.Debug("event dropped: call already closed", "call_id", callID, "event", event.Name())
				return
			}
			delete(m.closedCalls, callID)
		}
		call = newCall(m.ctx, callID, m.logger, m.onCallClosed)
		m.calls[callID] = call
		m.wg.Add(1)
		m.logger.Info("call created", "call_id", callID, "event", event.Name(), "node", event.Node)
	}
	m.mutex.Unlock()

	if err := call.Send(event); err != nil {
		m.logger.Debug("send event to call failed", "call_id", callID, "event", event.Name(), "error", err)
		return
	}
	// Only publish the leg mapping after the event was accepted. This avoids
	// leaking leg -> call entries for events delivered to a closing Call.
	// DESTROY does not need a new mapping; the Call already knows the leg and
	// will clean it up on close.
	if event.Name() != "CHANNEL_DESTROY" {
		m.mutex.Lock()
		if m.calls[callID] == call {
			m.mapLegsLocked(event, callID)
		}
		m.mutex.Unlock()
	}
}

func (m *Manager) resolveCallID(event *esl.Event) string {
	// 先尝试 leg 映射，保证 B-leg / bridge 事件能归到已有 Call。
	legs := []string{
		event.UniqueID(),
		event.Get("Bridge-A-Unique-ID"),
		event.Get("Bridge-B-Unique-ID"),
	}
	if orig := event.Get("variable_originating_leg_uuid"); orig != "" {
		legs = append(legs, orig)
	}

	m.mutex.RLock()
	for _, leg := range legs {
		if leg == "" {
			continue
		}
		if id := m.legToCall[leg]; id != "" {
			m.mutex.RUnlock()
			return id
		}
	}
	m.mutex.RUnlock()

	if id := event.Getter("variable_cc_call_id", "Channel-Call-UUID", "variable_call_uuid"); id != "" {
		return id
	}
	return event.UniqueID()
}

func (m *Manager) mapLegsLocked(event *esl.Event, callID string) {
	legs := []string{
		event.UniqueID(),
		event.Get("Bridge-A-Unique-ID"),
		event.Get("Bridge-B-Unique-ID"),
	}
	for _, leg := range legs {
		if leg != "" {
			m.legToCall[leg] = callID
		}
	}
}

func (m *Manager) onCallClosed(call *Call, legs []string) {
	m.mutex.Lock()
	if current := m.calls[call.ID()]; current == call {
		delete(m.calls, call.ID())
	}
	for _, leg := range legs {
		if m.legToCall[leg] == call.ID() {
			delete(m.legToCall, leg)
		}
	}
	m.closedCalls[call.ID()] = time.Now()
	m.pruneClosedLocked()
	m.mutex.Unlock()
	m.wg.Done()
}

func (m *Manager) pruneClosedLocked() {
	if len(m.closedCalls) <= 1024 {
		return
	}
	now := time.Now()
	for id, at := range m.closedCalls {
		if now.Sub(at) >= closedCallTTL {
			delete(m.closedCalls, id)
		}
	}
}

func (m *Manager) Get(id string) (*Call, bool) {
	m.mutex.RLock()
	defer m.mutex.RUnlock()
	call, ok := m.calls[id]
	return call, ok
}

func (m *Manager) Count() int {
	m.mutex.RLock()
	defer m.mutex.RUnlock()
	return len(m.calls)
}

func (m *Manager) Snapshots() []CallInfo {
	m.mutex.RLock()
	calls := make([]*Call, 0, len(m.calls))
	for _, call := range m.calls {
		calls = append(calls, call)
	}
	m.mutex.RUnlock()

	result := make([]CallInfo, 0, len(calls))
	for _, call := range calls {
		result = append(result, call.Snapshot())
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].StartedAt.Before(result[j].StartedAt)
	})
	return result
}

// Close 停止接收新事件，并等待所有 Call Actor 退出。
func (m *Manager) Close() {
	m.closeOnce.Do(func() {
		m.mutex.Lock()
		m.closed = true
		m.mutex.Unlock()
		m.cancel()
		m.wg.Wait()
	})
}
