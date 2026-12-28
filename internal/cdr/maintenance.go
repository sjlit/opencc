package cdr

import (
	"context"
	"log/slog"
	"time"
)

// CheckpointRepository is the control-plane persistence used by the CDR
// janitor. It only reads and removes short-lived active-call checkpoints.
type CheckpointRepository interface {
	StaleCallCheckpoints(ctx context.Context, before time.Time, limit int) ([]Record, error)
	DeleteCallCheckpoint(ctx context.Context, node, callID string) error
	StaleQueueAttemptCheckpoints(ctx context.Context, before time.Time) ([]QueueAttemptRecord, error)
	DeleteQueueAttemptCheckpoint(ctx context.Context, id string) error
}

// ChannelLister returns live channel UUIDs for a FreeSWITCH node. ok is false
// when the node is unknown or currently unavailable, in which case the janitor
// must not guess whether its calls are still alive.
type ChannelLister interface {
	Channels(ctx context.Context, node string) (uuids []string, ok bool)
}

type JanitorOptions struct {
	Checkpoints CheckpointRepository
	Calls       *Writer
	Attempts    *QueueAttemptWriter
	Channels    ChannelLister
	Logger      *slog.Logger
	StaleAfter  time.Duration
	Interval    time.Duration
	BatchSize   int
	Now         func() time.Time
}

// Janitor recovers stale active-call and queue-attempt checkpoints by
// synthesizing interrupted final facts into the durable spool and deleting
// the checkpoint. It never mutates an archived CDR fact.
type Janitor struct {
	checkpoints CheckpointRepository
	calls       *Writer
	attempts    *QueueAttemptWriter
	channels    ChannelLister
	logger      *slog.Logger
	staleAfter  time.Duration
	interval    time.Duration
	batchSize   int
	now         func() time.Time
}

type JanitorResult struct {
	Scanned int
	Live    int
	Marked  int
	Errors  int
}

func NewJanitor(opts JanitorOptions) *Janitor {
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	batchSize := opts.BatchSize
	if batchSize <= 0 {
		batchSize = 500
	}
	return &Janitor{
		checkpoints: opts.Checkpoints,
		calls:       opts.Calls,
		attempts:    opts.Attempts,
		channels:    opts.Channels,
		logger:      logger,
		staleAfter:  opts.StaleAfter,
		interval:    opts.Interval,
		batchSize:   batchSize,
		now:         now,
	}
}

// Run executes Once on each interval until ctx is cancelled.
func (j *Janitor) Run(ctx context.Context) {
	if j == nil || j.checkpoints == nil || j.channels == nil || j.interval <= 0 || j.staleAfter <= 0 {
		return
	}
	ticker := time.NewTicker(j.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			result, err := j.Once(ctx)
			if err != nil {
				j.logger.Warn("cdr janitor failed", "error", err)
				continue
			}
			if result.Marked > 0 || result.Errors > 0 {
				j.logger.Info("cdr janitor finished",
					"scanned", result.Scanned,
					"live", result.Live,
					"marked", result.Marked,
					"errors", result.Errors,
				)
			}
		}
	}
}

func (j *Janitor) Once(ctx context.Context) (JanitorResult, error) {
	var result JanitorResult
	if j == nil || j.checkpoints == nil || j.channels == nil || j.staleAfter <= 0 {
		return result, nil
	}
	now := j.now()
	before := now.Add(-j.staleAfter)
	if j.attempts != nil {
		attempts, err := j.checkpoints.StaleQueueAttemptCheckpoints(ctx, before)
		if err != nil {
			j.logger.Warn("cdr queue attempt checkpoint scan failed", "error", err)
		} else {
			for _, record := range attempts {
				if j.attempts.HasSpooled(record.ID) {
					_ = j.checkpoints.DeleteQueueAttemptCheckpoint(ctx, record.ID)
					continue
				}
				final := InterruptedQueueAttempt(record, now)
				j.attempts.Enqueue(final)
				if err := j.checkpoints.DeleteQueueAttemptCheckpoint(ctx, record.ID); err != nil {
					result.Errors++
					j.logger.Warn("cdr queue checkpoint delete failed", "attempt_id", record.ID, "error", err)
					continue
				}
				result.Marked++
			}
		}
	}
	stale, err := j.checkpoints.StaleCallCheckpoints(ctx, before, j.batchSize)
	if err != nil {
		return result, err
	}
	result.Scanned = len(stale)

	byNode := make(map[string][]Record, 4)
	for _, call := range stale {
		byNode[call.Call.Node] = append(byNode[call.Call.Node], call)
	}
	for node, calls := range byNode {
		uuids, ok := j.channels.Channels(ctx, node)
		if !ok {
			j.logger.Debug("cdr janitor skipped unavailable node", "node", node, "calls", len(calls))
			continue
		}
		live := make(map[string]struct{}, len(uuids))
		for _, uuid := range uuids {
			live[uuid] = struct{}{}
		}
		for _, call := range calls {
			if _, exists := live[call.Call.CallID]; exists {
				result.Live++
				continue
			}
			if j.calls == nil {
				continue
			}
			if j.calls.HasSpooled(call.Call.Node, call.Call.CallID) {
				_ = j.checkpoints.DeleteCallCheckpoint(ctx, call.Call.Node, call.Call.CallID)
				continue
			}
			final := InterruptedRecord(call, now, CauseStaleCleanup)
			j.calls.Enqueue(final)
			if err := j.checkpoints.DeleteCallCheckpoint(ctx, call.Call.Node, call.Call.CallID); err != nil {
				result.Errors++
				j.logger.Warn("cdr call checkpoint delete failed",
					"node", call.Call.Node, "call_id", call.Call.CallID, "error", err)
				continue
			}
			result.Marked++
		}
	}
	return result, nil
}
