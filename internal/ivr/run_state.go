package ivr

import (
	"context"
	"errors"
	"sync"
	"time"
)

// ErrRunNotFound is returned when a flow run does not exist.
var ErrRunNotFound = errors.New("flow run not found")

// RunStatus is the persisted lifecycle state of one flow execution.
type RunStatus string

const (
	RunRunning        RunStatus = "running"
	RunWaiting        RunStatus = "waiting"
	RunHandedOff      RunStatus = "handed_off"
	RunCompleted      RunStatus = "completed"
	RunFallbackFailed RunStatus = "fallback_failed"
	RunNoRoute        RunStatus = "no_route"
	RunMaxSteps       RunStatus = "max_steps"
	RunCanceled       RunStatus = "canceled"
	RunInterrupted    RunStatus = "interrupted"
)

// IsTerminal reports whether the run will never execute another node.
func (s RunStatus) IsTerminal() bool {
	switch s {
	case RunHandedOff, RunCompleted, RunFallbackFailed, RunNoRoute, RunMaxSteps, RunCanceled, RunInterrupted:
		return true
	default:
		return false
	}
}

// FlowRunFrame is one active subflow call frame. It is stored for
// observability and future resumption; the live call stack is owned by the
// actor.
type FlowRunFrame struct {
	FlowID      string            `json:"flow_id"`
	FlowVersion int               `json:"flow_version"`
	ReturnNode  string            `json:"return_node"`
	CurrentNode string            `json:"current_node,omitempty"`
	Variables   map[string]string `json:"variables,omitempty"`
	StartedAt   time.Time         `json:"started_at,omitempty"`
}

// FlowRun is the durable record of one call's flow execution. The live actor
// owns the execution; the record is checkpointed at node boundaries, waits and
// completion.
type FlowRun struct {
	ID          string            `json:"id"`
	Domain      string            `json:"domain"`
	Node        string            `json:"node"`
	CallID      string            `json:"call_id"`
	LegID       string            `json:"leg_id"`
	FlowID      string            `json:"flow_id"`
	FlowVersion int               `json:"flow_version"`
	Status      RunStatus         `json:"status"`
	CurrentNode string            `json:"current_node"`
	WaitKind    string            `json:"wait_kind,omitempty"`
	WaitData    string            `json:"wait_data,omitempty"`
	DeadlineAt  *time.Time        `json:"deadline_at,omitempty"`
	Variables   map[string]string `json:"variables,omitempty"`
	Frames      []FlowRunFrame    `json:"frames,omitempty"`
	EndReason   string            `json:"end_reason,omitempty"`
	DurationMs  int64             `json:"duration_ms,omitempty"`
	StartedAt   time.Time         `json:"started_at"`
	UpdatedAt   time.Time         `json:"updated_at"`
	EndedAt     *time.Time        `json:"ended_at,omitempty"`
}

func cloneFrames(frames []FlowRunFrame) []FlowRunFrame {
	if len(frames) == 0 {
		return nil
	}
	result := make([]FlowRunFrame, len(frames))
	for i, frame := range frames {
		result[i] = frame
		if frame.Variables != nil {
			result[i].Variables = make(map[string]string, len(frame.Variables))
			for key, value := range frame.Variables {
				result[i].Variables[key] = value
			}
		}
	}
	return result
}

// FlowRunStep is one node execution within a run.
type FlowRunStep struct {
	ID        string    `json:"id"`
	RunID     string    `json:"run_id"`
	Seq       int       `json:"seq"`
	NodeID    string    `json:"node_id"`
	Title     string    `json:"title,omitempty"`
	Runnable  string    `json:"runnable"`
	Arguments string    `json:"arguments,omitempty"`
	Result    string    `json:"result"`
	Error     string    `json:"error,omitempty"`
	StartedAt time.Time `json:"started_at"`
	EndedAt   time.Time `json:"ended_at"`
}

