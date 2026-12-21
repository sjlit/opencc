package events

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"

	"github.com/sjlit/opencc/internal/metrics"
)

const defaultBrokerQueueSize = 8192

// MemoryBroker is the in-process Broker implementation. Publish never blocks
// producers: events are enqueued into a bounded channel and dropped (counted)
// if the dispatcher cannot keep up. A single dispatch goroutine preserves the
// order in which events were published.
type MemoryBroker struct {
	queue chan Event
	done  chan struct{}

	mu       sync.RWMutex
	subs     map[uint64]*memorySubscription
	nextID   uint64
	closed   bool
	closeOne sync.Once

	dropped atomic.Uint64
	wg      sync.WaitGroup
}

type memorySubscription struct {
	id       uint64
	selector Selector
	handler  Handler
	closeOne sync.Once
	broker   *MemoryBroker
}

func (s *memorySubscription) Close() error {
	if s == nil {
		return nil
	}
	s.closeOne.Do(func() {
		s.broker.mu.Lock()
		delete(s.broker.subs, s.id)
		s.broker.mu.Unlock()
	})
	return nil
}

// NewMemoryBroker starts an in-memory broker with a bounded dispatch queue.
func NewMemoryBroker(queueSize int) *MemoryBroker {
	if queueSize <= 0 {
		queueSize = defaultBrokerQueueSize
	}
	b := &MemoryBroker{
		queue: make(chan Event, queueSize),
		done:  make(chan struct{}),
		subs:  make(map[uint64]*memorySubscription),
	}
	b.wg.Add(1)
	go b.dispatchLoop()
	return b
}

// Publish enqueues the event without blocking. If the queue is full the event
// is dropped and counted; callers on telephony/ACD paths are never blocked.
func (b *MemoryBroker) Publish(ctx context.Context, event Event) error {
	if b == nil {
		return ErrBrokerClosed
	}
	if ctx != nil {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
	}
	b.mu.RLock()
	closed := b.closed
	b.mu.RUnlock()
	if closed {
		return ErrBrokerClosed
	}
	select {
	case <-b.done:
		return ErrBrokerClosed
	case b.queue <- event:
		return nil
	default:
		b.dropped.Add(1)
		metrics.Counter("push_broker_dropped_total", nil).Add(1)
		return nil
	}
}

// Subscribe registers a handler for events matching selector. Handler calls
// are serialized on the broker dispatch goroutine and must not block.
func (b *MemoryBroker) Subscribe(ctx context.Context, selector Selector, handler Handler) (Subscription, error) {
	if b == nil {
		return nil, ErrBrokerClosed
	}
	if handler == nil {
		return nil, errors.New("events: nil handler")
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil, ErrBrokerClosed
	}
	b.nextID++
	sub := &memorySubscription{
		id:       b.nextID,
		selector: selector,
		handler:  handler,
		broker:   b,
	}
	b.subs[sub.id] = sub
	return sub, nil
}

// Dropped reports the number of events dropped because the queue was full.
func (b *MemoryBroker) Dropped() uint64 {
	if b == nil {
		return 0
	}
	return b.dropped.Load()
}

func (b *MemoryBroker) dispatchLoop() {
	defer b.wg.Done()
	for {
		select {
		case <-b.done:
			return
		case event := <-b.queue:
			b.dispatch(event)
		}
	}
}

func (b *MemoryBroker) dispatch(event Event) {
	b.mu.RLock()
	handlers := make([]Handler, 0, len(b.subs))
	for _, sub := range b.subs {
		if sub.selector.match(event) {
			handlers = append(handlers, sub.handler)
		}
	}
	b.mu.RUnlock()
	for _, handler := range handlers {
		func() {
			defer func() {
				// A panicking consumer must not kill the broker for everyone.
				_ = recover()
			}()
			handler(event)
		}()
	}
}

// Close stops the dispatch goroutine and rejects future publishes. Pending
// queued events are discarded; push clients are expected to resnapshot after
// reconnecting.
func (b *MemoryBroker) Close() error {
	if b == nil {
		return nil
	}
	b.closeOne.Do(func() {
		b.mu.Lock()
		b.closed = true
		b.subs = make(map[uint64]*memorySubscription)
		b.mu.Unlock()
		close(b.done)
	})
	b.wg.Wait()
	return nil
}
