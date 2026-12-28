package flow

import (
	"errors"
	"time"
)

// ErrRunNotFound is returned when a flow run does not exist.
var ErrRunNotFound = errors.New("flow run not found")

// RunStatus is the persisted lifecycle state of one flow execution.
type RunStatus string

const (
	RunRunning        RunStatus = "running"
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

// FlowRun is the persisted observability summary of one flow execution. The
// live actor owns execution state; this record never carries resumable
// runtime state or variables.
type FlowRun struct {
	ID          string     `json:"id"`
	Domain      string     `json:"domain"`
	Node        string     `json:"node"`
	CallID      string     `json:"call_id"`
	LegID       string     `json:"leg_id"`
	FlowID      string     `json:"flow_id"`
	FlowVersion int        `json:"flow_version"`
	Status      RunStatus  `json:"status"`
	CurrentNode string     `json:"current_node"`
	EndReason   string     `json:"end_reason,omitempty"`
	DurationMs  int64      `json:"duration_ms,omitempty"`
	StartedAt   time.Time  `json:"started_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	EndedAt     *time.Time `json:"ended_at,omitempty"`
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
