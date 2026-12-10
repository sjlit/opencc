package store

import (
	"context"
	"fmt"
	"time"

	"gorm.io/gorm"

	"github.com/sjlit/opencc/internal/cdr"
	"github.com/sjlit/opencc/internal/store/model"
)

// activeCDRStatuses are the call lifecycle states written by cdr.Sink for a
// call that has not finished. "in_progress" is kept for legacy/manual rows.
var activeCDRStatuses = []string{"initiated", "ringing", "answered", "bridged", "ending", "in_progress"}

// ListStaleCalls returns unfinished calls started before the given epoch.
func (r *CDRRepository) ListStaleCalls(ctx context.Context, before int64, limit int) ([]cdr.StaleCall, error) {
	if limit <= 0 {
		limit = 500
	}
	var rows []model.CDRCall
	if err := r.db.WithContext(ctx).
		Select("node", "call_uuid", "start_epoch").
		Where("status IN ?", activeCDRStatuses).
		Where("start_epoch > 0 AND start_epoch < ?", before).
		Order("start_epoch").
		Limit(limit).
		Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list stale cdr calls: %w", err)
	}
	result := make([]cdr.StaleCall, 0, len(rows))
	for _, row := range rows {
		result = append(result, cdr.StaleCall{
			Node:       row.Node,
			CallUUID:   row.CallUUID,
			StartEpoch: row.StartEpoch,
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
		Where("final = ? AND enqueue_epoch < ?", false, before).
		Updates(map[string]any{
			"result":        "interrupted",
			"final":         true,
			"dequeue_epoch": at,
			"wait_seconds":  gorm.Expr("? - enqueue_epoch", at),
			"updated_at":    time.Now(),
		})
	if result.Error != nil {
		return 0, fmt.Errorf("mark stale cdr queue attempts: %w", result.Error)
	}
	return result.RowsAffected, nil
}

func (r *CDRRepository) MarkCallInterrupted(ctx context.Context, node, callUUID string, at int64, cause string) (bool, error) {
	marked := false
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&model.CDRCall{}).
			Where("node = ? AND call_uuid = ? AND status IN ?", node, callUUID, activeCDRStatuses).
			Updates(map[string]any{
				"status":       "interrupted",
				"hangup_epoch": at,
				"hangup_cause": cause,
				"interrupted":  true,
			})
		if result.Error != nil {
			return fmt.Errorf("mark stale cdr call %s: %w", callUUID, result.Error)
		}
		if result.RowsAffected == 0 {
			return nil
		}
		if err := tx.Model(&model.CDRLeg{}).
			Where("node = ? AND call_uuid = ? AND hangup_epoch = 0", node, callUUID).
			Updates(map[string]any{
				"status":       "ended",
				"hangup_epoch": at,
				"hangup_cause": cause,
				"updated_at":   time.Unix(at, 0),
			}).Error; err != nil {
			return fmt.Errorf("mark stale cdr legs %s: %w", callUUID, err)
		}
		marked = true
		return nil
	})
	if err != nil {
		return false, err
	}
	return marked, nil
}
