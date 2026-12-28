package ivr

import (
	"context"
	"errors"
	"sync"
	"time"
)

// FlowRunStore persists flow run summaries. Node execution facts are written
// through cdr.FlowSink into flow_run_steps.
type FlowRunStore interface {
	CreateRun(ctx context.Context, run *FlowRun) error
	UpdateRun(ctx context.Context, run *FlowRun) error
	GetRun(ctx context.Context, id string) (*FlowRun, error)
	ListRuns(ctx context.Context, filter FlowRunFilter) ([]FlowRun, error)
	ListSteps(ctx context.Context, runID string) ([]FlowRunStep, error)
	MarkInterrupted(ctx context.Context) error
}

// memoryRunStore is a small fallback used by unit tests and when no durable
// store is wired. Production always injects the database repository.
type memoryRunStore struct {
	mutex sync.Mutex
	runs  map[string]*FlowRun
}

func newMemoryRunStore() *memoryRunStore {
	return &memoryRunStore{runs: make(map[string]*FlowRun)}
}

func cloneRun(run *FlowRun) *FlowRun {
	if run == nil {
		return nil
	}
	copied := *run
	if run.EndedAt != nil {
		ended := *run.EndedAt
		copied.EndedAt = &ended
	}
	return &copied
}

func (s *memoryRunStore) CreateRun(_ context.Context, run *FlowRun) error {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if _, exists := s.runs[run.ID]; exists {
		return errors.New("flow run already exists")
	}
	s.runs[run.ID] = cloneRun(run)
	return nil
}

func (s *memoryRunStore) UpdateRun(_ context.Context, run *FlowRun) error {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	existing, exists := s.runs[run.ID]
	if !exists {
		return ErrRunNotFound
	}
	if existing.Status.IsTerminal() {
		return nil
	}
	if existing.UpdatedAt.After(run.UpdatedAt) {
		return nil
	}
	s.runs[run.ID] = cloneRun(run)
	return nil
}

func (s *memoryRunStore) GetRun(_ context.Context, id string) (*FlowRun, error) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	run, ok := s.runs[id]
	if !ok {
		return nil, ErrRunNotFound
	}
	return cloneRun(run), nil
}

func (s *memoryRunStore) ListRuns(_ context.Context, filter FlowRunFilter) ([]FlowRun, error) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	result := make([]FlowRun, 0)
	for _, run := range s.runs {
		if filter.Domain != "" && run.Domain != filter.Domain {
			continue
		}
		if filter.CallID != "" && run.CallID != filter.CallID {
			continue
		}
		if filter.FlowID != "" && run.FlowID != filter.FlowID {
			continue
		}
		if filter.Status != "" && run.Status != filter.Status {
			continue
		}
		if !filter.From.IsZero() && run.StartedAt.Before(filter.From) {
			continue
		}
		if !filter.To.IsZero() && !run.StartedAt.Before(filter.To) {
			continue
		}
		result = append(result, *cloneRun(run))
	}
	if filter.Limit > 0 && len(result) > filter.Limit {
		result = result[:filter.Limit]
	}
	return result, nil
}

func (s *memoryRunStore) ListSteps(_ context.Context, _ string) ([]FlowRunStep, error) {
	return nil, nil
}

func (s *memoryRunStore) MarkInterrupted(_ context.Context) error {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	now := time.Now()
	for _, run := range s.runs {
		if run.Status == RunRunning {
			run.Status = RunInterrupted
			run.EndReason = "process_restart"
			run.UpdatedAt = now
			run.EndedAt = &now
		}
	}
	return nil
}
