package cdr

import (
	"context"
	"log/slog"
	"time"
)

// StaleCall identifies an in-progress CDR row older than the janitor threshold.
type StaleCall struct {
	Node       string
	CallUUID   string
	StartEpoch int64
}

// MaintenanceRepository is the persistence surface used by the CDR janitor.
type MaintenanceRepository interface {
	ListStaleCalls(ctx context.Context, before int64, limit int) ([]StaleCall, error)
	MarkCallInterrupted(ctx context.Context, node, callUUID string, at int64, cause string) (bool, error)
}

// ChannelLister returns live channel UUIDs for a FreeSWITCH node. ok is false
// when the node is unknown or currently unavailable, in which case the janitor
// must not guess whether its calls are still alive.
type ChannelLister interface {
	Channels(ctx context.Context, node string) (uuids []string, ok bool)
}

// QueueAttemptMaintenanceRepository marks queue attempts that never received a
// terminal update. It is optional so existing maintenance fakes keep working.
type QueueAttemptMaintenanceRepository interface {
	MarkStaleQueueAttempts(ctx context.Context, before, at int64) (int64, error)
}

type JanitorOptions struct {
	Repository MaintenanceRepository
	Channels   ChannelLister
	Logger     *slog.Logger
	StaleAfter time.Duration
	Interval   time.Duration
	BatchSize  int
	Now        func() time.Time
}

// Janitor marks CDR rows that stayed unfinished past the threshold as
// interrupted, but only after checking FreeSWITCH for the channel. It never
// deletes rows and skips nodes whose channel list is unavailable.
type Janitor struct {
	repo       MaintenanceRepository
	channels   ChannelLister
	logger     *slog.Logger
	staleAfter time.Duration
	interval   time.Duration
	batchSize  int
	now        func() time.Time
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
		repo:       opts.Repository,
		channels:   opts.Channels,
		logger:     logger,
		staleAfter: opts.StaleAfter,
		interval:   opts.Interval,
		batchSize:  batchSize,
		now:        now,
	}
}

// Run executes Once on each interval until ctx is cancelled. A non-positive
// interval or stale threshold disables the janitor.
func (j *Janitor) Run(ctx context.Context) {
	if j == nil || j.repo == nil || j.channels == nil || j.interval <= 0 || j.staleAfter <= 0 {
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
	if j == nil || j.repo == nil || j.channels == nil || j.staleAfter <= 0 {
		return result, nil
	}
	now := j.now()
	before := now.Add(-j.staleAfter).Unix()
	if queueRepo, ok := j.repo.(QueueAttemptMaintenanceRepository); ok {
		marked, err := queueRepo.MarkStaleQueueAttempts(ctx, before, now.Unix())
		if err != nil {
			j.logger.Warn("cdr queue attempt janitor failed", "error", err)
		} else if marked > 0 {
			j.logger.Info("cdr queue attempt janitor finished", "marked", marked)
		}
	}
	stale, err := j.repo.ListStaleCalls(ctx, before, j.batchSize)
	if err != nil {
		return result, err
	}
	result.Scanned = len(stale)

	byNode := make(map[string][]StaleCall, 4)
	for _, call := range stale {
		byNode[call.Node] = append(byNode[call.Node], call)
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
			if _, exists := live[call.CallUUID]; exists {
				result.Live++
				continue
			}
			marked, markErr := j.repo.MarkCallInterrupted(ctx, node, call.CallUUID, now.Unix(), "stale_cleanup")
			if markErr != nil {
				result.Errors++
				j.logger.Warn("cdr janitor mark failed",
					"node", node,
					"call_id", call.CallUUID,
					"error", markErr,
				)
				continue
			}
			if marked {
				result.Marked++
			}
		}
	}
	return result, nil
}
