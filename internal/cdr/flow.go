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
	flush := func() bool {
		for len(pending) > 0 {
			ctx, cancel := context.WithTimeout(context.Background(), flowWriteTimeout)
			err := w.repo.InsertFlow(ctx, pending[0])
			cancel()
			if err != nil {
				w.logger.Warn("flow cdr write failed",
					"call_id", pending[0].CallUUID,
					"node_id", pending[0].NodeID,
					"error", err,
				)
				return false
			}
			pending = pending[1:]
		}
		return true
	}
	for {
		select {
		case record := <-w.queue:
			pending = append(pending, record)
			if len(pending) >= 64 {
				flush()
			}
		case <-ticker.C:
			flush()
		case <-w.stop:
			for {
				select {
				case record := <-w.queue:
					pending = append(pending, record)
				default:
					deadline := time.Now().Add(shutdownFlowFlushWindow)
					for {
						if flush() {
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
