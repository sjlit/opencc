package cdr

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"
)

const (
	defaultCheckpointFlush   = time.Second
	defaultCheckpointTimeout = 3 * time.Second
)

// CheckpointStore persists short-lived active-call checkpoints in the
// control-plane database. Checkpoints are not CDR history: they exist only to
// recover calls interrupted by a process or node failure.
type CheckpointStore interface {
	SaveCallCheckpoint(ctx context.Context, record Record) error
	DeleteCallCheckpoint(ctx context.Context, node, callID string) error
	SaveQueueAttemptCheckpoint(ctx context.Context, record QueueAttemptRecord) error
	DeleteQueueAttemptCheckpoint(ctx context.Context, id string) error
}

// CheckpointWriterOptions configures the asynchronous checkpoint writer.
type CheckpointWriterOptions struct {
	FlushInterval time.Duration
	WriteTimeout  time.Duration
}

type callCheckpointOp struct {
	record  Record
	deleted bool
	gen     uint64
}

type attemptCheckpointOp struct {
	record  QueueAttemptRecord
	deleted bool
	gen     uint64
}

// CheckpointWriter coalesces active call and queue-attempt snapshots and
// writes them asynchronously. Enqueue/Clear never block the caller and never
// touch the network; under backpressure only the latest state per key is kept.
type CheckpointWriter struct {
	store  CheckpointStore
	logger *slog.Logger
	flush  time.Duration
	write  time.Duration

	mu          sync.Mutex
	calls       map[string]callCheckpointOp
	attempts    map[string]attemptCheckpointOp
	closedCalls map[string]time.Time
	closedAtts  map[string]time.Time
	gen         uint64

	wake     chan struct{}
	stop     chan struct{}
	done     chan struct{}
	stopOnce sync.Once
	started  atomic.Bool
	closed   atomic.Bool
}

func NewCheckpointWriter(
	store CheckpointStore,
	logger *slog.Logger,
	options ...CheckpointWriterOptions,
) *CheckpointWriter {
	if logger == nil {
		logger = slog.Default()
	}
	opts := CheckpointWriterOptions{}
	if len(options) > 0 {
		options[0].applyDefaults(&opts)
	}
	opts.applyDefaults(&opts)
	return &CheckpointWriter{
		store:       store,
		logger:      logger,
		flush:       opts.FlushInterval,
		write:       opts.WriteTimeout,
		calls:       make(map[string]callCheckpointOp),
		attempts:    make(map[string]attemptCheckpointOp),
		closedCalls: make(map[string]time.Time),
		closedAtts:  make(map[string]time.Time),
		wake:        make(chan struct{}, 1),
		stop:        make(chan struct{}),
		done:        make(chan struct{}),
	}
}

func (o *CheckpointWriterOptions) applyDefaults(dst *CheckpointWriterOptions) {
	if o.FlushInterval > 0 {
		dst.FlushInterval = o.FlushInterval
	}
	if o.WriteTimeout > 0 {
		dst.WriteTimeout = o.WriteTimeout
	}
	if dst.FlushInterval <= 0 {
		dst.FlushInterval = defaultCheckpointFlush
	}
	if dst.WriteTimeout <= 0 {
		dst.WriteTimeout = defaultCheckpointTimeout
	}
}

// EnqueueCall records the latest snapshot of one active call. Non-final
// records only; final call facts go through the durable CDR spool.
func (w *CheckpointWriter) EnqueueCall(record Record) {
	if w == nil || w.store == nil || w.closed.Load() {
		return
	}
	if record.Call.CallID == "" || record.Final {
		return
	}
	key := recordKey(record)
	w.mu.Lock()
	if _, closed := w.closedCalls[key]; closed {
		w.mu.Unlock()
		return
	}
	w.gen++
	w.calls[key] = callCheckpointOp{record: record, gen: w.gen}
	w.mu.Unlock()
	w.signal()
}

// ClearCall removes the checkpoint once the call's final fact has been made
// durable in the spool.
func (w *CheckpointWriter) ClearCall(node, callID string) {
	if w == nil || w.store == nil || w.closed.Load() {
		return
	}
	if callID == "" {
		return
	}
	key := node + "\x00" + callID
	w.mu.Lock()
	w.rememberClosedCallLocked(key)
	w.gen++
	w.calls[key] = callCheckpointOp{deleted: true, gen: w.gen}
	w.mu.Unlock()
	w.signal()
}

func (w *CheckpointWriter) EnqueueQueueAttempt(record QueueAttemptRecord) {
	if w == nil || w.store == nil || w.closed.Load() {
		return
	}
	if record.ID == "" || record.Finished {
		return
	}
	w.mu.Lock()
	if _, closed := w.closedAtts[record.ID]; closed {
		w.mu.Unlock()
		return
	}
	w.gen++
	w.attempts[record.ID] = attemptCheckpointOp{record: record, gen: w.gen}
	w.mu.Unlock()
	w.signal()
}

