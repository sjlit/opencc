package ivr

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/sjlit/opencc/internal/metrics"
)

const (
	runPersistTerminalTimeout = 2 * time.Second
	// maxPendingRunSteps bounds the observability backlog while the database
	// is unavailable. Runs coalesce per run ID; steps cannot, so cap them
	// instead of growing memory without bound.
	maxPendingRunSteps = 4096
)

var (
	runRetryInitialBackoff = 250 * time.Millisecond
	runRetryMaxBackoff     = 5 * time.Second
)

// runWriter owns asynchronous persistence of flow run checkpoints and node
// steps. Actors only update their in-memory state and enqueue snapshots, so a
// slow or unavailable database never stalls call handling. Snapshots for one
// run are coalesced, and failed writes are retried with backoff.
type runWriter struct {
	store  FlowRunStore
	logger *slog.Logger

	mutex     sync.Mutex
	runs      map[string]*FlowRun
	steps     map[string]*FlowRunStep
	stepOrder []string
	started   bool
	closed    bool
	wake      chan struct{}
	stop      chan struct{}
	done      chan struct{}
}

func newRunWriter(store FlowRunStore, logger *slog.Logger) *runWriter {
	if logger == nil {
		logger = slog.Default()
	}
	return &runWriter{
		store:  store,
		logger: logger,
		runs:   make(map[string]*FlowRun),
		steps:  make(map[string]*FlowRunStep),
		wake:   make(chan struct{}, 1),
		stop:   make(chan struct{}),
		done:   make(chan struct{}),
	}
}

func (r *runWriter) enqueueRun(run *FlowRun) {
	if r == nil || run == nil {
		return
	}
	copied := cloneRun(run)
	r.mutex.Lock()
	if r.closed {
		r.mutex.Unlock()
		return
	}
	r.runs[copied.ID] = copied
	r.startLocked()
	r.updatePendingLocked()
	r.mutex.Unlock()
	r.signal()
}

func (r *runWriter) lookup(runID string) *FlowRun {
	if r == nil || runID == "" {
		return nil
	}
	r.mutex.Lock()
	defer r.mutex.Unlock()
	return cloneRun(r.runs[runID])
}

func (r *runWriter) enqueueStep(step *FlowRunStep) {
	if r == nil || step == nil {
		return
	}
	copied := *step
	r.mutex.Lock()
	if r.closed {
		r.mutex.Unlock()
		return
	}
	if _, exists := r.steps[copied.ID]; exists {
		r.mutex.Unlock()
		return
	}
	if len(r.steps) >= maxPendingRunSteps {
		r.mutex.Unlock()
		metrics.Counter("ivr_flow_run_steps_dropped_total", nil).Add(1)
		return
	}
	r.steps[copied.ID] = &copied
	r.stepOrder = append(r.stepOrder, copied.ID)
	r.startLocked()
	r.updatePendingLocked()
	r.mutex.Unlock()
	r.signal()
}

func (r *runWriter) startLocked() {
	if r.started {
		return
	}
	r.started = true
	go r.run()
}

func (r *runWriter) signal() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

func (r *runWriter) updatePendingLocked() {
	metrics.Gauge("ivr_flow_run_pending_writes", nil).Store(int64(len(r.runs) + len(r.steps)))
}

func (r *runWriter) run() {
	defer close(r.done)
	backoff := runRetryInitialBackoff
	for {
		select {
		case <-r.stop:
			r.flushOnClose(2 * time.Second)
			return
		case <-r.wake:
		}
		for {
			ok := r.flushOnce(time.Time{})
			r.mutex.Lock()
			empty := len(r.runs) == 0 && len(r.steps) == 0
			r.mutex.Unlock()
			if empty {
				break
			}
			if !ok {
				// Do not let a wake from new enqueues bypass the backoff: a
				// failing database would otherwise be retried continuously
				// while calls keep producing checkpoints and steps.
				timer := time.NewTimer(backoff)
				select {
				case <-r.stop:
					timer.Stop()
					r.flushOnClose(2 * time.Second)
					return
				case <-timer.C:
				}
				backoff *= 2
				if backoff > runRetryMaxBackoff {
					backoff = runRetryMaxBackoff
				}
				continue
			}
			backoff = runRetryInitialBackoff
		}
	}
}

