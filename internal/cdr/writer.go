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
	defaultCDRQueueSize     = 4096
	defaultCDRFinalSize     = 1024
	defaultCDRBatchSize     = 100
	defaultCDRFlushInterval = time.Second
	defaultCDRWriteTimeout  = 5 * time.Second
	maxCDRBackoff           = 30 * time.Second
	shutdownFlushTimeout    = 10 * time.Second
	maxFlushRecords         = 500
	// maxPendingRecords bounds the retry buffer. During a database outage the
	// writer keeps accepting snapshots; without a cap memory would grow with
	// every distinct call.
	maxPendingRecords   = 50000
	recoveryFlushBudget = 2 * time.Second
)

// WriterOptions overrides the default queue and retry limits. Zero fields use
// the package defaults, which match the historical hard-coded values.
type WriterOptions struct {
	QueueSize         int
	BatchSize         int
	FlushInterval     time.Duration
	WriteTimeout      time.Duration
	MaxPendingRecords int
	MaxFlushRecords   int
	SpoolDir          string
}

// Writer batches call snapshots by call and retries failed writes. Enqueue is
// non-blocking so a call actor is never stalled by MySQL.
type Writer struct {
	repo   Repository
	logger *slog.Logger
	spool  *spool.Disk

	queue      chan Record
	finalQueue chan Record
	stop       chan struct{}
	done       chan struct{}

	stopOnce sync.Once
	started  atomic.Bool
	closed   atomic.Bool

	enqueued atomic.Uint64
	written  atomic.Uint64
	dropped  atomic.Uint64
	failed   atomic.Uint64
	pending  atomic.Int64

	enqueuedMetric *atomic.Uint64
	writtenMetric  *atomic.Uint64
	droppedMetric  *atomic.Uint64
	failedMetric   *atomic.Uint64

	batchSize     int
	flushInterval time.Duration
	writeTimeout  time.Duration
	maxPending    int
	maxFlush      int
	// finalized remembers recently closed call keys so a delayed non-final
	// snapshot can never regress a final CDR after the final was flushed.
	finalized map[string]time.Time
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
	if w == nil {
		return WriterStats{}
	}
	return WriterStats{
		Enqueued: w.enqueued.Load(),
		Written:  w.written.Load(),
		Dropped:  w.dropped.Load(),
		Failed:   w.failed.Load(),
		Pending:  w.pending.Load(),
	}
}

func NewWriter(repo Repository, logger *slog.Logger, options ...WriterOptions) *Writer {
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
		queue:         make(chan Record, opts.QueueSize),
		finalQueue:    make(chan Record, defaultCDRFinalSize),
		stop:          make(chan struct{}),
		done:          make(chan struct{}),
		batchSize:     opts.BatchSize,
		flushInterval: opts.FlushInterval,
		writeTimeout:  opts.WriteTimeout,
		maxPending:    opts.MaxPendingRecords,
		maxFlush:      opts.MaxFlushRecords,
	}
	w.spool = spool.New(opts.SpoolDir, logger)
	w.enqueuedMetric = metrics.Counter("cdr_enqueued_total", nil)
	w.writtenMetric = metrics.Counter("cdr_written_total", nil)
	w.droppedMetric = metrics.Counter("cdr_dropped_total", nil)
	w.failedMetric = metrics.Counter("cdr_failed_total", nil)
	metrics.GaugeFunc("cdr_pending", nil, func() int64 {
		return w.pending.Load()
	})
	return w
}

func (w *Writer) Enqueue(record Record) {
	if w.closed.Load() {
		return
	}
	if record.Call.CallID == "" {
		w.logger.Warn("cdr record without call uuid dropped", "node", record.Call.Node)
		return
	}
	if record.Final {
		// Persist a replayable copy before accepting the final record. The
		// spool file is removed only after the database upsert succeeds.
		if w.spool != nil {
			if err := w.spool.Put(recordKey(record), record); err != nil {
				w.logger.Error("write cdr spool failed",
					"node", record.Call.Node, "call_id", record.Call.CallID, "error", err)
			}
		}
		// Final records are never discarded. If the ingress buffer is full,
		// apply backpressure instead of dropping one; closing calls may wait
		// briefly while the writer drains.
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
		w.logger.Warn("cdr queue full, record dropped",
			"node", record.Call.Node, "call_id", record.Call.CallID, "finished", record.Final)
	}
}

// Start launches the flush loop. It must be called before Close.
func (w *Writer) Start() {
	if !w.started.CompareAndSwap(false, true) {
		return
	}
	go w.run()
}

