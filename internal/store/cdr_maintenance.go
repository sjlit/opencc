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

// MarkStartupInterrupted closes every unfinished CDR call/leg and queue attempt
// left by a previous process. Startup node recovery hangs up all FreeSWITCH
// channels before serving traffic, so no pre-existing unfinished row can still
// represent a tracked call in this process.
func (r *CDRRepository) MarkStartupInterrupted(ctx context.Context, at int64) (int64, error) {
	if at <= 0 {
		at = time.Now().Unix()
	}
	now := time.Unix(at, 0)
	var total int64
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&model.CDRCall{}).
			Where("state IN ?", activeCDRStates).
			Updates(map[string]any{
				"state":        "ended",
				"hangup_epoch": gorm.Expr("CASE WHEN hangup_epoch = 0 THEN ? ELSE hangup_epoch END", at),
				"hangup_cause": gorm.Expr("CASE WHEN hangup_cause = '' THEN ? ELSE hangup_cause END", "PROCESS_RESTART"),
				"end_reason":   gorm.Expr("CASE WHEN end_reason = '' THEN ? ELSE end_reason END", "interrupted"),
				"updated_at":   now,
			})
		if res.Error != nil {
			return fmt.Errorf("mark startup cdr calls interrupted: %w", res.Error)
		}
		total += res.RowsAffected

		legs := tx.Model(&model.CDRLeg{}).
			Where("hangup_epoch = 0").
			Updates(map[string]any{
				"state":        "ended",
				"hangup_epoch": at,
				"hangup_cause": gorm.Expr("CASE WHEN hangup_cause = '' THEN ? ELSE hangup_cause END", "PROCESS_RESTART"),
				"updated_at":   now,
			})
		if legs.Error != nil {
			return fmt.Errorf("mark startup cdr legs interrupted: %w", legs.Error)
		}
		total += legs.RowsAffected

		attempts := tx.Model(&model.CDRQueueAttempt{}).
			Where("finished = ?", false).
			Updates(map[string]any{
				"result":         "interrupted",
				"finished":       true,
				"dequeued_epoch": at,
				"wait_seconds":   gorm.Expr("CASE WHEN ? > enqueued_epoch THEN ? - enqueued_epoch ELSE 0 END", at, at),
				"updated_at":     now,
			})
		if attempts.Error != nil {
			return fmt.Errorf("mark startup queue attempts interrupted: %w", attempts.Error)
		}
		total += attempts.RowsAffected
		return nil
	})
	if err != nil {
		return 0, err
	}
	return total, nil
}
