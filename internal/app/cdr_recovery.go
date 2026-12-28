package app

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/sjlit/opencc/internal/cdr"
	"github.com/sjlit/opencc/internal/cdr/pipeline"
	"github.com/sjlit/opencc/internal/store"
	"github.com/sjlit/opencc/internal/timebase"
)

// recoverNodeCDR turns checkpoints left for one owned node by a previous
// process into interrupted final facts. It runs after the writers have
// started (so the bounded final queues always have a consumer) and only for
// nodes owned by this instance, never for nodes owned by another live
// instance.
func recoverNodeCDR(
	ctx context.Context,
	st *store.Store,
	callWriter *pipeline.Writer,
	attemptWriter *pipeline.QueueAttemptWriter,
	node string,
	at time.Time,
	logger *slog.Logger,
) error {
	if st == nil || node == "" {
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
		calls, err := st.ListCallCheckpoints(ctx, nodes)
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
				_ = st.DeleteCallCheckpoint(ctx, recordNode, callID)
				continue
			}
			if err := callWriter.Enqueue(cdr.InterruptedRecord(record, at, cdr.CauseProcessRestart)); err != nil {
				logger.Warn("enqueue recovered cdr call failed; keeping checkpoint",
					"node", recordNode, "call_id", callID, "error", err)
				continue
			}
			if err := st.DeleteCallCheckpoint(ctx, recordNode, callID); err != nil {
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
		attempts, err := st.ListQueueAttemptCheckpoints(ctx, nodes)
		if err != nil {
			return fmt.Errorf("list cdr queue attempt checkpoints for node %s: %w", node, err)
		}
		recovered := 0
		for _, record := range attempts {
			if record.ID == "" || record.Node != node {
				continue
			}
			if attemptWriter.HasSpooled(record.ID) {
				_ = st.DeleteQueueAttemptCheckpoint(ctx, record.ID)
				continue
			}
			if err := attemptWriter.Enqueue(cdr.InterruptedQueueAttempt(record, at)); err != nil {
				logger.Warn("enqueue recovered cdr queue attempt failed; keeping checkpoint",
					"attempt_id", record.ID, "error", err)
				continue
			}
			if err := st.DeleteQueueAttemptCheckpoint(ctx, record.ID); err != nil {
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

func (a *App) notifyCDRNodeOwned(node string) {
	if a == nil || a.store == nil || node == "" || a.cdrRecoveryCh == nil {
		return
	}
	select {
	case a.cdrRecoveryCh <- node:
	default:
		go func() {
			select {
			case a.cdrRecoveryCh <- node:
			case <-time.After(5 * time.Second):
			}
		}()
	}
}

func (a *App) cdrRecoveryLoop(ctx context.Context) {
	if a == nil || a.cdrRecoveryCh == nil {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case node := <-a.cdrRecoveryCh:
			if err := recoverNodeCDR(ctx, a.store, a.cdrWriter, a.queueAttemptWriter, node, timebase.Now(), a.logger); err != nil {
				a.logger.Warn("recover cdr checkpoints failed", "node", node, "error", err)
			}
		}
	}
}
