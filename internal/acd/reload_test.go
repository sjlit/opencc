package acd

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/telephony"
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

func TestReloadQueueRetriesAfterFailure(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	provider := &reloadProvider{fail: true, def: QueueDefinition{
		Domain: "example.com", Name: "support", Enabled: false,
	}}
	calls := telephony.NewManager(context.Background(), logger, telephony.ManagerOptions{DefaultDomain: "example.com"})
	defer calls.Close()
	m := NewManager(context.Background(), calls, nil, logger, WithQueueProvider(provider)).(*manager)
	defer m.Close()
	qk := queueKey{Domain: "example.com", Name: "support"}

	if err := m.ReloadQueue(context.Background(), qk.Domain, qk.Name); err == nil {
		t.Fatal("expected the first reload to fail")
	}
	// The failed reload must not have loaded anything into memory.
	if _, err := m.QueueState(context.Background(), qk.Domain, qk.Name); !errors.Is(err, ErrQueueNotFound) {
		t.Fatalf("QueueState error = %v, want ErrQueueNotFound", err)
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
	// Observed through the public API: the (disabled) definition is loaded.
	state2, err := m.QueueState(context.Background(), qk.Domain, qk.Name)
	if err != nil {
		t.Fatalf("QueueState after retry: %v", err)
	}
	if state2.Enabled || state2.Name != "support" {
		t.Fatalf("unexpected queue state after retry: %+v", state2)
	}
}
