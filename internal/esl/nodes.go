package esl

import (
	"context"
	"sync"
)

// NodeManager 管理多个 FreeSWITCH 节点，并把事件合并成一个流。
type NodeManager struct {
	nodes     []*Client
	events    chan *Event
	reconnect chan string

	reconnectMutex   sync.Mutex
	reconnectPending map[string]struct{}
	reconnectWake    chan struct{}

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
	once   sync.Once
}

func NewNodeManager(buffer int, nodes ...*Client) *NodeManager {
	if buffer <= 0 {
		buffer = 4096
	}
	m := &NodeManager{
		nodes:            nodes,
		events:           make(chan *Event, buffer),
		reconnect:        make(chan string, max(1, len(nodes))),
		reconnectPending: make(map[string]struct{}),
		reconnectWake:    make(chan struct{}, 1),
	}
	for _, node := range nodes {
		n := node
		n.SetReconnectHandler(func() {
			m.enqueueReconnect(n.Name())
		})
	}
	return m
}

// enqueueReconnect coalesces notifications per node. A flapping node cannot
// fill the delivery channel and hide another node's reconnect.
func (m *NodeManager) enqueueReconnect(name string) {
	if m == nil || name == "" {
		return
	}
	m.reconnectMutex.Lock()
	if _, exists := m.reconnectPending[name]; !exists {
		m.reconnectPending[name] = struct{}{}
		select {
		case m.reconnectWake <- struct{}{}:
		default:
		}
	}
	m.reconnectMutex.Unlock()
}

func (m *NodeManager) runReconnectDispatcher(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-m.reconnectWake:
		}
		for {
			m.reconnectMutex.Lock()
			if len(m.reconnectPending) == 0 {
				m.reconnectMutex.Unlock()
				break
			}
			names := make([]string, 0, len(m.reconnectPending))
			for name := range m.reconnectPending {
				names = append(names, name)
				delete(m.reconnectPending, name)
			}
			m.reconnectMutex.Unlock()
			for _, name := range names {
				select {
				case m.reconnect <- name:
				case <-ctx.Done():
					return
				}
			}
		}
	}
}

func (m *NodeManager) Start(ctx context.Context) error {
	m.ctx, m.cancel = context.WithCancel(ctx)
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		m.runReconnectDispatcher(m.ctx)
	}()
	for _, node := range m.nodes {
		if err := node.Start(m.ctx); err != nil {
			m.Close()
			return err
		}
		m.wg.Add(1)
		go func(n *Client) {
			defer m.wg.Done()
			for {
				select {
				case <-m.ctx.Done():
					return
				case event, ok := <-n.Events():
					if !ok {
						return
					}
					select {
					case m.events <- event:
					case <-m.ctx.Done():
						return
					}
				}
			}
		}(node)
	}
	return nil
}

func (m *NodeManager) Events() <-chan *Event {
	return m.events
}

// ReconnectEvents reports the name of a node after its ESL reader reconnects.
// The channel is buffered and drops duplicate notifications if the consumer is
// busy; reconciliation is idempotent.
func (m *NodeManager) ReconnectEvents() <-chan string {
	return m.reconnect
}

func (m *NodeManager) Stats() []Stats {
	out := make([]Stats, 0, len(m.nodes))
	for _, node := range m.nodes {
		out = append(out, node.Stats())
	}
	return out
}

func (m *NodeManager) Get(name string) (*Client, bool) {
	for _, node := range m.nodes {
		if node.Name() == name {
			return node, true
		}
	}
	return nil, false
}

func (m *NodeManager) Close() {
	m.once.Do(func() {
		if m.cancel != nil {
			m.cancel()
		}
		for _, node := range m.nodes {
			_ = node.Close()
		}
		m.wg.Wait()
	})
}
