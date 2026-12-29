package directory

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"
	"time"

	"github.com/sjlit/opencc/internal/realtime/schema"
)

type pendingDirectoryChange struct {
	change DirectoryChange
	seq    uint64
}

// DirectoryProjector adapts schema.StateSink batches into DirectoryStore
// writes. ApplyState only records the latest change per key and never blocks
// on storage; Run flushes coalesced batches in the background.
type DirectoryProjector struct {
	store  DirectoryStore
	logger *slog.Logger

	mu      sync.Mutex
	pending map[string]pendingDirectoryChange
	seq     uint64
	wake    chan struct{}
}

func NewDirectoryProjector(store DirectoryStore, logger *slog.Logger) *DirectoryProjector {
	if logger == nil {
		logger = slog.Default()
	}
	return &DirectoryProjector{
		store:   store,
		logger:  logger,
		pending: make(map[string]pendingDirectoryChange),
		wake:    make(chan struct{}, 1),
	}
}

// ApplyState implements schema.StateSink.
func (p *DirectoryProjector) ApplyState(domain, eventType string, changes []schema.StateChange) {
	if p == nil || p.store == nil || len(changes) == 0 {
		return
	}
	p.mu.Lock()
	for _, change := range changes {
		if change.Key == "" {
			continue
		}
		item := DirectoryChange{
			Kind:   eventType,
			Domain: domain,
			Key:    change.Key,
			Remove: change.Action == schema.ActionRemove,
		}
		if !item.Remove {
			item.Item = append(json.RawMessage(nil), change.Item...)
		}
		p.seq++
		p.pending[item.Kind+"\x00"+item.Domain+"\x00"+item.Key] = pendingDirectoryChange{
			change: item,
			seq:    p.seq,
		}
	}
	p.mu.Unlock()
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

func (p *DirectoryProjector) takePending() map[string]pendingDirectoryChange {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.pending) == 0 {
		return nil
	}
	pending := p.pending
	p.pending = make(map[string]pendingDirectoryChange)
	return pending
}

func (p *DirectoryProjector) requeueFailed(failed map[string]pendingDirectoryChange) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for key, item := range failed {
		if current, ok := p.pending[key]; ok && current.seq > item.seq {
			continue
		}
		p.pending[key] = item
	}
}

// Run flushes directory changes until ctx is cancelled.
func (p *DirectoryProjector) Run(ctx context.Context) {
	if p == nil || p.store == nil {
		return
	}
	const retryDelay = 500 * time.Millisecond
	timer := time.NewTimer(time.Hour)
	if !timer.Stop() {
		<-timer.C
	}
	defer timer.Stop()
	retrying := false
	for {
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		var timerC <-chan time.Time
		if retrying {
			timer.Reset(retryDelay)
			timerC = timer.C
		}
		select {
		case <-ctx.Done():
			return
		case <-p.wake:
			retrying = false
		case <-timerC:
			retrying = false
		}
		for {
			pending := p.takePending()
			if len(pending) == 0 {
				break
			}
			changes := make([]DirectoryChange, 0, len(pending))
			for _, item := range pending {
				changes = append(changes, item.change)
			}
			applyCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			err := p.store.Apply(applyCtx, changes)
			cancel()
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				p.logger.Warn("directory state flush failed", "count", len(changes), "error", err)
				p.requeueFailed(pending)
				retrying = true
				break
			}
		}
	}
}
