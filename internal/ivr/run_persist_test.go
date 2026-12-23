package ivr

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

type flakyRunStore struct {
	*memoryRunStore
	mutex    sync.Mutex
	failRuns int
}

func (s *flakyRunStore) UpdateRun(ctx context.Context, run *FlowRun) error {
	s.mutex.Lock()
	if s.failRuns > 0 {
		s.failRuns--
		s.mutex.Unlock()
		return errors.New("database down")
	}
	s.mutex.Unlock()
	return s.memoryRunStore.UpdateRun(ctx, run)
}

func TestFlowRunWritesAreRetriedAfterStoreFailure(t *testing.T) {
	store := &flakyRunStore{memoryRunStore: newMemoryRunStore(), failRuns: 1}
	h := newFlowHarness(t, WithFlowRunStore(store))
	flow := mustCompile(t, playbackFlow)
	h.call(flow)
	h.awaitApp("playback spec/a.wav")
	h.playbackDone()
	h.awaitApp("playback spec/b.wav")
	h.playbackDone()
	assertResults(t, h, "a:@success b:@success bye:@hangup")

	waitFor(t, 5*time.Second, func() bool {
		runs, err := store.ListRuns(context.Background(), FlowRunFilter{CallID: testCallID})
		if err != nil || len(runs) != 1 || runs[0].Status != RunCompleted {
			return false
		}
		return true
	})
	if steps := h.flowSteps(); len(steps) != 3 {
		t.Fatalf("flow steps = %d, want 3", len(steps))
	}
}

type blockingRunStore struct {
	*memoryRunStore
	gate chan struct{}
}

func (s *blockingRunStore) UpdateRun(ctx context.Context, run *FlowRun) error {
	<-s.gate
	return s.memoryRunStore.UpdateRun(ctx, run)
}

func TestSlowRunStoreDoesNotBlockTheActor(t *testing.T) {
	gate := make(chan struct{})
	store := &blockingRunStore{memoryRunStore: newMemoryRunStore(), gate: gate}
	h := newFlowHarness(t, WithFlowRunStore(store))
	h.call(mustCompile(t, playbackFlow))
	h.awaitApp("playback spec/a.wav")
	h.playbackDone()
	// The writer is blocked in the store, but the flow must reach the next
	// node and answer the caller without waiting for persistence.
	h.awaitApp("playback spec/b.wav")
	h.playbackDone()
	h.awaitAPI(hangupCommand("NORMAL_CLEARING"))
	assertResults(t, h, "a:@success b:@success bye:@hangup")
	close(gate)
	waitFor(t, 5*time.Second, func() bool {
		runs, err := store.ListRuns(context.Background(), FlowRunFilter{CallID: testCallID})
		if err != nil || len(runs) != 1 || runs[0].Status != RunCompleted {
			return false
		}
		return true
	})
	if steps := h.flowSteps(); len(steps) != 3 {
		t.Fatalf("flow steps = %d, want 3", len(steps))
	}
}

type countingFailStore struct {
	*memoryRunStore
	mutex    sync.Mutex
	attempts int
	fail     bool
}

func (s *countingFailStore) UpdateRun(ctx context.Context, run *FlowRun) error {
	s.mutex.Lock()
	s.attempts++
	fail := s.fail
	s.mutex.Unlock()
	if fail {
		return errors.New("database down")
	}
	return s.memoryRunStore.UpdateRun(ctx, run)
}

func (s *countingFailStore) attemptCount() int {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return s.attempts
}

func (s *countingFailStore) setFail(fail bool) {
	s.mutex.Lock()
	s.fail = fail
	s.mutex.Unlock()
}

func TestRunWriterBackoffIgnoresEnqueueWake(t *testing.T) {
	swap(t, &runRetryInitialBackoff, time.Second)
	swap(t, &runRetryMaxBackoff, time.Second)
	store := &countingFailStore{memoryRunStore: newMemoryRunStore(), fail: true}
	writer := newRunWriter(store, testManagerLogger())
	defer func() {
		store.setFail(false)
		writer.close(2 * time.Second)
	}()
	now := time.Now()
	writer.enqueueRun(&FlowRun{ID: "run-1", StartedAt: now, UpdatedAt: now})
	waitFor(t, 3*time.Second, func() bool { return store.attemptCount() >= 1 })
	// A new enqueue while the writer is in its retry backoff must not trigger
	// an immediate retry.
	writer.enqueueRun(&FlowRun{ID: "run-2", StartedAt: now, UpdatedAt: now})
	time.Sleep(100 * time.Millisecond)
	if got := store.attemptCount(); got != 1 {
		t.Fatalf("attempts while backing off = %d, want 1", got)
	}
	store.setFail(false)
	writer.close(2 * time.Second)
	runs, err := store.ListRuns(context.Background(), FlowRunFilter{})
	if err != nil || len(runs) != 2 {
		t.Fatalf("runs after close = %+v, err=%v", runs, err)
	}
}

func TestRunWriterReplaysTerminalSummaryFromSpool(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	terminal := &FlowRun{
		ID: "run-spool", Domain: testDomain, Node: "fs1", CallID: testCallID,
		FlowID: "t", FlowVersion: 1, Status: RunHandedOff, CurrentNode: "q",
		EndReason: "handoff", StartedAt: now, UpdatedAt: now, EndedAt: &now,
	}
	failing := &countingFailStore{memoryRunStore: newMemoryRunStore(), fail: true}
	first := newRunWriter(failing, testManagerLogger(), dir)
	first.enqueueRun(terminal)
	waitFor(t, 3*time.Second, func() bool { return failing.attemptCount() >= 1 })
	first.close(50 * time.Millisecond)

	working := &countingFailStore{memoryRunStore: newMemoryRunStore()}
	second := newRunWriter(working, testManagerLogger(), dir)
	second.start()
	defer second.close(time.Second)
	waitFor(t, 3*time.Second, func() bool {
		runs, err := working.ListRuns(context.Background(), FlowRunFilter{CallID: testCallID})
		return err == nil && len(runs) == 1 && runs[0].Status == RunHandedOff && runs[0].EndReason == "handoff"
	})
}
