package source

import (
	"context"
	"encoding/json"
	"log/slog"
	"reflect"
	"sort"
	"time"

	acdmodel "github.com/sjlit/opencc/internal/acd/model"
	"github.com/sjlit/opencc/internal/events"
)

// WaitingCallsSource provides the current queued waiters of a domain.
// *acd.Manager returned by acd.NewManager implements it.
type WaitingCallsSource interface {
	WaitingCalls(ctx context.Context, domain string) ([]acdmodel.WaitingCall, error)
}

// QueueWaitingProjectorOptions configures QueueWaitingProjector.
type QueueWaitingProjectorOptions struct {
	Domains []string
	Source  WaitingCallsSource
	Sink    events.StateSink
	Logger  *slog.Logger
}

// QueueWaitingProjector projects ACD waiting lists into versioned
// queue.waiting.changed batches. The ACD actor triggers refreshes at every
// waiting transition; there is no polling ticker.
type QueueWaitingProjector struct {
	domains []string
	source  WaitingCallsSource
	sink    events.StateSink
	logger  *slog.Logger
	signal  *refreshSignal
	states  map[string]map[string]events.QueueWaitingCall
	retries map[string]int
}

func NewQueueWaitingProjector(opts QueueWaitingProjectorOptions) *QueueWaitingProjector {
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	return &QueueWaitingProjector{
		domains: normalizeDomains(opts.Domains),
		source:  opts.Source,
		sink:    opts.Sink,
		logger:  opts.Logger,
		signal:  newRefreshSignal(),
		states:  make(map[string]map[string]events.QueueWaitingCall),
		retries: make(map[string]int),
	}
}

func (w *QueueWaitingProjector) Init(ctx context.Context) {
	if w == nil {
		return
	}
	for _, domain := range w.domains {
		w.refresh(ctx, domain)
	}
}

func (w *QueueWaitingProjector) Run(ctx context.Context) {
	if w == nil {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-w.signal.wait():
			_, domains := w.signal.take(w.domains)
			for _, domain := range domains {
				if ctx.Err() != nil {
					return
				}
				w.refresh(ctx, domain)
			}
		}
	}
}

// NotifyWaitingChanged tells the projector that one domain's waiting list
// changed. It is safe to call from the ACD actor goroutine.
func (w *QueueWaitingProjector) NotifyWaitingChanged(domain string) {
	if w == nil {
		return
	}
	w.signal.notify(domain)
}

func (w *QueueWaitingProjector) refresh(ctx context.Context, domain string) {
	if w.source == nil || w.sink == nil {
		return
	}
	queryCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	waiters, err := w.source.WaitingCalls(queryCtx, domain)
	if err != nil {
		if w.logger != nil {
			w.logger.Warn("queue waiting refresh failed", "domain", domain, "error", err)
		}
		w.scheduleRetry(domain)
		return
	}
	delete(w.retries, domain)
	next := make(map[string]events.QueueWaitingCall, len(waiters))
	for _, waiter := range waiters {
		if waiter.CallID == "" {
			continue
		}
		next[waiter.CallID] = events.QueueWaitingCall{
			CallID:         waiter.CallID,
			Node:           waiter.Node,
			QueueAttemptID: waiter.QueueAttemptID,
			QueueName:      waiter.QueueName,
			Caller:         waiter.Caller,
			Callee:         waiter.Callee,
			Direction:      waiter.Direction,
			EnqueuedAt:     waiter.EnqueuedAt,
			MaxWaitSeconds: int64(waiter.MaxWait / time.Second),
		}
	}
	prev := w.states[domain]
	ids := make(map[string]struct{}, len(next)+len(prev))
	for id := range next {
		ids[id] = struct{}{}
	}
	for id := range prev {
		ids[id] = struct{}{}
	}
	sorted := make([]string, 0, len(ids))
	for id := range ids {
		sorted = append(sorted, id)
	}
	sort.Strings(sorted)
	changes := make([]events.StateChange, 0)
	for _, id := range sorted {
		newItem, hasNew := next[id]
		oldItem, hadOld := prev[id]
		switch {
		case hasNew && hadOld:
			if reflect.DeepEqual(oldItem, newItem) {
				continue
			}
			changes = append(changes, queueWaitingUpsert(newItem))
		case hasNew:
			changes = append(changes, queueWaitingUpsert(newItem))
		case hadOld:
			changes = append(changes, events.StateChange{
				Action:     events.ActionRemove,
				Key:        id,
				CallID:     id,
				QueueNames: []string{oldItem.QueueName},
			})
		}
	}
	w.states[domain] = next
	if len(changes) == 0 {
		return
	}
	w.sink.ApplyState(domain, events.TypeQueueWaiting, changes)
}

func (w *QueueWaitingProjector) scheduleRetry(domain string) {
	attempt := w.retries[domain] + 1
	w.retries[domain] = attempt
	delay := 5 * time.Second
	for i := 1; i < attempt && delay < 30*time.Second; i++ {
		delay *= 2
		if delay > 30*time.Second {
			delay = 30 * time.Second
		}
	}
	time.AfterFunc(delay, func() { w.NotifyWaitingChanged(domain) })
}

func queueWaitingUpsert(item events.QueueWaitingCall) events.StateChange {
	raw, _ := json.Marshal(item)
	return events.StateChange{
		Action:     events.ActionUpsert,
		Key:        item.CallID,
		Item:       raw,
		CallID:     item.CallID,
		QueueNames: []string{item.QueueName},
	}
}
