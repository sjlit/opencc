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
	defaultCDRQueueSize     = 4096
	defaultCDRFinalSize     = 1024
	defaultCDRBatchSize     = 100
	defaultCDRFlushInterval = time.Second
	defaultCDRFinalDelay    = 20 * time.Millisecond
	defaultCDRWriteTimeout  = 5 * time.Second
	maxCDRBackoff           = 30 * time.Second
	shutdownFlushTimeout    = 10 * time.Second
	maxFlushRecords         = 500
	maxPendingRecords       = 50000
	recoveryFlushBudget     = 2 * time.Second
)

// WriterOptions overrides the default queue and retry limits.
type WriterOptions struct {
	QueueSize         int
	BatchSize         int
	FlushInterval     time.Duration
	FinalFlushDelay   time.Duration
	WriteTimeout      time.Duration
	MaxPendingRecords int
	MaxFlushRecords   int
	SpoolDir          string
}

// Writer appends immutable final CDR facts. Intermediate call snapshots are
// handled by CheckpointWriter and never enter the archive. Enqueue is
// non-blocking for non-final input; final facts apply backpressure only when
// the dedicated final queue is full.
type Writer struct {
	repo   cdr.Repository
	logger *slog.Logger
	spool  *delivery.Spool[cdr.Record]

	finalQueue chan cdr.Record
	stop       chan struct{}
	done       chan struct{}

	stopOnce sync.Once
	started  atomic.Bool
	closed   atomic.Bool

	stats *delivery.Stats

	batchSize     int
	flushInterval time.Duration
	finalDelay    time.Duration
	writeTimeout  time.Duration
	maxPending    int
	maxFlush      int
}

// WriterStats is a monotonically increasing snapshot used by metrics and load
// tests. Failed counts write attempts, not distinct records.
type WriterStats struct {
	Enqueued uint64
	Written  uint64
	Dropped  uint64
	Failed   uint64
	Pending  int64
}

func (w *Writer) Stats() WriterStats {
	if w == nil || w.stats == nil {
		return WriterStats{}
	}
	snap := w.stats.Snapshot()
	return WriterStats{
		Enqueued: snap.Enqueued,
		Written:  snap.Written,
		Dropped:  snap.Dropped,
		Failed:   snap.Failed,
		Pending:  snap.Pending,
	}
}

func NewWriter(repo cdr.Repository, logger *slog.Logger, options ...WriterOptions) *Writer {
	if logger == nil {
		logger = slog.Default()
	}
	opts := WriterOptions{}
	if len(options) > 0 {
		opts = options[0]
	}
	if opts.QueueSize <= 0 {
		opts.QueueSize = defaultCDRQueueSize
	}
	if opts.BatchSize <= 0 {
		opts.BatchSize = defaultCDRBatchSize
	}
	if opts.FlushInterval <= 0 {
		opts.FlushInterval = defaultCDRFlushInterval
	}
	if opts.FinalFlushDelay <= 0 {
		opts.FinalFlushDelay = defaultCDRFinalDelay
	}
	if opts.WriteTimeout <= 0 {
		opts.WriteTimeout = defaultCDRWriteTimeout
	}
	if opts.MaxPendingRecords <= 0 {
		opts.MaxPendingRecords = maxPendingRecords
	}
	if opts.MaxFlushRecords <= 0 {
		opts.MaxFlushRecords = maxFlushRecords
	}
	w := &Writer{
		repo:          repo,
		logger:        logger,
		finalQueue:    make(chan cdr.Record, defaultCDRFinalSize),
		stop:          make(chan struct{}),
		done:          make(chan struct{}),
		batchSize:     opts.BatchSize,
		flushInterval: opts.FlushInterval,
		finalDelay:    opts.FinalFlushDelay,
		writeTimeout:  opts.WriteTimeout,
		maxPending:    opts.MaxPendingRecords,
		maxFlush:      opts.MaxFlushRecords,
	}
	w.spool = delivery.OpenSpool[cdr.Record](opts.SpoolDir, "calls", logger)
	w.stats = delivery.NewStats(delivery.MetricNames{
		Enqueued: "cdr_enqueued_total",
		Written:  "cdr_written_total",
		Dropped:  "cdr_dropped_total",
		Failed:   "cdr_failed_total",
		Pending:  "cdr_pending",
	})
	return w
}

