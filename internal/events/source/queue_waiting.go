package source

import (
	"context"
	"log/slog"
	"reflect"
	"sort"
	"sync"
	"time"

	"github.com/sjlit/opencc/internal/acd"
	"github.com/sjlit/opencc/internal/events"
)

// WaitingCallsSource provides the current queued waiters of a domain.
// *acd.Manager returned by acd.NewManager implements it.
type WaitingCallsSource interface {
	WaitingCalls(ctx context.Context, domain string) ([]acd.WaitingCall, error)
}

// QueueWaitingWatcherOptions configures QueueWaitingWatcher.
type QueueWaitingWatcherOptions struct {
	Domains   []string
	Source    WaitingCallsSource
	Publisher events.Publisher
	Logger    *slog.Logger
	Interval  time.Duration
}

// QueueWaitingWatcher polls ACD waiting queues, diffs them against the
// previous snapshot and publishes queue.waiting.changed upsert/remove events.
// It also serves the initial snapshot for queue.waiting.changed subscriptions.
type QueueWaitingWatcher struct {
	domains   []string
	source    WaitingCallsSource
	publisher events.Publisher
	logger    *slog.Logger
	interval  time.Duration

	mu          sync.Mutex
	states      map[string]map[string]events.QueueWaitingCall
	revisions   map[string]uint64
	initialized map[string]bool
}

func NewQueueWaitingWatcher(opts QueueWaitingWatcherOptions) *QueueWaitingWatcher {
	interval := opts.Interval
	if interval <= 0 {
		interval = defaultSourceInterval
	}
	return &QueueWaitingWatcher{
		domains:     normalizeDomains(opts.Domains),
		source:      opts.Source,
		publisher:   opts.Publisher,
		logger:      opts.Logger,
		interval:    interval,
		states:      make(map[string]map[string]events.QueueWaitingCall),
		revisions:   make(map[string]uint64),
		initialized: make(map[string]bool),
	}
}

// Init seeds the waiting snapshot without publishing events. Call it before
// serving push subscriptions.
func (w *QueueWaitingWatcher) Init(ctx context.Context) {
	if w == nil {
		return
	}
	for _, domain := range w.domains {
		items, err := w.fetch(ctx, domain)
		if err != nil {
			if w.logger != nil {
				w.logger.Warn("queue waiting initial snapshot failed", "domain", domain, "error", err)
			}
			w.mu.Lock()
			if w.states[domain] == nil {
				w.states[domain] = make(map[string]events.QueueWaitingCall)
			}
			w.initialized[domain] = true
			w.mu.Unlock()
			continue
		}
		w.apply(domain, items, false)
	}
}

// Run polls waiting queues until ctx is cancelled.
func (w *QueueWaitingWatcher) Run(ctx context.Context) {
	if w == nil {
		return
	}
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			w.tick(ctx)
		}
	}
}

func (w *QueueWaitingWatcher) tick(ctx context.Context) {
	for _, domain := range w.domains {
		if ctx.Err() != nil {
			return
		}
		items, err := w.fetch(ctx, domain)
		if err != nil {
			if w.logger != nil {
				w.logger.Warn("queue waiting poll failed", "domain", domain, "error", err)
			}
			continue
		}
		w.apply(domain, items, true)
	}
}

func (w *QueueWaitingWatcher) fetch(ctx context.Context, domain string) ([]events.QueueWaitingCall, error) {
	if w.source == nil {
		return nil, nil
	}
	waiters, err := w.source.WaitingCalls(ctx, domain)
	if err != nil {
		return nil, err
	}
	items := make([]events.QueueWaitingCall, 0, len(waiters))
	for _, waiter := range waiters {
		items = append(items, events.QueueWaitingCall{
			CallID:         waiter.CallID,
			Node:           waiter.Node,
			QueueAttemptID: waiter.QueueAttemptID,
			QueueName:      waiter.QueueName,
			Caller:         waiter.Caller,
			Callee:         waiter.Callee,
			Direction:      waiter.Direction,
			EnqueuedAt:     waiter.EnqueuedAt,
			MaxWaitSeconds: int64(waiter.MaxWait / time.Second),
		})
	}
	return items, nil
}

