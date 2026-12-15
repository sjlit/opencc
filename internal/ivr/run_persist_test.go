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
	mutex     sync.Mutex
	failRuns  int
	failSteps int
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

func (s *flakyRunStore) AppendStep(ctx context.Context, step *FlowRunStep) error {
	s.mutex.Lock()
	if s.failSteps > 0 {
		s.failSteps--
		s.mutex.Unlock()
		return errors.New("database down")
	}
	s.mutex.Unlock()
	return s.memoryRunStore.AppendStep(ctx, step)
}

func TestFlowRunWritesAreRetriedAfterStoreFailure(t *testing.T) {
	store := &flakyRunStore{memoryRunStore: newMemoryRunStore(), failRuns: 1, failSteps: 1}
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
		steps, err := store.ListSteps(context.Background(), runs[0].ID)
		return err == nil && len(steps) == 3
	})
}
