// Package workflow contains CDR background workflows that coordinate the
// control-plane store, CDR adapters and durable writers without depending on
// the application composition root.
package workflow

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/sjlit/opencc/internal/cdr"
)

// CheckpointStore is the control-plane checkpoint surface used by recovery.
type CheckpointStore interface {
	ListCallCheckpoints(ctx context.Context, nodes []string) ([]cdr.Record, error)
	ListQueueAttemptCheckpoints(ctx context.Context, nodes []string) ([]cdr.QueueAttemptRecord, error)
	DeleteCallCheckpoint(ctx context.Context, node, callID string) error
	DeleteQueueAttemptCheckpoint(ctx context.Context, id string) error
}

// CallWriter is the durable CDR call writer used during recovery.
type CallWriter interface {
	HasSpooled(node, callID string) bool
	Enqueue(record cdr.Record) error
}

// AttemptWriter is the durable queue-attempt writer used during recovery.
type AttemptWriter interface {
	HasSpooled(id string) bool
	Enqueue(record cdr.QueueAttemptRecord) error
}

// RecoverNode turns checkpoints left for one owned node by a previous process
// into interrupted final facts. It runs after the writers have started (so the
// bounded final queues always have a consumer) and only for nodes owned by this
// instance.
func RecoverNode(
	ctx context.Context,
	checkpoints CheckpointStore,
	callWriter CallWriter,
	attemptWriter AttemptWriter,
	node string,
	at time.Time,
	logger *slog.Logger,
) error {
	if checkpoints == nil || node == "" {
		return nil
	}
	if logger == nil {
		logger = slog.Default()
	}
	if at.IsZero() {
		at = time.Now()
	}
	nodes := []string{node}
	if callWriter != nil {
		calls, err := checkpoints.ListCallCheckpoints(ctx, nodes)
		if err != nil {
			return fmt.Errorf("list cdr call checkpoints for node %s: %w", node, err)
		}
		recovered := 0
		for _, record := range calls {
			recordNode, callID := record.Call.Node, record.Call.CallID
			if recordNode == "" || callID == "" || recordNode != node {
				continue
			}
			if callWriter.HasSpooled(recordNode, callID) {
				_ = checkpoints.DeleteCallCheckpoint(ctx, recordNode, callID)
				continue
			}
			if err := callWriter.Enqueue(cdr.InterruptedRecord(record, at, cdr.CauseProcessRestart)); err != nil {
				logger.Warn("enqueue recovered cdr call failed; keeping checkpoint",
					"node", recordNode, "call_id", callID, "error", err)
				continue
			}
			if err := checkpoints.DeleteCallCheckpoint(ctx, recordNode, callID); err != nil {
				logger.Warn("delete recovered cdr call checkpoint failed",
					"node", recordNode, "call_id", callID, "error", err)
				continue
			}
			recovered++
		}
		if recovered > 0 {
			logger.Info("recovered interrupted cdr call checkpoints", "node", node, "count", recovered)
		}
	}
	if attemptWriter != nil {
		attempts, err := checkpoints.ListQueueAttemptCheckpoints(ctx, nodes)
		if err != nil {
			return fmt.Errorf("list cdr queue attempt checkpoints for node %s: %w", node, err)
		}
		recovered := 0
		for _, record := range attempts {
			if record.ID == "" || record.Node != node {
				continue
			}
			if attemptWriter.HasSpooled(record.ID) {
				_ = checkpoints.DeleteQueueAttemptCheckpoint(ctx, record.ID)
				continue
			}
			if err := attemptWriter.Enqueue(cdr.InterruptedQueueAttempt(record, at)); err != nil {
				logger.Warn("enqueue recovered cdr queue attempt failed; keeping checkpoint",
					"attempt_id", record.ID, "error", err)
				continue
			}
			if err := checkpoints.DeleteQueueAttemptCheckpoint(ctx, record.ID); err != nil {
				logger.Warn("delete recovered cdr queue attempt checkpoint failed",
					"attempt_id", record.ID, "error", err)
				continue
			}
			recovered++
		}
		if recovered > 0 {
			logger.Info("recovered interrupted cdr queue checkpoints", "node", node, "count", recovered)
		}
	}
	return nil
}

// Recoverer processes node-ownership notifications serially.
type Recoverer struct {
	Checkpoints CheckpointStore
	Calls       CallWriter
	Attempts    AttemptWriter
	Logger      *slog.Logger
	Now         func() time.Time
	ch          chan string
}

func NewRecoverer(checkpoints CheckpointStore, calls CallWriter, attempts AttemptWriter, logger *slog.Logger) *Recoverer {
	return &Recoverer{
		Checkpoints: checkpoints, Calls: calls, Attempts: attempts,
		Logger: logger, Now: time.Now, ch: make(chan string, 256),
	}
}

// Notify enqueues a node for checkpoint recovery without blocking the caller
// indefinitely.
func (r *Recoverer) Notify(node string) {
	if r == nil || node == "" {
		return
	}
	select {
	case r.ch <- node:
	default:
		go func() {
			select {
			case r.ch <- node:
			case <-time.After(5 * time.Second):
			}
		}()
	}
}

func (r *Recoverer) Run(ctx context.Context) {
	if r == nil {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case node := <-r.ch:
			now := time.Now
			if r.Now != nil {
				now = r.Now
			}
			if err := RecoverNode(ctx, r.Checkpoints, r.Calls, r.Attempts, node, now(), r.Logger); err != nil {
				if r.Logger != nil {
					r.Logger.Warn("recover cdr checkpoints failed", "node", node, "error", err)
				}
			}
		}
	}
}
