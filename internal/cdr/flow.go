package cdr

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-sql-driver/mysql"
)

const (
	defaultFlowQueueSize    = 4096
	flowWriteTimeout        = 5 * time.Second
	flowFlushInterval       = time.Second
	shutdownFlowFlushWindow = 10 * time.Second
)

// FlowRecord is one node execution in the flow engine.
type FlowRecord struct {
	Domain       string
	Node         string
	CallID       string
	RunID        string
	ExecID       string
	FlowID       string
	FlowVersion  int
	FlowNodeID   string
	Title        string
	Runnable     string
	Arguments    string
	Result       string
	Error        string
	StartedEpoch int64
	EndedEpoch   int64
}

type FlowRepository interface {
	InsertFlow(ctx context.Context, record FlowRecord) error
}

type FlowWriter struct {
	repo   FlowRepository
	logger *slog.Logger

	queue    chan FlowRecord
	stop     chan struct{}
	done     chan struct{}
	attempts map[string]int

	stopOnce sync.Once
	started  atomic.Bool
	closed   atomic.Bool
}

func NewFlowWriter(repo FlowRepository, logger *slog.Logger) *FlowWriter {
	if logger == nil {
		logger = slog.Default()
	}
	return &FlowWriter{
		repo:     repo,
		logger:   logger,
		queue:    make(chan FlowRecord, defaultFlowQueueSize),
		stop:     make(chan struct{}),
		done:     make(chan struct{}),
		attempts: make(map[string]int),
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
			"call_id", record.CallID,
			"flow_node_id", record.FlowNodeID,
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
			if isPermanentFlowError(err) {
				w.logger.Error("flow cdr record dropped",
					"call_id", record.CallID,
					"flow_node_id", record.FlowNodeID,
					"error", err,
				)
				delete(w.attempts, flowRecordKey(record))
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
	return record.Node + "\x00" + record.CallID + "\x00" + record.FlowNodeID + "\x00" + strconv.FormatInt(record.StartedEpoch, 10)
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
