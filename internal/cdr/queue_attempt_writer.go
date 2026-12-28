package cdr

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sjlit/opencc/internal/delivery"
	"github.com/sjlit/opencc/internal/metrics"
)

const (
	defaultQueueAttemptQueueSize  = 4096
	defaultQueueAttemptFinalSize  = 1024
	defaultQueueAttemptBatchSize  = 100
	defaultQueueAttemptFlush      = time.Second
	defaultQueueAttemptFinalDelay = 20 * time.Millisecond
	defaultQueueAttemptTimeout    = 5 * time.Second
	maxQueueAttemptPending        = 50000
	maxQueueAttemptFlushRecords   = 500
)

// QueueAttemptWriter persists queue attempt lifecycle records asynchronously.
// Final records use a separate ingress queue so they are not dropped behind a
// burst of in-progress updates.
type QueueAttemptWriter struct {
	repo   QueueAttemptRepository
	logger *slog.Logger
	spool  *delivery.Spool[QueueAttemptRecord]

	queue      chan QueueAttemptRecord
	finalQueue chan QueueAttemptRecord
	stop       chan struct{}
	done       chan struct{}

	stopOnce sync.Once
	started  atomic.Bool
	closed   atomic.Bool

	stats           *delivery.Stats
	batchSize       int
	flushInterval   time.Duration
	finalDelay      time.Duration
	writeTimeout    time.Duration
	maxPending      int
	maxFlushRecords int
}

// QueueAttemptWriterOptions overrides the defaults.
type QueueAttemptWriterOptions struct {
	QueueSize         int
	BatchSize         int
	FlushInterval     time.Duration
	FinalFlushDelay   time.Duration
	WriteTimeout      time.Duration
	MaxPendingRecords int
	MaxFlushRecords   int
	SpoolDir          string
}

func NewQueueAttemptWriter(
	repo QueueAttemptRepository,
	logger *slog.Logger,
	options ...QueueAttemptWriterOptions,
) *QueueAttemptWriter {
	if logger == nil {
		logger = slog.Default()
	}
	opts := QueueAttemptWriterOptions{}
	if len(options) > 0 {
		opts = options[0]
	}
	if opts.QueueSize <= 0 {
		opts.QueueSize = defaultQueueAttemptQueueSize
	}
	if opts.BatchSize <= 0 {
		opts.BatchSize = defaultQueueAttemptBatchSize
	}
	if opts.FlushInterval <= 0 {
		opts.FlushInterval = defaultQueueAttemptFlush
	}
	if opts.FinalFlushDelay <= 0 {
		opts.FinalFlushDelay = defaultQueueAttemptFinalDelay
	}
	if opts.WriteTimeout <= 0 {
		opts.WriteTimeout = defaultQueueAttemptTimeout
	}
	if opts.MaxPendingRecords <= 0 {
		opts.MaxPendingRecords = maxQueueAttemptPending
	}
	if opts.MaxFlushRecords <= 0 {
		opts.MaxFlushRecords = maxQueueAttemptFlushRecords
	}
	w := &QueueAttemptWriter{
		repo:            repo,
		logger:          logger,
		queue:           make(chan QueueAttemptRecord, opts.QueueSize),
		finalQueue:      make(chan QueueAttemptRecord, defaultQueueAttemptFinalSize),
		stop:            make(chan struct{}),
		done:            make(chan struct{}),
		batchSize:       opts.BatchSize,
		flushInterval:   opts.FlushInterval,
		finalDelay:      opts.FinalFlushDelay,
		writeTimeout:    opts.WriteTimeout,
		maxPending:      opts.MaxPendingRecords,
		maxFlushRecords: opts.MaxFlushRecords,
	}
	w.spool = delivery.OpenSpool[QueueAttemptRecord](opts.SpoolDir, "queue_attempts", logger)
	w.stats = delivery.NewStats(delivery.MetricNames{
		Enqueued: "cdr_queue_attempt_enqueued_total",
		Written:  "cdr_queue_attempt_written_total",
		Dropped:  "cdr_queue_attempt_dropped_total",
		Failed:   "cdr_queue_attempt_failed_total",
		Pending:  "cdr_queue_attempt_pending",
	})
	return w
}

func (w *QueueAttemptWriter) Enqueue(record QueueAttemptRecord) {
	if w == nil || w.repo == nil || w.closed.Load() {
		return
	}
	if record.ID == "" || record.CallID == "" {
		w.logger.Warn("cdr queue attempt without id or call uuid dropped",
			"queue_name", record.QueueName, "call_id", record.CallID)
		return
	}
	if record.Finished {
		if err := w.spool.Save(record.ID, record); err != nil {
			w.logger.Error("write queue attempt spool failed", "attempt_id", record.ID, "error", err)
		}
		// Final queue attempts are never discarded. Apply backpressure to the
		// ACD close path instead of losing the terminal result.
		select {
		case w.finalQueue <- record:
			w.stats.AddEnqueued(1)
			return
		case <-w.stop:
			return
		}
	}
	select {
	case w.queue <- record:
		w.stats.AddEnqueued(1)
	default:
		w.stats.AddDropped(1)
		w.logger.Error("cdr queue attempt queue full, record dropped",
			"attempt_id", record.ID, "call_id", record.CallID, "finished", record.Finished)
	}
}

func (w *QueueAttemptWriter) Start() {
	if w == nil || !w.started.CompareAndSwap(false, true) {
		return
	}
	go w.run()
}