func (w *QueueWaitingWatcher) apply(domain string, fetched []events.QueueWaitingCall, publish bool) {
	next := make(map[string]events.QueueWaitingCall, len(fetched))
	for _, item := range fetched {
		if item.CallID == "" {
			continue
		}
		next[item.CallID] = item
	}

	w.mu.Lock()
	initialized := w.initialized[domain]
	prev := w.states[domain]
	w.mu.Unlock()

	var upserts []events.QueueWaitingCall
	var removes []events.QueueWaitingChange
	if !initialized {
		w.mu.Lock()
		w.states[domain] = next
		if _, ok := w.revisions[domain]; !ok {
			w.revisions[domain] = 0
		}
		w.initialized[domain] = true
		w.mu.Unlock()
		return
	}
	for id, item := range next {
		old, ok := prev[id]
		if ok && reflect.DeepEqual(old, item) {
			continue
		}
		upserts = append(upserts, item)
	}
	for id, old := range prev {
		if _, ok := next[id]; !ok {
			removes = append(removes, events.QueueWaitingChange{
				Action:    events.ActionRemove,
				Key:       id,
				CallID:    id,
				QueueName: old.QueueName,
			})
		}
	}
	if len(upserts) == 0 && len(removes) == 0 {
		return
	}
	sort.Slice(upserts, func(i, j int) bool {
		if upserts[i].QueueName != upserts[j].QueueName {
			return upserts[i].QueueName < upserts[j].QueueName
		}
		if !upserts[i].EnqueuedAt.Equal(upserts[j].EnqueuedAt) {
			return upserts[i].EnqueuedAt.Before(upserts[j].EnqueuedAt)
		}
		return upserts[i].CallID < upserts[j].CallID
	})
	sort.Slice(removes, func(i, j int) bool { return removes[i].CallID < removes[j].CallID })

	var revision uint64
	w.mu.Lock()
	revision = w.revisions[domain] + 1
	w.revisions[domain] = revision
	w.states[domain] = next
	w.mu.Unlock()

	if !publish {
		return
	}
	// Queue waiting removal changes were collected before the revision was
	// known; publish them first in deterministic order, then upserts.
	if w.publisher != nil {
		for i := range removes {
			removes[i].Revision = revision
			event, err := events.NewEvent(events.TypeQueueWaiting, domain, removes[i])
			if err == nil {
				if err := w.publisher.Publish(context.Background(), event); err != nil && w.logger != nil {
					w.logger.Debug("publish queue.waiting.changed remove failed", "error", err)
				}
			}
		}
		for i := range upserts {
			item := upserts[i]
			payload := events.QueueWaitingChange{
				Action:    events.ActionUpsert,
				Key:       item.CallID,
				CallID:    item.CallID,
				QueueName: item.QueueName,
				Revision:  revision,
				Item:      &item,
			}
			event, err := events.NewEvent(events.TypeQueueWaiting, domain, payload)
			if err == nil {
				if err := w.publisher.Publish(context.Background(), event); err != nil && w.logger != nil {
					w.logger.Debug("publish queue.waiting.changed upsert failed", "error", err)
				}
			}
		}
	}
}

// Snapshot returns matching waiting calls and the domain revision.
func (w *QueueWaitingWatcher) Snapshot(domain string, filter events.Filter) ([]events.QueueWaitingCall, uint64) {
	if w == nil {
		return nil, 0
	}
	domain = normalizeDomain(domain)
	w.mu.Lock()
	defer w.mu.Unlock()
	items := make([]events.QueueWaitingCall, 0, len(w.states[domain]))
	for _, item := range w.states[domain] {
		if !filter.MatchQueue(item.QueueName) {
			continue
		}
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].QueueName != items[j].QueueName {
			return items[i].QueueName < items[j].QueueName
		}
		if !items[i].EnqueuedAt.Equal(items[j].EnqueuedAt) {
			return items[i].EnqueuedAt.Before(items[j].EnqueuedAt)
		}
		return items[i].CallID < items[j].CallID
	})
	return items, w.revisions[domain]
}
