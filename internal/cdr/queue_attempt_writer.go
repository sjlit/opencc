package cdr

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sjlit/opencc/internal/metrics"
	"github.com/sjlit/opencc/internal/spool"
)

const (
	defaultQueueAttemptQueueSize = 4096
	defaultQueueAttemptFinalSize = 1024
	defaultQueueAttemptBatchSize = 100
	defaultQueueAttemptFlush     = time.Second
	defaultQueueAttemptTimeout   = 5 * time.Second
	maxQueueAttemptPending       = 50000
	maxQueueAttemptFlushRecords  = 500
)

// QueueAttemptWriter persists queue attempt lifecycle records asynchronously.
// Final records use a separate ingress queue so they are not dropped behind a
// burst of in-progress updates.
type QueueAttemptWriter struct {
	repo   QueueAttemptRepository
	logger *slog.Logger
	spool  *spool.Disk

	queue      chan QueueAttemptRecord
	finalQueue chan QueueAttemptRecord
	stop       chan struct{}
	done       chan struct{}

	stopOnce sync.Once
	started  atomic.Bool
	closed   atomic.Bool

	pending         atomic.Int64
	enqueued        atomic.Uint64
	written         atomic.Uint64
	dropped         atomic.Uint64
	failed          atomic.Uint64
	enqueuedMetric  *atomic.Uint64
	writtenMetric   *atomic.Uint64
	droppedMetric   *atomic.Uint64
	failedMetric    *atomic.Uint64
	batchSize       int
	flushInterval   time.Duration
	writeTimeout    time.Duration
	maxPending      int
	maxFlushRecords int
}

// QueueAttemptWriterOptions overrides the defaults.
type QueueAttemptWriterOptions struct {
	QueueSize         int
	BatchSize         int
	FlushInterval     time.Duration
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
		writeTimeout:    opts.WriteTimeout,
		maxPending:      opts.MaxPendingRecords,
		maxFlushRecords: opts.MaxFlushRecords,
	}
	w.spool = spool.New(opts.SpoolDir, logger)
	w.enqueuedMetric = metrics.Counter("cdr_queue_attempt_enqueued_total", nil)
	w.writtenMetric = metrics.Counter("cdr_queue_attempt_written_total", nil)
	w.droppedMetric = metrics.Counter("cdr_queue_attempt_dropped_total", nil)
	w.failedMetric = metrics.Counter("cdr_queue_attempt_failed_total", nil)
	metrics.GaugeFunc("cdr_queue_attempt_pending", nil, func() int64 {
		return w.pending.Load()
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
		if w.spool != nil {
			if err := w.spool.Put(record.ID, record); err != nil {
				w.logger.Error("write queue attempt spool failed", "attempt_id", record.ID, "error", err)
			}
		}
		// Final queue attempts are never discarded. Apply backpressure to the
		// ACD close path instead of losing the terminal result.
		select {
		case w.finalQueue <- record:
			w.enqueued.Add(1)
			w.enqueuedMetric.Add(1)
			return
		case <-w.stop:
			return
		}
	}
	select {
	case w.queue <- record:
		w.enqueued.Add(1)
		w.enqueuedMetric.Add(1)
	default:
		w.dropped.Add(1)
		w.droppedMetric.Add(1)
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
	if w.spool != nil {
		for _, raw := range w.spool.Load() {
			var record QueueAttemptRecord
			if err := json.Unmarshal(raw, &record); err != nil {
				w.logger.Warn("decode queue attempt spool record failed", "error", err)
				continue
			}
			record.Finished = true
			w.storePending(pending, record)
		}
	}
	ticker := time.NewTicker(w.flushInterval)
	defer ticker.Stop()

	backoff := w.flushInterval
	var lastAttempt time.Time
	flush := func(force bool) bool {
		if len(pending) == 0 {
			return true
		}
		if !force && time.Since(lastAttempt) < backoff {
			return false
		}
		lastAttempt = time.Now()
		if err := w.flush(pending); err != nil {
			w.logger.Warn("cdr queue attempt flush failed",
				"records", len(pending), "backoff", backoff, "error", err)
			backoff *= 2
			if backoff > maxCDRBackoff {
				backoff = maxCDRBackoff
			}
			return false
		}
		backoff = w.flushInterval
		return true
	}

	for {
		select {
		case record := <-w.finalQueue:
			w.storePending(pending, record)
			if len(pending) >= w.batchSize {
				flush(false)
			} else if record.Finished {
				flush(false)
			}
		case record := <-w.queue:
			w.storePending(pending, record)
			if len(pending) >= w.batchSize {
				flush(false)
			}
		case <-ticker.C:
			flush(false)
		case <-w.stop:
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
			w.dropped.Add(1)
			w.droppedMetric.Add(1)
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
			w.dropped.Add(1)
			w.droppedMetric.Add(1)
		} else {
			w.logger.Warn("cdr queue attempt pending exceeds limit with final records",
				"attempt_id", record.ID, "call_id", record.CallID, "pending", len(pending))
		}
	}
	pending[record.ID] = record
	w.pending.Store(int64(len(pending)))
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
	defer w.pending.Store(int64(len(pending)))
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
				w.failed.Add(1)
				w.failedMetric.Add(1)
				if firstErr == nil {
					firstErr = recordErr
				}
				continue
			}
			w.written.Add(1)
			w.writtenMetric.Add(1)
			delete(pending, record.ID)
			if record.Finished {
				w.spool.Remove(record.ID)
			}
		}
		return firstErr
	}
	w.written.Add(uint64(len(records)))
	w.writtenMetric.Add(uint64(len(records)))
	for i, id := range ids {
		delete(pending, id)
		if records[i].Finished {
			w.spool.Remove(id)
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
