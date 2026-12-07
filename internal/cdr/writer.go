package cdr

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"
)

const (
	defaultCDRQueueSize     = 4096
	defaultCDRBatchSize     = 100
	defaultCDRFlushInterval = time.Second
	defaultCDRWriteTimeout  = 5 * time.Second
	maxCDRBackoff           = 30 * time.Second
	shutdownFlushTimeout    = 10 * time.Second
)

// Writer batches call snapshots by call and retries failed writes. Enqueue is
// non-blocking so a call actor is never stalled by MySQL.
type Writer struct {
	repo   Repository
	logger *slog.Logger

	queue chan Record
	stop  chan struct{}
	done  chan struct{}

	stopOnce sync.Once
	started  atomic.Bool
	closed   atomic.Bool

	batchSize     int
	flushInterval time.Duration
	writeTimeout  time.Duration
}

func NewWriter(repo Repository, logger *slog.Logger) *Writer {
	if logger == nil {
		logger = slog.Default()
	}
	return &Writer{
		repo:          repo,
		logger:        logger,
		queue:         make(chan Record, defaultCDRQueueSize),
		stop:          make(chan struct{}),
		done:          make(chan struct{}),
		batchSize:     defaultCDRBatchSize,
		flushInterval: defaultCDRFlushInterval,
		writeTimeout:  defaultCDRWriteTimeout,
	}
}

func (w *Writer) Enqueue(record Record) {
	if w.closed.Load() {
		return
	}
	if record.Call.CallUUID == "" {
		w.logger.Warn("cdr record without call uuid dropped", "node", record.Call.Node)
		return
	}
	select {
	case w.queue <- record:
	default:
		w.logger.Warn("cdr queue full, record dropped",
			"node", record.Call.Node, "call_id", record.Call.CallUUID)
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
	ticker := time.NewTicker(w.flushInterval)
	defer ticker.Stop()

	backoff := w.flushInterval
	var lastAttempt time.Time
	flush := func() {
		if len(pending) == 0 || time.Since(lastAttempt) < backoff {
			return
		}
		lastAttempt = time.Now()
		if err := w.flush(pending); err != nil {
			w.logger.Warn("cdr flush failed",
				"records", len(pending), "backoff", backoff, "error", err)
			backoff *= 2
			if backoff > maxCDRBackoff {
				backoff = maxCDRBackoff
			}
			return
		}
		clear(pending)
		backoff = w.flushInterval
	}

	for {
		select {
		case record := <-w.queue:
			pending[recordKey(record)] = record
			if len(pending) >= w.batchSize {
				flush()
			}
		case <-ticker.C:
			flush()
		case <-w.stop:
			w.drain(pending)
			w.flushOnStop(pending)
			return
		}
	}
}

func (w *Writer) drain(pending map[string]Record) {
	for {
		select {
		case record := <-w.queue:
			pending[recordKey(record)] = record
		default:
			return
		}
	}
}

func (w *Writer) flush(pending map[string]Record) error {
	ctx, cancel := context.WithTimeout(context.Background(), w.writeTimeout)
	defer cancel()
	var firstErr error
	for key, record := range pending {
		if err := w.repo.UpsertCall(ctx, record.Call, record.Legs); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		// Keep only failed records for the next attempt. One bad row must not
		// block every other call's CDR.
		delete(pending, key)
	}
	return firstErr
}

func (w *Writer) flushOnStop(pending map[string]Record) {
	deadline := time.Now().Add(shutdownFlushTimeout)
	for len(pending) > 0 {
		if err := w.flush(pending); err != nil {
			if time.Now().After(deadline) {
				w.logger.Error("cdr flush on shutdown failed",
					"records", len(pending), "error", err)
				return
			}
			w.logger.Warn("cdr flush on shutdown failed, retrying",
				"records", len(pending), "error", err)
			time.Sleep(200 * time.Millisecond)
			continue
		}
		clear(pending)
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
	return record.Call.Node + "\x00" + record.Call.CallUUID
}
