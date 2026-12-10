package ivr

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"testing"
)

type fakeFlowProvider struct {
	mutex   sync.Mutex
	version int
	loads   int
}

func (p *fakeFlowProvider) LoadFlow(_ context.Context, domain, flowID string, _ int) (*Flow, error) {
	p.mutex.Lock()
	defer p.mutex.Unlock()
	p.loads++
	return &Flow{
		ID:      flowID,
		Domain:  domain,
		Name:    "test",
		Version: p.version,
		Start:   "start",
		Nodes: []Node{{
			ID:       "start",
			Runnable: "start",
		}},
	}, nil
}

func (p *fakeFlowProvider) setVersion(version int) {
	p.mutex.Lock()
	p.version = version
	p.mutex.Unlock()
}

func (p *fakeFlowProvider) loadCount() int {
	p.mutex.Lock()
	defer p.mutex.Unlock()
	return p.loads
}

func testManagerLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestManagerInvalidateFlowReloadsLatest(t *testing.T) {
	provider := &fakeFlowProvider{version: 1}
	manager := NewManager(context.Background(), nil, nil, testManagerLogger(),
		WithFlowProvider(provider), WithDefaultDomain("example.com"))
	defer manager.Close()

	flow, err := manager.loadFlow("example.com", "support", 0)
	if err != nil {
		t.Fatal(err)
	}
	if flow.Version != 1 {
		t.Fatalf("version = %d, want 1", flow.Version)
	}
	provider.setVersion(2)
	flow, err = manager.loadFlow("example.com", "support", 0)
	if err != nil {
		t.Fatal(err)
	}
	if flow.Version != 1 {
		t.Fatalf("cached version = %d, want 1", flow.Version)
	}
	if loads := provider.loadCount(); loads != 1 {
		t.Fatalf("provider loads = %d, want 1", loads)
	}

	manager.InvalidateFlow("example.com", "support")
	flow, err = manager.loadFlow("example.com", "support", 0)
	if err != nil {
		t.Fatal(err)
	}
	if flow.Version != 2 {
		t.Fatalf("reloaded version = %d, want 2", flow.Version)
	}
	if loads := provider.loadCount(); loads != 2 {
		t.Fatalf("provider loads = %d, want 2", loads)
	}
}

func TestManagerInvalidateDomain(t *testing.T) {
	provider := &fakeFlowProvider{version: 1}
	manager := NewManager(context.Background(), nil, nil, testManagerLogger(),
		WithFlowProvider(provider), WithDefaultDomain("example.com"))
	defer manager.Close()

	if _, err := manager.loadFlow("example.com", "one", 0); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.loadFlow("example.com", "two", 0); err != nil {
		t.Fatal(err)
	}
	manager.InvalidateDomain("example.com")
	if _, err := manager.loadFlow("example.com", "one", 0); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.loadFlow("example.com", "two", 0); err != nil {
		t.Fatal(err)
	}
	if loads := provider.loadCount(); loads != 4 {
		t.Fatalf("provider loads = %d, want 4", loads)
	}
}

func TestManagerInvalidateDefaultFlowAcrossDomains(t *testing.T) {
	provider := &fakeFlowProvider{version: 1}
	manager := NewManager(context.Background(), nil, nil, testManagerLogger(),
		WithFlowProvider(provider), WithDefaultDomain("example.com"))
	defer manager.Close()

	if _, err := manager.loadFlow("example.com", "default", 0); err != nil {
		t.Fatal(err)
	}
	manager.InvalidateFlow("default", "default")
	if _, err := manager.loadFlow("example.com", "default", 0); err != nil {
		t.Fatal(err)
	}
	if loads := provider.loadCount(); loads != 2 {
		t.Fatalf("provider loads = %d, want 2", loads)
	}
}