// run flushes batches until Close is called. It deliberately does not use the
// application context: shutdown must close call actors first and only then
// flush their final CDR records.
func (w *Writer) run() {
	defer close(w.done)

	pending := make(map[string]Record)
	if w.spool != nil {
		for _, raw := range w.spool.Load() {
			var record Record
			if err := json.Unmarshal(raw, &record); err != nil {
				w.logger.Warn("decode cdr spool record failed", "error", err)
				continue
			}
			record.Final = true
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
			w.logger.Warn("cdr flush failed",
				"records", len(pending), "backoff", backoff, "error", err)
			backoff *= 2
			if backoff > maxCDRBackoff {
				backoff = maxCDRBackoff
			}
			return false
		}
		// flush deletes only the records it wrote. A capped flush may leave
		// more than maxFlushRecords pending; continue below.
		backoff = w.flushInterval
		return true
	}

	for {
		select {
		case record := <-w.finalQueue:
			w.storePending(pending, record)
			if len(pending) >= w.batchSize {
				flush(false)
			} else if record.Final {
				flush(false)
			}
		case record := <-w.queue:
			w.storePending(pending, record)
			if len(pending) >= w.batchSize {
				flush(false)
			}
		case <-ticker.C:
			if flush(false) {
				// After a database outage, drain the backlog continuously
				// instead of writing one capped batch per tick.
				deadline := time.Now().Add(recoveryFlushBudget)
				for len(pending) >= w.batchSize && time.Now().Before(deadline) {
					if !flush(true) {
						break
					}
				}
			}
		case <-w.stop:
			w.drain(pending)
			w.flushOnStop(pending)
			return
		}
	}
}

func (w *Writer) isFinalized(key string, now time.Time) bool {
	if w.finalized == nil {
		w.finalized = make(map[string]time.Time)
		return false
	}
	if _, ok := w.finalized[key]; ok {
		return true
	}
	// Bound the tombstone map; delayed snapshots arrive within seconds.
	if len(w.finalized) > 10000 {
		for k, at := range w.finalized {
			if now.Sub(at) > 5*time.Minute {
				delete(w.finalized, k)
			}
		}
		if len(w.finalized) > 10000 {
			for k := range w.finalized {
				delete(w.finalized, k)
				break
			}
		}
	}
	return false
}

func (w *Writer) markFinalized(key string, now time.Time) {
	if w.finalized == nil {
		w.finalized = make(map[string]time.Time)
	}
	w.finalized[key] = now
}

// storePending merges a snapshot into the retry buffer. Final records are
// preserved when the buffer is full; older non-final snapshots are evicted
// first because the final snapshot supersedes them.
func (w *Writer) storePending(pending map[string]Record, record Record) {
	key := recordKey(record)
	now := time.Now()
	if !record.Final && w.isFinalized(key, now) {
		return
	}
	existing, exists := pending[key]
	if exists && existing.Final && !record.Final {
		return
	}
	maxPending := w.maxPending
	if maxPending <= 0 {
		maxPending = maxPendingRecords
	}
	if !exists && len(pending) >= maxPending {
		if !record.Final {
			w.dropped.Add(1)
			w.droppedMetric.Add(1)
			w.logger.Warn("cdr pending buffer full, record dropped",
				"node", record.Call.Node, "call_id", record.Call.CallID, "pending", len(pending))
			return
		}
		evicted := false
		for evictKey, evict := range pending {
			if evict.Final {
				continue
			}
			delete(pending, evictKey)
			evicted = true
			break
		}
		if evicted {
			w.dropped.Add(1)
			w.droppedMetric.Add(1)
		} else {
			// Never drop a final record even when every buffered entry is
			// already final; the buffer is allowed to grow temporarily.
			w.logger.Warn("cdr pending buffer exceeds limit with final records",
				"node", record.Call.Node, "call_id", record.Call.CallID, "pending", len(pending))
		}
	}
	pending[key] = record
	if record.Final {
		w.markFinalized(key, now)
	}
	w.pending.Store(int64(len(pending)))
}

func (w *Writer) drain(pending map[string]Record) {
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

func (w *Writer) flush(pending map[string]Record) error {
	if len(pending) == 0 {
		return nil
	}
	defer w.pending.Store(int64(len(pending)))
	ctx, cancel := context.WithTimeout(context.Background(), w.writeTimeout)
	defer cancel()

	// Prefer one transaction for the whole batch. If it fails, fall back to
	// per-call writes so one bad row cannot block every other call's CDR.
	keys := make([]string, 0, len(pending))
	records := make([]Record, 0, len(pending))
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
	if batch, ok := w.repo.(BatchRepository); ok {
		if err := batch.UpsertCalls(ctx, records); err == nil {
			w.written.Add(uint64(len(records)))
			w.writtenMetric.Add(uint64(len(records)))
			for i, key := range keys {
				delete(pending, key)
				if records[i].Final {
					w.spool.Remove(key)
				}
			}
			return nil
		}
	}

	var firstErr error
	for _, key := range keys {
		record := pending[key]
		if err := w.repo.UpsertCall(ctx, record.Call, record.Legs); err != nil {
			w.failed.Add(1)
			w.failedMetric.Add(1)
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		// Keep only failed records for the next attempt. One bad row must not
		// block every other call's CDR.
		w.written.Add(1)
		w.writtenMetric.Add(1)
		delete(pending, key)
		if record.Final {
			w.spool.Remove(key)
		}
	}
	return firstErr
}

func (w *Writer) flushOnStop(pending map[string]Record) {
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

func recordKey(record Record) string {
	return record.Call.Node + "\x00" + record.Call.CallID
}