func (w *QueueAttemptWriter) run() {
	defer close(w.done)
	pending := make(map[string]QueueAttemptRecord)
	w.spool.Replay(func(record QueueAttemptRecord) error {
		record.Finished = true
		w.storePending(pending, record)
		return nil
	})
	ticker := time.NewTicker(w.flushInterval)
	defer ticker.Stop()

	pacer := delivery.NewBackoff(w.flushInterval, maxCDRBackoff)
	flush := func(force bool) bool {
		if len(pending) == 0 {
			return true
		}
		now := time.Now()
		if !pacer.Allowed(force, now) {
			return false
		}
		pacer.Attempt(now)
		if err := w.flush(pending); err != nil {
			wait := pacer.Failure()
			w.logger.Warn("cdr queue attempt flush failed",
				"records", len(pending), "backoff", wait, "error", err)
			return false
		}
		pacer.Success()
		return true
	}

	var finalTimer *time.Timer
	var finalC <-chan time.Time
	stopFinalTimer := func() {
		if finalC == nil {
			return
		}
		if !finalTimer.Stop() {
			select {
			case <-finalTimer.C:
			default:
			}
		}
		finalC = nil
	}
	scheduleFinalTimer := func() {
		if finalC != nil {
			return
		}
		if finalTimer == nil {
			finalTimer = time.NewTimer(w.finalDelay)
		} else {
			finalTimer.Reset(w.finalDelay)
		}
		finalC = finalTimer.C
	}
	defer stopFinalTimer()

	for {
		select {
		case record := <-w.finalQueue:
			w.storePending(pending, record)
			if len(pending) >= w.batchSize {
				stopFinalTimer()
				flush(false)
			} else {
				scheduleFinalTimer()
			}
		case record := <-w.queue:
			w.storePending(pending, record)
			if len(pending) >= w.batchSize {
				stopFinalTimer()
				flush(false)
			}
		case <-finalC:
			finalC = nil
			flush(false)
		case <-ticker.C:
			flush(false)
		case <-w.stop:
			stopFinalTimer()
			w.drain(pending)
			w.flushOnStop(pending)
			return
		}
	}
}

func (w *QueueAttemptWriter) storePending(
	pending map[string]QueueAttemptRecord,
	record QueueAttemptRecord,
) {
	existing, exists := pending[record.ID]
	if exists && existing.Finished && !record.Finished {
		return
	}
	maxPending := w.maxPending
	if maxPending <= 0 {
		maxPending = maxQueueAttemptPending
	}
	if !exists && len(pending) >= maxPending {
		if !record.Finished {
			w.stats.AddDropped(1)
			w.logger.Warn("cdr queue attempt pending full, record dropped",
				"attempt_id", record.ID, "call_id", record.CallID)
			return
		}
		evicted := false
		for key, item := range pending {
			if item.Finished {
				continue
			}
			delete(pending, key)
			evicted = true
			break
		}
		if evicted {
			w.stats.AddDropped(1)
		} else {
			w.logger.Warn("cdr queue attempt pending exceeds limit with final records",
				"attempt_id", record.ID, "call_id", record.CallID, "pending", len(pending))
		}
	}
	pending[record.ID] = record
	w.stats.SetPending(int64(len(pending)))
}

func (w *QueueAttemptWriter) drain(pending map[string]QueueAttemptRecord) {
drainFinal:
	for {
		select {
		case record := <-w.finalQueue:
			w.storePending(pending, record)
		default:
			break drainFinal
		}
	}
	for {
		select {
		case record := <-w.queue:
			w.storePending(pending, record)
		default:
			return
		}
	}
}

func (w *QueueAttemptWriter) flush(pending map[string]QueueAttemptRecord) error {
	if len(pending) == 0 {
		return nil
	}
	started := time.Now()
	defer func() {
		metrics.ObserveDuration("cdr_flush_duration_seconds", map[string]string{"kind": "queue_attempts"}, time.Since(started))
	}()
	defer w.stats.SetPending(int64(len(pending)))
	ctx, cancel := context.WithTimeout(context.Background(), w.writeTimeout)
	defer cancel()

	ids := make([]string, 0, len(pending))
	records := make([]QueueAttemptRecord, 0, len(pending))
	maxFlush := w.maxFlushRecords
	if maxFlush <= 0 {
		maxFlush = maxQueueAttemptFlushRecords
	}
	for id, record := range pending {
		if len(records) >= maxFlush {
			break
		}
		ids = append(ids, id)
		records = append(records, record)
	}
	if err := w.repo.UpsertQueueAttempts(ctx, records); err != nil {
		// Fall back to per-record writes so one bad attempt cannot block the
		// rest of the batch. Failed rows stay in pending for the next retry.
		var firstErr error
		for _, record := range records {
			if recordErr := w.repo.UpsertQueueAttempt(ctx, record); recordErr != nil {
				w.stats.AddFailed(1)
				if firstErr == nil {
					firstErr = recordErr
				}
				continue
			}
			w.stats.AddWritten(1)
			delete(pending, record.ID)
			if record.Finished {
				w.spool.Forget(record.ID)
			}
		}
		return firstErr
	}
	w.stats.AddWritten(uint64(len(records)))
	for i, id := range ids {
		delete(pending, id)
		if records[i].Finished {
			w.spool.Forget(id)
		}
	}
	return nil
}

func (w *QueueAttemptWriter) flushOnStop(pending map[string]QueueAttemptRecord) {
	deadline := time.Now().Add(shutdownFlushTimeout)
	for len(pending) > 0 {
		if time.Now().After(deadline) {
			w.logger.Error("cdr queue attempt flush on shutdown timed out",
				"records", len(pending))
			return
		}
		if err := w.flush(pending); err != nil {
			time.Sleep(200 * time.Millisecond)
		}
	}
}

func (w *QueueAttemptWriter) Close(ctx context.Context) error {
	if w == nil {
		return nil
	}
	w.stopOnce.Do(func() {
		w.closed.Store(true)
		close(w.stop)
	})
	if !w.started.Load() {
		return nil
	}
	select {
	case <-w.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