func (r *runWriter) flushOnClose(timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	for {
		r.flushOnce(deadline)
		r.mutex.Lock()
		empty := len(r.runs) == 0 && len(r.steps) == 0
		r.mutex.Unlock()
		if empty || !time.Now().Before(deadline) {
			if !empty {
				r.logger.Warn("flow run pending writes remained on shutdown")
			}
			return
		}
		sleep := 100 * time.Millisecond
		if remaining := time.Until(deadline); remaining < sleep {
			sleep = remaining
		}
		if sleep > 0 {
			time.Sleep(sleep)
		}
	}
}

func runRetryContext(deadline time.Time) (context.Context, context.CancelFunc) {
	timeout := runPersistTerminalTimeout
	if !deadline.IsZero() {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			remaining = time.Millisecond
		}
		if remaining < timeout {
			timeout = remaining
		}
	}
	return context.WithTimeout(context.Background(), timeout)
}

// flushOnce tries each pending item once and reports whether all succeeded.
// When deadline is non-zero every store call is bounded by the time left.
func (r *runWriter) flushOnce(deadline time.Time) bool {
	r.mutex.Lock()
	runs := make(map[string]*FlowRun, len(r.runs))
	for id, run := range r.runs {
		runs[id] = cloneRun(run)
	}
	if len(r.stepOrder) > len(r.steps)*2+64 {
		live := make([]string, 0, len(r.steps))
		for _, id := range r.stepOrder {
			if r.steps[id] != nil {
				live = append(live, id)
			}
		}
		r.stepOrder = live
	}
	steps := make([]*FlowRunStep, 0, len(r.steps))
	for _, id := range r.stepOrder {
		if step := r.steps[id]; step != nil {
			copied := *step
			steps = append(steps, &copied)
		}
	}
	r.mutex.Unlock()

	ok := true
	// Persist steps first so a terminal run snapshot never reaches storage
	// before the steps that belong to it.
	for _, step := range steps {
		if !deadline.IsZero() && !time.Now().Before(deadline) {
			return false
		}
		ctx, cancel := runRetryContext(deadline)
		err := r.store.AppendStep(ctx, step)
		cancel()
		if err != nil {
			ok = false
			metrics.Counter("ivr_flow_run_store_errors_total", map[string]string{"stage": "step"}).Add(1)
			r.logger.Warn("persist flow run step failed", "run_id", step.RunID, "node", step.NodeID, "error", err)
			continue
		}
		r.mutex.Lock()
		delete(r.steps, step.ID)
		r.updatePendingLocked()
		r.mutex.Unlock()
	}
	for id, run := range runs {
		if !deadline.IsZero() && !time.Now().Before(deadline) {
			return false
		}
		ctx, cancel := runRetryContext(deadline)
		err := writeRunSnapshot(ctx, r.store, run)
		cancel()
		if err != nil {
			ok = false
			metrics.Counter("ivr_flow_run_store_errors_total", map[string]string{"stage": "run"}).Add(1)
			r.logger.Warn("persist flow run failed", "run_id", id, "error", err)
			continue
		}
		r.mutex.Lock()
		if pending := r.runs[id]; pending != nil && sameRunState(pending, run) {
			delete(r.runs, id)
		}
		r.updatePendingLocked()
		r.mutex.Unlock()
	}
	return ok
}

func sameRunState(left, right *FlowRun) bool {
	if left == nil || right == nil {
		return left == right
	}
	return left.ID == right.ID && left.UpdatedAt.Equal(right.UpdatedAt)
}

func writeRunSnapshot(ctx context.Context, store FlowRunStore, run *FlowRun) error {
	if store == nil || run == nil {
		return nil
	}
	err := store.UpdateRun(ctx, run)
	if errors.Is(err, ErrRunNotFound) {
		if run.StartedAt.IsZero() {
			run.StartedAt = time.Now()
		}
		err = store.CreateRun(ctx, run)
	}
	return err
}

// close flushes pending records for at most timeout, then stops the worker.
func (r *runWriter) close(timeout time.Duration) {
	if r == nil {
		return
	}
	r.mutex.Lock()
	if r.closed {
		r.mutex.Unlock()
		return
	}
	r.closed = true
	started := r.started
	r.mutex.Unlock()
	if !started {
		return
	}
	close(r.stop)
	select {
	case <-r.done:
	case <-time.After(timeout + 250*time.Millisecond):
	}
}
