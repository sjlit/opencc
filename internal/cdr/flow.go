package cdr

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/google/uuid"

	"github.com/sjlit/opencc/internal/delivery"
	"github.com/sjlit/opencc/internal/metrics"
)

const (
	defaultFlowQueueSize    = 4096
	flowWriteTimeout        = 5 * time.Second
	flowFlushInterval       = time.Second
	shutdownFlowFlushWindow = 10 * time.Second
)

// FlowRecord is one node execution in the flow engine.
type FlowRecord struct {
	Domain        string
	CallStartedAt time.Time
	Node          string
	CallID        string
	RunID         string
	ExecID        string
	Seq           int
	FlowID        string
	FlowVersion   int
	FlowNodeID    string
	Title         string
	Runnable      string
	Arguments     string
	Result        string
	Error         string
	StartedAt     time.Time
	EndedAt       time.Time
}

type FlowRepository interface {
	InsertFlow(ctx context.Context, record FlowRecord) error
}

// FlowBatchRepository is an optional capability for repositories that can
// persist several flow steps in one round trip.
type FlowBatchRepository interface {
	InsertFlows(ctx context.Context, records []FlowRecord) error
}

type FlowWriterOptions struct {
	SpoolDir string
}

type FlowWriter struct {
	repo   FlowRepository
	logger *slog.Logger
	spool  *delivery.Spool[FlowRecord]

	mu       sync.Mutex
	inbox    []FlowRecord
	wake     chan struct{}
	stop     chan struct{}
	done     chan struct{}
	attempts map[string]int

	stopOnce sync.Once
	started  atomic.Bool
	closed   atomic.Bool
}

func NewFlowWriter(repo FlowRepository, logger *slog.Logger, options ...FlowWriterOptions) *FlowWriter {
	if logger == nil {
		logger = slog.Default()
	}
	w := &FlowWriter{
		repo:     repo,
		logger:   logger,
		wake:     make(chan struct{}, 1),
		stop:     make(chan struct{}),
		done:     make(chan struct{}),
		attempts: make(map[string]int),
	}
	if len(options) > 0 {
		w.spool = delivery.OpenSpool[FlowRecord](options[0].SpoolDir, "flow_steps", logger)
	}
	return w
}

func (w *FlowWriter) Enqueue(record FlowRecord) {
	if w == nil || w.closed.Load() {
		return
	}
	if record.ExecID == "" {
		record.ExecID = uuid.NewString()
	}
	// Flow node execution records are final facts; keep them in an unbounded
	// in-memory inbox rather than dropping them when the write side is slow.
	if err := w.spool.Save(flowRecordKey(record), record); err != nil {
		w.logger.Error("write flow cdr spool failed", "call_id", record.CallID, "flow_node_id", record.FlowNodeID, "error", err)
	}
	w.mu.Lock()
	w.inbox = append(w.inbox, record)
	w.mu.Unlock()
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

func (w *FlowWriter) Start() {
	if !w.started.CompareAndSwap(false, true) {
		return
	}
	go w.run()
}

func (w *FlowWriter) run() {
	defer close(w.done)
	pending := make([]FlowRecord, 0, 64)
	w.spool.Replay(func(record FlowRecord) error {
		pending = append(pending, record)
		return nil
	})
	ticker := time.NewTicker(flowFlushInterval)
	defer ticker.Stop()
	drainInbox := func() {
		w.mu.Lock()
		if len(w.inbox) == 0 {
			w.mu.Unlock()
			return
		}
		pending = append(pending, w.inbox...)
		w.inbox = nil
		w.mu.Unlock()
	}
	for {
		select {
		case <-w.wake:
			drainInbox()
			if len(pending) >= 64 {
				pending, _ = w.flush(pending)
			}
		case <-ticker.C:
			drainInbox()
			pending, _ = w.flush(pending)
		case <-w.stop:
			drainInbox()
			deadline := time.Now().Add(shutdownFlowFlushWindow)
			for {
				var ok bool
				pending, ok = w.flush(pending)
				if ok && len(pending) == 0 {
					return
				}
				if time.Now().After(deadline) {
					w.logger.Error("flow cdr flush on shutdown failed",
						"records", len(pending))
					return
				}
				time.Sleep(200 * time.Millisecond)
			}
		}
	}
}

// flush writes records from the front of pending until the queue is empty or
// one write fails. A failed record is rotated to the back so one poison row
// cannot block every later flow CDR write; it is retried on the next tick.
func (w *FlowWriter) flush(pending []FlowRecord) ([]FlowRecord, bool) {
	if len(pending) == 0 {
		return pending, true
	}
	started := time.Now()
	defer func() {
		metrics.ObserveDuration("cdr_flush_duration_seconds", map[string]string{"kind": "flow_steps"}, time.Since(started))
	}()
	total := len(pending)
	if batch, ok := w.repo.(FlowBatchRepository); ok && len(pending) > 1 {
		ctx, cancel := context.WithTimeout(context.Background(), flowWriteTimeout)
		err := batch.InsertFlows(ctx, pending)
		cancel()
		if err == nil {
			for _, record := range pending {
				delete(w.attempts, flowRecordKey(record))
				w.spool.Forget(flowRecordKey(record))
			}
			return pending[:0], true
		}
		// Fall back to per-record writes below. This both persists good rows
		// around a poison row and stops after the first transient failure.
	}
	for processed := 0; processed < total && len(pending) > 0; processed++ {
		record := pending[0]
		ctx, cancel := context.WithTimeout(context.Background(), flowWriteTimeout)
		err := w.repo.InsertFlow(ctx, record)
		cancel()
		if err != nil {
			if isPermanentFlowError(err) {
				w.logger.Error("flow cdr record dropped",
					"call_id", record.CallID,
					"flow_node_id", record.FlowNodeID,
					"error", err,
				)
				delete(w.attempts, flowRecordKey(record))
				w.spool.Forget(flowRecordKey(record))
				pending = pending[1:]
				continue
			}
			if len(pending) > 1 {
				pending = append(pending[1:], record)
			}
			key := flowRecordKey(record)
			w.attempts[key]++
			if w.attempts[key] == 1 {
				w.logger.Warn("flow cdr write failed",
					"call_id", record.CallID,
					"flow_node_id", record.FlowNodeID,
					"error", err,
				)
			} else {
				w.logger.Debug("flow cdr write still failing",
					"call_id", record.CallID,
					"flow_node_id", record.FlowNodeID,
					"attempts", w.attempts[key],
					"error", err,
				)
			}
			return pending, false
		}
		delete(w.attempts, flowRecordKey(record))
		w.spool.Forget(flowRecordKey(record))
		pending = pending[1:]
	}
	return pending, true
}

func isPermanentFlowError(err error) bool {
	var mysqlErr *mysql.MySQLError
	if !errors.As(err, &mysqlErr) {
		return false
	}
	switch mysqlErr.Number {
	case 1048, 1264, 1292, 1366, 1406:
		return true
	default:
		return false
	}
}

func flowRecordKey(record FlowRecord) string {
	if record.ExecID != "" {
		return record.ExecID
	}
	return record.Node + "\x00" + record.CallID + "\x00" + record.FlowNodeID + "\x00" + record.StartedAt.Format(time.RFC3339Nano)
}

func (w *FlowWriter) Close(ctx context.Context) error {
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