// FlowRunStat is one aggregate row grouped by flow/version/status.
type FlowRunStat struct {
	FlowID        string    `json:"flow_id"`
	FlowVersion   int       `json:"flow_version"`
	Status        RunStatus `json:"status"`
	Count         int64     `json:"count"`
	AvgDurationMs float64   `json:"avg_duration_ms"`
	MaxDurationMs int64     `json:"max_duration_ms"`
}

// FlowRunStatFilter narrows Stats.
type FlowRunStatFilter struct {
	Domain string
	FlowID string
	Status RunStatus
	From   time.Time
	To     time.Time
}

// FlowRunFilter narrows ListRuns. From/To form a half-open started_at range
// [From, To) when set.
type FlowRunFilter struct {
	Domain string
	CallID string
	FlowID string
	Status RunStatus
	From   time.Time
	To     time.Time
	Limit  int
	Offset int
}

// FlowRunStore persists flow runs and their node attempts.
type FlowRunStore interface {
	CreateRun(ctx context.Context, run *FlowRun) error
	UpdateRun(ctx context.Context, run *FlowRun) error
	GetRun(ctx context.Context, id string) (*FlowRun, error)
	LoadActiveRun(ctx context.Context, node, callID string) (*FlowRun, error)
	ListRuns(ctx context.Context, filter FlowRunFilter) ([]FlowRun, error)
	AppendStep(ctx context.Context, step *FlowRunStep) error
	ListSteps(ctx context.Context, runID string) ([]FlowRunStep, error)
	MarkInterrupted(ctx context.Context) error
}

// memoryRunStore is a small fallback used by unit tests and when no durable
// store is wired. Production always injects the database repository.
type memoryRunStore struct {
	mutex sync.Mutex
	runs  map[string]*FlowRun
	steps map[string][]FlowRunStep
}

func newMemoryRunStore() *memoryRunStore {
	return &memoryRunStore{runs: make(map[string]*FlowRun), steps: make(map[string][]FlowRunStep)}
}

func cloneRun(run *FlowRun) *FlowRun {
	if run == nil {
		return nil
	}
	copied := *run
	if run.Variables != nil {
		copied.Variables = make(map[string]string, len(run.Variables))
		for key, value := range run.Variables {
			copied.Variables[key] = value
		}
	}
	if run.Frames != nil {
		copied.Frames = make([]FlowRunFrame, len(run.Frames))
		for i, frame := range run.Frames {
			copied.Frames[i] = frame
			if frame.Variables != nil {
				copied.Frames[i].Variables = make(map[string]string, len(frame.Variables))
				for key, value := range frame.Variables {
					copied.Frames[i].Variables[key] = value
				}
			}
		}
	}
	if run.DeadlineAt != nil {
		deadline := *run.DeadlineAt
		copied.DeadlineAt = &deadline
	}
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

func (s *memoryRunStore) LoadActiveRun(_ context.Context, node, callID string) (*FlowRun, error) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	var latest *FlowRun
	for _, run := range s.runs {
		if run.Node != node || run.CallID != callID {
			continue
		}
		if latest == nil || run.StartedAt.After(latest.StartedAt) {
			latest = run
		}
	}
	if latest == nil {
		return nil, ErrRunNotFound
	}
	return cloneRun(latest), nil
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

func (s *memoryRunStore) AppendStep(_ context.Context, step *FlowRunStep) error {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	for _, existing := range s.steps[step.RunID] {
		if existing.ID == step.ID {
			return nil
		}
	}
	s.steps[step.RunID] = append(s.steps[step.RunID], *step)
	return nil
}

func (s *memoryRunStore) ListSteps(_ context.Context, runID string) ([]FlowRunStep, error) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return append([]FlowRunStep(nil), s.steps[runID]...), nil
}

func (s *memoryRunStore) MarkInterrupted(_ context.Context) error {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	now := time.Now()
	for _, run := range s.runs {
		if run.Status == RunRunning || run.Status == RunWaiting {
			run.Status = RunInterrupted
			run.EndReason = "process_restart"
			run.UpdatedAt = now
			run.EndedAt = &now
		}
	}
	return nil
}
