package acd

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"
)

type reloadProvider struct {
	fail bool
	def  QueueDefinition
}

func (p *reloadProvider) LoadQueue(context.Context, string, string) (*QueueDefinition, error) {
	if p.fail {
		return nil, errors.New("database is down")
	}
	def := p.def
	return &def, nil
}

func (p *reloadProvider) ListQueues(context.Context, string) ([]QueueDefinition, error) {
	return nil, nil
}

func TestReloadQueueRetriesAfterFailure(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	provider := &reloadProvider{fail: true, def: QueueDefinition{
		Domain: "example.com", Name: "support", Enabled: false,
	}}
	m := &manager{
		ctx:         context.Background(),
		logger:      logger,
		provider:    provider,
		queues:      make(map[queueKey]*queueState),
		waiters:     make(map[uint64]*waiter),
		dirtyQueues: make(map[queueKey]queueReloadState),
	}
	qk := queueKey{Domain: "example.com", Name: "support"}

	if err := m.ReloadQueue(context.Background(), qk.Domain, qk.Name); err == nil {
		t.Fatal("expected the first reload to fail")
	}
	m.reloadMutex.Lock()
	state, ok := m.dirtyQueues[qk]
	if !ok {
		m.reloadMutex.Unlock()
		t.Fatal("failed reload was not recorded")
	}
	state.next = time.Now().Add(-time.Second)
	m.dirtyQueues[qk] = state
	m.reloadMutex.Unlock()

	provider.fail = false
	m.retryDirtyQueues()

	m.reloadMutex.Lock()
	_, stillDirty := m.dirtyQueues[qk]
	m.reloadMutex.Unlock()
	if stillDirty {
		t.Fatal("successful retry left the queue dirty")
	}
	m.mutex.Lock()
	def := m.queues[qk]
	m.mutex.Unlock()
	if def == nil || def.def == nil || def.def.Name != "support" {
		t.Fatalf("queue definition was not loaded: %+v", def)
	}
}
