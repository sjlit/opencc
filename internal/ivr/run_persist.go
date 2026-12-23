package ivr

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/sjlit/opencc/internal/delivery"
	"github.com/sjlit/opencc/internal/metrics"
)

const (
	runPersistTerminalTimeout = 2 * time.Second
)

var (
	runRetryInitialBackoff = 250 * time.Millisecond
	runRetryMaxBackoff     = 5 * time.Second
)

// runWriter owns asynchronous persistence of flow run summaries. Runtime and
// node-step facts live in the Actor / cdr flow-step writer; snapshots for one
// run are coalesced, and failed writes are retried with backoff.
type runWriter struct {
	store  FlowRunStore
	logger *slog.Logger
	spool  *delivery.Spool[FlowRun]

	mutex   sync.Mutex
	runs    map[string]*FlowRun
	started bool
	closed  bool
	wake    chan struct{}
	stop    chan struct{}
	done    chan struct{}
}

func newRunWriter(store FlowRunStore, logger *slog.Logger, spoolDir ...string) *runWriter {
	if logger == nil {
		logger = slog.Default()
	}
	w := &runWriter{
		store:  store,
		logger: logger,
		runs:   make(map[string]*FlowRun),
		wake:   make(chan struct{}, 1),
		stop:   make(chan struct{}),
		done:   make(chan struct{}),
	}
	if len(spoolDir) > 0 {
		w.spool = delivery.OpenSpool[FlowRun](spoolDir[0], "flow_runs", logger)
	}
	return w
}

func (r *runWriter) enqueueRun(run *FlowRun) {
	if r == nil || run == nil {
		return
	}
	copied := cloneRun(run)
	if copied.Status.IsTerminal() {
		if err := r.spool.Save("run:"+copied.ID, *copied); err != nil {
			r.logger.Error("flow run summary spool failed", "run_id", copied.ID, "error", err)
		}
	}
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

func (r *runWriter) startLocked() {
	if r.started {
		return
	}
	r.started = true
	go r.run()
}

func (r *runWriter) start() {
	if r == nil {
		return
	}
	r.mutex.Lock()
	if !r.closed {
		r.startLocked()
		r.updatePendingLocked()
	}
	r.mutex.Unlock()
}

func (r *runWriter) signal() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

func (r *runWriter) updatePendingLocked() {
	metrics.Gauge("ivr_flow_run_pending_writes", nil).Store(int64(len(r.runs)))
}

func (r *runWriter) run() {
	defer close(r.done)
	var loaded []*FlowRun
	r.spool.Replay(func(run FlowRun) error {
		if run.ID == "" {
			return fmt.Errorf("spooled flow run has no id")
		}
		loaded = append(loaded, cloneRun(&run))
		return nil
	})
	if len(loaded) > 0 {
		r.mutex.Lock()
		for _, run := range loaded {
			if _, exists := r.runs[run.ID]; !exists {
				r.runs[run.ID] = run
			}
		}
		r.updatePendingLocked()
		r.mutex.Unlock()
		r.signal()
	}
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
			empty := len(r.runs) == 0
			r.mutex.Unlock()
			if empty {
				break
			}
			if !ok {
				// Do not let a wake from new enqueues bypass the backoff: a
				// failing database would otherwise be retried continuously
				// while calls keep producing snapshots.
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
		empty := len(r.runs) == 0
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

// flushOnce tries each pending run summary once and reports whether all
// succeeded. When deadline is non-zero every store call is bounded by the
// time left.
func (r *runWriter) flushOnce(deadline time.Time) bool {
	startedFlush := time.Now()
	r.mutex.Lock()
	runs := make(map[string]*FlowRun, len(r.runs))
	for id, run := range r.runs {
		runs[id] = cloneRun(run)
	}
	r.mutex.Unlock()

	if len(runs) > 0 {
		defer func() {
			metrics.ObserveDuration("cdr_flush_duration_seconds", map[string]string{"kind": "flow_runs"}, time.Since(startedFlush))
		}()
	}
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
			metrics.Counter("ivr_flow_run_store_errors_total", map[string]string{"stage": "run"}).Add(1)
			r.logger.Warn("persist flow run failed", "run_id", id, "error", err)
			continue
		}
		if run.Status.IsTerminal() {
			r.spool.Forget("run:" + id)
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