// Enqueue accepts only final call facts. Progress snapshots are intentionally
// ignored so the archive never contains mutable rows.
func (w *Writer) Enqueue(record cdr.Record) error {
	if w == nil || w.closed.Load() {
		return errors.New("cdr writer is closed")
	}
	if record.Call.CallID == "" {
		w.logger.Warn("cdr record without call uuid dropped", "node", record.Call.Node)
		return errors.New("cdr record without call uuid")
	}
	if !record.Final && record.Call.State != "ended" {
		return nil
	}
	record.Final = true
	if record.FinalizedAt.IsZero() {
		if !record.Call.HangupAt.IsZero() {
			record.FinalizedAt = record.Call.HangupAt
		} else {
			record.FinalizedAt = time.Now()
		}
	}
	key := recordKey(record)
	var spoolErr error
	if err := w.spool.Save(key, record); err != nil {
		w.logger.Error("write cdr spool failed",
			"node", record.Call.Node, "call_id", record.Call.CallID, "error", err)
		spoolErr = fmt.Errorf("save cdr spool: %w", err)
	}
	// Final records are never discarded. If the ingress buffer is full, apply
	// backpressure instead of dropping one; closing calls may wait briefly.
	select {
	case w.finalQueue <- record:
		w.stats.AddEnqueued(1)
		return spoolErr
	case <-w.stop:
		if spoolErr != nil {
			return spoolErr
		}
		return errors.New("cdr writer stopped")
	}
}

// HasSpooled reports whether a durable final record currently exists for one
// call. Startup checkpoint recovery uses it to avoid overwriting a pending
// real final with an interrupted synthetic one.
func (w *Writer) HasSpooled(node, callID string) bool {
	if w == nil {
		return false
	}
	return w.spool.Has(node + "\x00" + callID)
}

func (w *Writer) Start() {
	if w == nil || !w.started.CompareAndSwap(false, true) {
		return
	}
	go w.run()
}

func (w *Writer) run() {
	defer close(w.done)

	pending := make(map[string]cdr.Record)
	w.spool.Replay(func(record cdr.Record) error {
		record.Final = true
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
			w.logger.Warn("cdr flush failed",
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
			if flush(false) {
				deadline := time.Now().Add(recoveryFlushBudget)
				for len(pending) >= w.batchSize && time.Now().Before(deadline) {
					if !flush(true) {
						break
					}
				}
			}
		case <-w.stop:
			stopFinalTimer()
			w.drain(pending)
			w.flushOnStop(pending)
			return
		}
	}
}

func (w *Writer) storePending(pending map[string]cdr.Record, record cdr.Record) {
	key := recordKey(record)
	if _, exists := pending[key]; !exists && len(pending) >= w.maxPending {
		w.logger.Warn("cdr pending buffer exceeds limit with final records",
			"node", record.Call.Node, "call_id", record.Call.CallID, "pending", len(pending))
	}
	pending[key] = record
	w.stats.SetPending(int64(len(pending)))
}

func (w *Writer) drain(pending map[string]cdr.Record) {
	for {
		select {
		case record := <-w.finalQueue:
			w.storePending(pending, record)
		default:
			return
		}
	}
}

func (w *Writer) flush(pending map[string]cdr.Record) error {
	if len(pending) == 0 {
		return nil
	}
	started := time.Now()
	defer func() {
		metrics.ObserveDuration("cdr_flush_duration_seconds", map[string]string{"kind": "calls"}, time.Since(started))
	}()
	defer w.stats.SetPending(int64(len(pending)))
	ctx, cancel := context.WithTimeout(context.Background(), w.writeTimeout)
	defer cancel()

	keys := make([]string, 0, len(pending))
	records := make([]cdr.Record, 0, len(pending))
	maxFlush := w.maxFlush
	if maxFlush <= 0 {
		maxFlush = maxFlushRecords
	}
	for key, record := range pending {
		if len(records) >= maxFlush {
			break
		}
		keys = append(keys, key)
		records = append(records, record)
	}
	if batch, ok := w.repo.(cdr.BatchRepository); ok {
		if err := batch.AppendFinalCalls(ctx, records); err == nil {
			w.stats.AddWritten(uint64(len(records)))
			for _, key := range keys {
				delete(pending, key)
				w.spool.Forget(key)
			}
			return nil
		}
	}

	var firstErr error
	for i, key := range keys {
		record := records[i]
		if err := w.repo.AppendFinalCall(ctx, record); err != nil {
			w.stats.AddFailed(1)
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		w.stats.AddWritten(1)
		delete(pending, key)
		w.spool.Forget(key)
	}
	return firstErr
}

func (w *Writer) flushOnStop(pending map[string]cdr.Record) {
	deadline := time.Now().Add(shutdownFlushTimeout)
	for len(pending) > 0 {
		if time.Now().After(deadline) {
			w.logger.Error("cdr flush on shutdown timed out", "records", len(pending))
			return
		}
		if err := w.flush(pending); err != nil {
			if time.Now().After(deadline) {
				w.logger.Error("cdr flush on shutdown failed",
					"records", len(pending), "error", err)
				return
			}
			w.logger.Warn("cdr flush on shutdown failed, retrying",
				"records", len(pending), "error", err)
			time.Sleep(200 * time.Millisecond)
		}
	}
}

func (w *Writer) Close(ctx context.Context) error {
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

func recordKey(record cdr.Record) string {
	return record.Call.Node + "\x00" + record.Call.CallID
}
