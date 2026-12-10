package store

import (
	"context"
	"fmt"
	"time"

	"gorm.io/gorm"

	"github.com/sjlit/opencc/internal/cdr"
	"github.com/sjlit/opencc/internal/store/model"
)

// activeCDRStates are the call lifecycle states written by cdr.Sink for a
// call that has not finished. "in_progress" is kept for legacy/manual rows.
var activeCDRStates = []string{"initiated", "ringing", "answered", "bridged", "ending", "in_progress"}

// ListStaleCalls returns unfinished calls started before the given epoch.
func (r *CDRRepository) ListStaleCalls(ctx context.Context, before int64, limit int) ([]cdr.StaleCall, error) {
	if limit <= 0 {
		limit = 500
	}
	var rows []model.CDRCall
	if err := r.db.WithContext(ctx).
		Select("node", "call_id", "started_epoch").
		Where("state IN ?", activeCDRStates).
		Where("started_epoch > 0 AND started_epoch < ?", before).
		Order("started_epoch").
		Limit(limit).
		Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list stale cdr calls: %w", err)
	}
	result := make([]cdr.StaleCall, 0, len(rows))
	for _, row := range rows {
		result = append(result, cdr.StaleCall{
			Node:         row.Node,
			CallID:       row.CallID,
			StartedEpoch: row.StartedEpoch,
		})
	}
	return result, nil
}

// MarkCallInterrupted closes one stale call and its still-open legs. It
// reports false when the call was already finalized by a concurrent writer.
// MarkStaleQueueAttempts closes queue attempts that never received a terminal
// update. Calls are process-local, so an attempt older than stale_after cannot
// still be waiting after a restart.
func (r *CDRRepository) MarkStaleQueueAttempts(
	ctx context.Context,
	before, at int64,
) (int64, error) {
	result := r.db.WithContext(ctx).
		Model(&model.CDRQueueAttempt{}).
		Where("finished = ? AND enqueued_epoch < ?", false, before).
		Updates(map[string]any{
			"result":         "interrupted",
			"finished":       true,
			"dequeued_epoch": at,
			"wait_seconds":   gorm.Expr("? - enqueued_epoch", at),
			"updated_at":     time.Now(),
		})
	if result.Error != nil {
		return 0, fmt.Errorf("mark stale cdr queue attempts: %w", result.Error)
	}
	return result.RowsAffected, nil
}

func (r *CDRRepository) MarkCallInterrupted(ctx context.Context, node, callID string, at int64, cause string) (bool, error) {
	unlock := r.locks.lock([]string{node + "\x00" + callID})
	defer unlock()
	marked := false
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&model.CDRCall{}).
			Where("node = ? AND call_id = ? AND state IN ?", node, callID, activeCDRStates).
			Updates(map[string]any{
				"state":        "ended",
				"hangup_epoch": at,
				"hangup_cause": cause,
				"end_reason":   "interrupted",
			})
		if result.Error != nil {
			return fmt.Errorf("mark stale cdr call %s: %w", callID, result.Error)
		}
		if result.RowsAffected == 0 {
			return nil
		}
		if err := tx.Model(&model.CDRLeg{}).
			Where("node = ? AND call_id = ? AND hangup_epoch = 0", node, callID).
			Updates(map[string]any{
				"state":        "ended",
				"hangup_epoch": at,
				"hangup_cause": cause,
				"updated_at":   time.Unix(at, 0),
			}).Error; err != nil {
			return fmt.Errorf("mark stale cdr legs %s: %w", callID, err)
		}
		marked = true
		return nil
	})
	if err != nil {
		return false, err
	}
	return marked, nil
}
