package pipeline

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sjlit/opencc/internal/cdr"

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

// QueueAttemptWriter appends terminal queue-attempt facts. In-progress
// attempts are coalesced by CheckpointWriter and never enter the archive.
type QueueAttemptWriter struct {
	repo   cdr.QueueAttemptRepository
	logger *slog.Logger
	spool  *delivery.Spool[cdr.QueueAttemptRecord]

	finalQueue chan cdr.QueueAttemptRecord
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
	repo cdr.QueueAttemptRepository,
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
		finalQueue:      make(chan cdr.QueueAttemptRecord, defaultQueueAttemptFinalSize),
		stop:            make(chan struct{}),
		done:            make(chan struct{}),
		batchSize:       opts.BatchSize,
		flushInterval:   opts.FlushInterval,
		finalDelay:      opts.FinalFlushDelay,
		writeTimeout:    opts.WriteTimeout,
		maxPending:      opts.MaxPendingRecords,
		maxFlushRecords: opts.MaxFlushRecords,
	}
	w.spool = delivery.OpenSpool[cdr.QueueAttemptRecord](opts.SpoolDir, "queue_attempts", logger)
	w.stats = delivery.NewStats(delivery.MetricNames{
		Enqueued: "cdr_queue_attempt_enqueued_total",
		Written:  "cdr_queue_attempt_written_total",
		Dropped:  "cdr_queue_attempt_dropped_total",
		Failed:   "cdr_queue_attempt_failed_total",
		Pending:  "cdr_queue_attempt_pending",
	})
	return w
}

// Enqueue accepts only terminal queue attempts. Progress snapshots are routed
// to CheckpointWriter by the caller.
func (w *QueueAttemptWriter) Enqueue(record cdr.QueueAttemptRecord) error {
	if w == nil || w.repo == nil || w.closed.Load() {
		return errors.New("cdr queue attempt writer is closed")
	}
	if record.ID == "" || record.CallID == "" {
		w.logger.Warn("cdr queue attempt without id or call uuid dropped",
			"queue_name", record.QueueName, "call_id", record.CallID)
		return errors.New("cdr queue attempt without id or call uuid")
	}
	if !record.Finished {
		return nil
	}
	if record.FinalizedAt.IsZero() {
		if !record.DequeuedAt.IsZero() {
			record.FinalizedAt = record.DequeuedAt
		} else {
			record.FinalizedAt = time.Now()
		}
	}
	if record.CallStartedAt.IsZero() {
		record.CallStartedAt = record.EnqueuedAt
	}
	var spoolErr error
	if err := w.spool.Save(record.ID, record); err != nil {
		w.logger.Error("write queue attempt spool failed", "attempt_id", record.ID, "error", err)
		spoolErr = fmt.Errorf("save queue attempt spool: %w", err)
	}
	select {
	case w.finalQueue <- record:
		w.stats.AddEnqueued(1)
		return spoolErr
	case <-w.stop:
		if spoolErr != nil {
			return spoolErr
		}
		return errors.New("cdr queue attempt writer stopped")
	}
}

func (w *QueueAttemptWriter) HasSpooled(id string) bool {
	return w != nil && w.spool.Has(id)
}

func (w *QueueAttemptWriter) Start() {
	if w == nil || !w.started.CompareAndSwap(false, true) {
		return
	}
	go w.run()
}

func (w *QueueAttemptWriter) run() {
	defer close(w.done)
	pending := make(map[string]cdr.QueueAttemptRecord)
	w.spool.Replay(func(record cdr.QueueAttemptRecord) error {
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

func (w *QueueAttemptWriter) storePending(pending map[string]cdr.QueueAttemptRecord, record cdr.QueueAttemptRecord) {
	if _, exists := pending[record.ID]; !exists && len(pending) >= w.maxPending {
		w.logger.Warn("cdr queue attempt pending exceeds limit with final records",
			"attempt_id", record.ID, "call_id", record.CallID, "pending", len(pending))
	}
	pending[record.ID] = record
	w.stats.SetPending(int64(len(pending)))
}

func (w *QueueAttemptWriter) drain(pending map[string]cdr.QueueAttemptRecord) {
	for {
		select {
		case record := <-w.finalQueue:
			w.storePending(pending, record)
		default:
			return
		}
	}
}

func (w *QueueAttemptWriter) flush(pending map[string]cdr.QueueAttemptRecord) error {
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
	records := make([]cdr.QueueAttemptRecord, 0, len(pending))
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
	if err := w.repo.AppendFinalQueueAttempts(ctx, records); err != nil {
		var firstErr error
		for _, record := range records {
			if recordErr := w.repo.AppendFinalQueueAttempt(ctx, record); recordErr != nil {
				w.stats.AddFailed(1)
				if firstErr == nil {
					firstErr = recordErr
				}
				continue
			}
			w.stats.AddWritten(1)
			delete(pending, record.ID)
			w.spool.Forget(record.ID)
		}
		return firstErr
	}
	w.stats.AddWritten(uint64(len(records)))
	for _, id := range ids {
		delete(pending, id)
		w.spool.Forget(id)
	}
	return nil
}

func (w *QueueAttemptWriter) flushOnStop(pending map[string]cdr.QueueAttemptRecord) {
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
