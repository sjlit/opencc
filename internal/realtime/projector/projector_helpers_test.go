package projector

import (
	"sync"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/realtime/schema"
)

type stateBatch struct {
	domain    string
	eventType string
	changes   []schema.StateChange
}

type captureStateSink struct {
	mu      sync.Mutex
	batches []stateBatch
}

func (s *captureStateSink) ApplyState(domain, eventType string, changes []schema.StateChange) {
	s.mu.Lock()
	copied := make([]schema.StateChange, len(changes))
	copy(copied, changes)
	s.batches = append(s.batches, stateBatch{domain: domain, eventType: eventType, changes: copied})
	s.mu.Unlock()
}

func (s *captureStateSink) take() []stateBatch {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.batches
	s.batches = nil
	return out
}

func waitForBatch(t *testing.T, sink *captureStateSink, timeout time.Duration) stateBatch {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		batches := sink.take()
		if len(batches) > 0 {
			if len(batches) > 1 {
				t.Fatalf("expected one batch, got %+v", batches)
			}
			return batches[0]
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out waiting for state batch")
	return stateBatch{}
}
