package configsync

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/configstate"
	"github.com/sjlit/opencc/internal/queue"
	"github.com/sjlit/opencc/internal/routing"
)

type fakeConfigLoader struct {
	mu        sync.Mutex
	snapshot  *configstate.ConfigSnapshot
	err       error
	loadCount int
}

func (f *fakeConfigLoader) LoadConfigSnapshot(context.Context) (*configstate.ConfigSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.loadCount++
	if f.err != nil {
		return nil, f.err
	}
	return f.snapshot, nil
}

type fakeQueueApplier struct {
	mu      sync.Mutex
	err     error
	gens    []uint64
	lastDef []queue.QueueDefinition
}

func (f *fakeQueueApplier) ReloadAll(_ context.Context, defs []queue.QueueDefinition, gen uint64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gens = append(f.gens, gen)
	f.lastDef = defs
	return f.err
}

type fakeGatewayApplier struct {
	mu      sync.Mutex
	desired uint64
	status  configstate.GatewayStatus
}

func (f *fakeGatewayApplier) SetDesired(gen uint64, _ []routing.Trunk) {
	f.mu.Lock()
	f.desired = gen
	f.status.DesiredGeneration = gen
	f.status.AppliedGeneration = gen
	f.status.Pending = false
	f.mu.Unlock()
}
func (f *fakeGatewayApplier) Status() configstate.GatewayStatus {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.status
}

func testConfigSnapshot(gen uint64) *configstate.ConfigSnapshot {
	snapshot := configstate.BuildSnapshot(configstate.SnapshotInput{})
	snapshot.Generation = gen
	return snapshot
}

func newTestConfigController(t *testing.T) (*ConfigController, *fakeConfigLoader, *fakeQueueApplier, *fakeGatewayApplier) {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	loader := &fakeConfigLoader{snapshot: testConfigSnapshot(0)}
	queues := &fakeQueueApplier{}
	gateways := &fakeGatewayApplier{}
	controller := NewConfigController(loader, logger, queues, gateways)
	return controller, loader, queues, gateways
}

func TestConfigControllerInitializeAndReconcile(t *testing.T) {
	controller, loader, queues, gateways := newTestConfigController(t)
	ctx := context.Background()
	if err := controller.Initialize(ctx); err != nil {
		t.Fatal(err)
	}
	if got := controller.Current().Generation; got != 1 {
		t.Fatalf("initial generation = %d, want 1", got)
	}
	if len(queues.gens) != 1 || queues.gens[0] != 1 {
		t.Fatalf("queue generations = %v, want [1]", queues.gens)
	}
	if gateways.desired != 1 {
		t.Fatalf("gateway desired generation = %d, want 1", gateways.desired)
	}
	status := controller.Status()
	if status.Pending || status.Generation != 1 || status.QueuesAppliedGeneration != 1 {
		t.Fatalf("unexpected initial status: %+v", status)
	}

	loader.snapshot = testConfigSnapshot(0)
	controller.Notify()
	// Run one reconcile directly to keep the test deterministic.
	if err := controller.reconcileOnce(ctx); err != nil {
		t.Fatal(err)
	}
	status = controller.Status()
	if status.Generation != 2 || status.RoutingGeneration != 2 || status.QueuesAppliedGeneration != 2 {
		t.Fatalf("unexpected reconciled status: %+v", status)
	}
	if len(queues.gens) != 2 || queues.gens[1] != 2 {
		t.Fatalf("queue generations = %v, want [1 2]", queues.gens)
	}
}

func TestConfigControllerRetriesAfterQueueFailure(t *testing.T) {
	controller, loader, queues, _ := newTestConfigController(t)
	ctx := context.Background()
	if err := controller.Initialize(ctx); err != nil {
		t.Fatal(err)
	}
	queues.err = errors.New("acd unavailable")
	loader.snapshot = testConfigSnapshot(0)
	if err := controller.reconcileOnce(ctx); err == nil {
		t.Fatal("expected queue apply failure")
	}
	status := controller.Status()
	if !status.Pending || status.LastError == "" {
		t.Fatalf("expected pending error status, got %+v", status)
	}
	if status.Generation != 2 || status.QueuesAppliedGeneration != 1 {
		t.Fatalf("unexpected generations after failure: %+v", status)
	}

	queues.err = nil
	if err := controller.reconcileOnce(ctx); err != nil {
		t.Fatal(err)
	}
	status = controller.Status()
	if status.Pending || status.LastError != "" || status.QueuesAppliedGeneration != 3 {
		t.Fatalf("unexpected status after recovery: %+v", status)
	}
}

func TestConfigControllerRunRetriesAndStops(t *testing.T) {
	controller, loader, _, _ := newTestConfigController(t)
	ctx := context.Background()
	if err := controller.Initialize(ctx); err != nil {
		t.Fatal(err)
	}
	loader.err = errors.New("database down")
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		controller.Run(runCtx)
		close(done)
	}()
	controller.Notify()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if controller.Status().ConsecutiveFailures > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if controller.Status().ConsecutiveFailures == 0 {
		t.Fatal("reconcile failure was not recorded")
	}
	loader.mu.Lock()
	loader.err = nil
	loader.mu.Unlock()
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("controller Run did not stop")
	}
}

func TestConfigControllerNotifySetsPendingImmediately(t *testing.T) {
	controller, _, _, _ := newTestConfigController(t)
	if err := controller.Initialize(context.Background()); err != nil {
		t.Fatal(err)
	}
	controller.Notify()
	if status := controller.Status(); !status.Pending {
		t.Fatalf("expected pending immediately after Notify, got %+v", status)
	}
}

func TestConfigControllerNotifyAndWaitRouting(t *testing.T) {
	controller, loader, _, _ := newTestConfigController(t)
	ctx := context.Background()
	if err := controller.Initialize(ctx); err != nil {
		t.Fatal(err)
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		controller.Run(runCtx)
		close(done)
	}()
	defer func() {
		cancel()
		<-done
	}()

	loader.mu.Lock()
	loader.snapshot = testConfigSnapshot(0)
	loader.mu.Unlock()
	waitCtx, waitCancel := context.WithTimeout(ctx, time.Second)
	defer waitCancel()
	controller.NotifyAndWaitRouting(waitCtx)
	if got := controller.Current().Generation; got != 2 {
		t.Fatalf("routing generation after wait = %d, want 2", got)
	}

	loader.mu.Lock()
	loader.err = errors.New("database down")
	loader.mu.Unlock()
	waitCtx2, waitCancel2 := context.WithTimeout(ctx, time.Second)
	defer waitCancel2()
	controller.NotifyAndWaitRouting(waitCtx2)
	status := controller.Status()
	if !status.Pending || status.LastError == "" {
		t.Fatalf("expected pending error after failed reconcile, got %+v", status)
	}
}
