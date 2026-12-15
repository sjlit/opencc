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
	runPersistTimeout         = 500 * time.Millisecond
	runPersistTerminalTimeout = 2 * time.Second
	runRetryInitialBackoff    = 250 * time.Millisecond
	runRetryMaxBackoff        = 5 * time.Second
)

// runRetrier owns background retries for failed run checkpoints and step
// writes. The actor tries the write first; only failures are queued here, so
// the normal path stays deterministic and tests do not depend on a worker.
type runRetrier struct {
	store  FlowRunStore
	logger *slog.Logger

	mutex   sync.Mutex
	runs    map[string]*FlowRun
	steps   []*FlowRunStep
	started bool
	closed  bool
	wake    chan struct{}
	stop    chan struct{}
	done    chan struct{}
}

func newRunRetrier(store FlowRunStore, logger *slog.Logger) *runRetrier {
	if logger == nil {
		logger = slog.Default()
	}
	return &runRetrier{
		store:  store,
		logger: logger,
		runs:   make(map[string]*FlowRun),
		wake:   make(chan struct{}, 1),
		stop:   make(chan struct{}),
		done:   make(chan struct{}),
	}
}

func (r *runRetrier) enqueueRun(run *FlowRun) {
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

func (r *runRetrier) lookup(runID string) *FlowRun {
	if r == nil || runID == "" {
		return nil
	}
	r.mutex.Lock()
	defer r.mutex.Unlock()
	return cloneRun(r.runs[runID])
}

func (r *runRetrier) discardRun(runID string) {
	if r == nil || runID == "" {
		return
	}
	r.mutex.Lock()
	delete(r.runs, runID)
	r.updatePendingLocked()
	r.mutex.Unlock()
}

func (r *runRetrier) enqueueStep(step *FlowRunStep) {
	if r == nil || step == nil {
		return
	}
	copied := *step
	r.mutex.Lock()
	if r.closed {
		r.mutex.Unlock()
		return
	}
	duplicate := false
	for _, existing := range r.steps {
		if existing.ID == copied.ID {
			duplicate = true
			break
		}
	}
	if !duplicate {
		r.steps = append(r.steps, &copied)
	}
	r.startLocked()
	r.updatePendingLocked()
	r.mutex.Unlock()
	r.signal()
}

func (r *runRetrier) startLocked() {
	if r.started {
		return
	}
	r.started = true
	go r.run()
}

func (r *runRetrier) signal() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

func (r *runRetrier) updatePendingLocked() {
	metrics.Gauge("ivr_flow_run_pending_writes", nil).Store(int64(len(r.runs) + len(r.steps)))
}

func (r *runRetrier) run() {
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
				select {
				case <-r.stop:
					r.flushOnClose(2 * time.Second)
					return
				case <-time.After(backoff):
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

func (r *runRetrier) flushOnClose(timeout time.Duration) {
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
func (r *runRetrier) flushOnce(deadline time.Time) bool {
	r.mutex.Lock()
	runs := make(map[string]*FlowRun, len(r.runs))
	for id, run := range r.runs {
		runs[id] = cloneRun(run)
	}
	steps := make([]*FlowRunStep, len(r.steps))
	for i, step := range r.steps {
		copied := *step
		steps[i] = &copied
	}
	r.mutex.Unlock()

	ok := true
	for id, run := range runs {
		if !deadline.IsZero() && !time.Now().Before(deadline) {
			return false
		}
		ctx, cancel := runRetryContext(deadline)
		err := writeRunSnapshot(ctx, r.store, run)
		cancel()
		if err != nil {
			ok = false
			metrics.Counter("ivr_flow_run_store_errors_total", map[string]string{"stage": "retry_run"}).Add(1)
			r.logger.Warn("retry flow run failed", "run_id", id, "error", err)
			continue
		}
		r.mutex.Lock()
		if pending := r.runs[id]; pending != nil && sameRunState(pending, run) {
			delete(r.runs, id)
		}
		r.updatePendingLocked()
		r.mutex.Unlock()
	}
	for _, step := range steps {
		if !deadline.IsZero() && !time.Now().Before(deadline) {
			return false
		}
		ctx, cancel := runRetryContext(deadline)
		err := r.store.AppendStep(ctx, step)
		cancel()
		if err != nil {
			ok = false
			metrics.Counter("ivr_flow_run_store_errors_total", map[string]string{"stage": "retry_step"}).Add(1)
			r.logger.Warn("retry flow run step failed", "run_id", step.RunID, "node", step.NodeID, "error", err)
			continue
		}
		r.mutex.Lock()
		for i, existing := range r.steps {
			if existing.ID == step.ID {
				r.steps = append(r.steps[:i], r.steps[i+1:]...)
				break
			}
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
func (r *runRetrier) close(timeout time.Duration) {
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
