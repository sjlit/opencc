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
	defaultCDRQueueSize     = 4096
	defaultCDRFinalSize     = 1024
	defaultCDRBatchSize     = 100
	defaultCDRFlushInterval = time.Second
	defaultCDRFinalDelay    = 20 * time.Millisecond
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
	FinalFlushDelay   time.Duration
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
	spool  *delivery.Spool[Record]

	queue      chan Record
	finalQueue chan Record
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
		queue:         make(chan Record, opts.QueueSize),
		finalQueue:    make(chan Record, defaultCDRFinalSize),
		stop:          make(chan struct{}),
		done:          make(chan struct{}),
		batchSize:     opts.BatchSize,
		flushInterval: opts.FlushInterval,
		finalDelay:    opts.FinalFlushDelay,
		writeTimeout:  opts.WriteTimeout,
		maxPending:    opts.MaxPendingRecords,
		maxFlush:      opts.MaxFlushRecords,
	}
	w.spool = delivery.OpenSpool[Record](opts.SpoolDir, "calls", logger)
	w.stats = delivery.NewStats(delivery.MetricNames{
		Enqueued: "cdr_enqueued_total",
		Written:  "cdr_written_total",
		Dropped:  "cdr_dropped_total",
		Failed:   "cdr_failed_total",
		Pending:  "cdr_pending",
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
		if err := w.spool.Save(recordKey(record), record); err != nil {
			w.logger.Error("write cdr spool failed",
				"node", record.Call.Node, "call_id", record.Call.CallID, "error", err)
		}
		// Final records are never discarded. If the ingress buffer is full,
		// apply backpressure instead of dropping one; closing calls may wait
		// briefly while the writer drains.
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
	w.spool.Replay(func(record Record) error {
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
		// flush deletes only the records it wrote. A capped flush may leave
		// more than maxFlushRecords pending; continue below.
		pacer.Success()
		return true
	}

	// Final records are no longer flushed one transaction at a time. A short
	// coalescing window lets concurrent call completions share a batch while
	// still providing near-real-time CDR visibility. Large volumes flush as
	// soon as batchSize is reached.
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
			stopFinalTimer()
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
			w.stats.AddDropped(1)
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
			w.stats.AddDropped(1)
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
	w.stats.SetPending(int64(len(pending)))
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
	started := time.Now()
	defer func() {
		metrics.ObserveDuration("cdr_flush_duration_seconds", map[string]string{"kind": "calls"}, time.Since(started))
	}()
	defer w.stats.SetPending(int64(len(pending)))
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
			w.stats.AddWritten(uint64(len(records)))
			for i, key := range keys {
				delete(pending, key)
				if records[i].Final {
					w.spool.Forget(key)
				}
			}
			return nil
		}
	}

	var firstErr error
	for _, key := range keys {
		record := pending[key]
		var err error
		if single, ok := w.repo.(interface {
			UpsertRecord(context.Context, Record) error
		}); ok {
			err = single.UpsertRecord(ctx, record)
		} else {
			err = w.repo.UpsertCall(ctx, record.Call, record.Legs)
		}
		if err != nil {
			w.stats.AddFailed(1)
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		// Keep only failed records for the next attempt. One bad row must not
		// block every other call's CDR.
		w.stats.AddWritten(1)
		delete(pending, key)
		if record.Final {
			w.spool.Forget(key)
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