func (w *CheckpointWriter) ClearQueueAttempt(id string) {
	if w == nil || w.store == nil || w.closed.Load() {
		return
	}
	if id == "" {
		return
	}
	w.mu.Lock()
	w.rememberClosedAttemptLocked(id)
	w.gen++
	w.attempts[id] = attemptCheckpointOp{deleted: true, gen: w.gen}
	w.mu.Unlock()
	w.signal()
}

func (w *CheckpointWriter) rememberClosedCallLocked(key string) {
	now := time.Now()
	if len(w.closedCalls) > 4096 {
		for k, at := range w.closedCalls {
			if now.Sub(at) > 10*time.Minute {
				delete(w.closedCalls, k)
			}
		}
	}
	w.closedCalls[key] = now
}

func (w *CheckpointWriter) rememberClosedAttemptLocked(id string) {
	now := time.Now()
	if len(w.closedAtts) > 4096 {
		for k, at := range w.closedAtts {
			if now.Sub(at) > 10*time.Minute {
				delete(w.closedAtts, k)
			}
		}
	}
	w.closedAtts[id] = now
}

func (w *CheckpointWriter) signal() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

func (w *CheckpointWriter) Start() {
	if w == nil || w.store == nil || !w.started.CompareAndSwap(false, true) {
		return
	}
	go w.run()
}

func (w *CheckpointWriter) run() {
	defer close(w.done)
	ticker := time.NewTicker(w.flush)
	defer ticker.Stop()
	for {
		select {
		case <-w.wake:
			w.flushOnce(context.Background())
		case <-ticker.C:
			w.flushOnce(context.Background())
		case <-w.stop:
			ctx, cancel := context.WithTimeout(context.Background(), 5*w.write)
			w.flushAll(ctx)
			cancel()
			return
		}
	}
}

type callFlushItem struct {
	key string
	op  callCheckpointOp
}

type attemptFlushItem struct {
	key string
	op  attemptCheckpointOp
}

func (w *CheckpointWriter) snapshot() ([]callFlushItem, []attemptFlushItem) {
	w.mu.Lock()
	defer w.mu.Unlock()
	calls := make([]callFlushItem, 0, len(w.calls))
	for key, op := range w.calls {
		calls = append(calls, callFlushItem{key: key, op: op})
	}
	attempts := make([]attemptFlushItem, 0, len(w.attempts))
	for key, op := range w.attempts {
		attempts = append(attempts, attemptFlushItem{key: key, op: op})
	}
	return calls, attempts
}

func (w *CheckpointWriter) flushOnce(parent context.Context) {
	calls, attempts := w.snapshot()
	if len(calls) == 0 && len(attempts) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(parent, w.write)
	defer cancel()
	w.flushCalls(ctx, calls)
	w.flushAttempts(ctx, attempts)
}

func (w *CheckpointWriter) flushAll(ctx context.Context) {
	for ctx.Err() == nil {
		calls, attempts := w.snapshot()
		if len(calls) == 0 && len(attempts) == 0 {
			return
		}
		w.flushCalls(ctx, calls)
		w.flushAttempts(ctx, attempts)
	}
}

func (w *CheckpointWriter) flushCalls(ctx context.Context, items []callFlushItem) {
	for _, item := range items {
		var err error
		if item.op.deleted {
			node, callID := splitRecordKey(item.key)
			err = w.store.DeleteCallCheckpoint(ctx, node, callID)
		} else {
			err = w.store.SaveCallCheckpoint(ctx, item.op.record)
		}
		if err != nil {
			w.logger.Warn("cdr checkpoint write failed", "deleted", item.op.deleted, "error", err)
			continue
		}
		w.mu.Lock()
		if current, ok := w.calls[item.key]; ok && current.gen == item.op.gen {
			delete(w.calls, item.key)
		}
		w.mu.Unlock()
	}
}

func (w *CheckpointWriter) flushAttempts(ctx context.Context, items []attemptFlushItem) {
	for _, item := range items {
		var err error
		if item.op.deleted {
			err = w.store.DeleteQueueAttemptCheckpoint(ctx, item.key)
		} else {
			err = w.store.SaveQueueAttemptCheckpoint(ctx, item.op.record)
		}
		if err != nil {
			w.logger.Warn("cdr queue checkpoint write failed", "deleted", item.op.deleted, "error", err)
			continue
		}
		w.mu.Lock()
		if current, ok := w.attempts[item.key]; ok && current.gen == item.op.gen {
			delete(w.attempts, item.key)
		}
		w.mu.Unlock()
	}
}

func splitRecordKey(key string) (string, string) {
	for i := 0; i < len(key); i++ {
		if key[i] == 0 {
			return key[:i], key[i+1:]
		}
	}
	return "", key
}

func (w *CheckpointWriter) Close(ctx context.Context) error {
	if w == nil {
		return nil
	}
	w.stopOnce.Do(func() {
		w.closed.Store(true)
		close(w.stop)
	})
	if !w.started.Load() {
		flushCtx, cancel := context.WithTimeout(ctx, 5*w.write)
		defer cancel()
		w.flushAll(flushCtx)
		return nil
	}
	select {
	case <-w.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
