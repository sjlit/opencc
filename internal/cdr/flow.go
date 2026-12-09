package cdr

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"
)

const (
	defaultFlowQueueSize    = 4096
	flowWriteTimeout        = 5 * time.Second
	flowFlushInterval       = time.Second
	shutdownFlowFlushWindow = 10 * time.Second
)

// FlowRecord is one node execution in the flow engine.
type FlowRecord struct {
	Domain     string
	FSNode     string
	CallUUID   string
	ExecID     string
	NodeID     string
	Name       string
	Type       string
	Arguments  string
	Result     string
	Error      string
	StartEpoch int64
	EndEpoch   int64
}

type FlowRepository interface {
	InsertFlow(ctx context.Context, record FlowRecord) error
}

type FlowWriter struct {
	repo   FlowRepository
	logger *slog.Logger

	queue chan FlowRecord
	stop  chan struct{}
	done  chan struct{}

	stopOnce sync.Once
	started  atomic.Bool
	closed   atomic.Bool
}

func NewFlowWriter(repo FlowRepository, logger *slog.Logger) *FlowWriter {
	if logger == nil {
		logger = slog.Default()
	}
	return &FlowWriter{
		repo:   repo,
		logger: logger,
		queue:  make(chan FlowRecord, defaultFlowQueueSize),
		stop:   make(chan struct{}),
		done:   make(chan struct{}),
	}
}

func (w *FlowWriter) Enqueue(record FlowRecord) {
	if w.closed.Load() {
		return
	}
	select {
	case w.queue <- record:
	default:
		w.logger.Warn("flow cdr queue full, record dropped",
			"call_id", record.CallUUID,
			"node_id", record.NodeID,
		)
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
	ticker := time.NewTicker(flowFlushInterval)
	defer ticker.Stop()
	for {
		select {
		case record := <-w.queue:
			pending = append(pending, record)
			if len(pending) >= 64 {
				pending, _ = w.flush(pending)
			}
		case <-ticker.C:
			pending, _ = w.flush(pending)
		case <-w.stop:
			for {
				select {
				case record := <-w.queue:
					pending = append(pending, record)
				default:
					deadline := time.Now().Add(shutdownFlowFlushWindow)
					for {
						var ok bool
						pending, ok = w.flush(pending)
						if ok {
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
	}
}

// flush writes records from the front of pending until the queue is empty or
// one write fails. A failed record is rotated to the back so one poison row
// cannot block every later flow CDR write; it is retried on the next tick.
func (w *FlowWriter) flush(pending []FlowRecord) ([]FlowRecord, bool) {
	total := len(pending)
	for processed := 0; processed < total && len(pending) > 0; processed++ {
		record := pending[0]
		ctx, cancel := context.WithTimeout(context.Background(), flowWriteTimeout)
		err := w.repo.InsertFlow(ctx, record)
		cancel()
		if err != nil {
			if len(pending) > 1 {
				pending = append(pending[1:], record)
			}
			w.logger.Warn("flow cdr write failed",
				"call_id", record.CallUUID,
				"node_id", record.NodeID,
				"error", err,
			)
			return pending, false
		}
		pending = pending[1:]
	}
	return pending, true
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
