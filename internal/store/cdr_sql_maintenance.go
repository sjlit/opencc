package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	"github.com/sjlit/opencc/internal/cdr"
	"github.com/sjlit/opencc/internal/store/model"
)

// activeCDRStates are the call lifecycle states written by cdr.Sink for a
// call that has not finished. "in_progress" is kept for legacy/manual rows.
var activeCDRStates = []string{"initiated", "ringing", "answered", "bridged", "ending", "in_progress"}

// ListStaleCalls returns unfinished calls started before the given time.
func (r *sqlCDRBackend) ListStaleCalls(ctx context.Context, before time.Time, limit int) ([]cdr.StaleCall, error) {
	if limit <= 0 {
		limit = 500
	}
	var rows []model.CDRCall
	if err := r.db.WithContext(ctx).
		Select("node", "call_id", "started_at").
		Where("state IN ?", activeCDRStates).
		Where("started_at < ?", before).
		Order("started_at").
		Limit(limit).
		Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list stale cdr calls: %w", err)
	}
	result := make([]cdr.StaleCall, 0, len(rows))
	for _, row := range rows {
		result = append(result, cdr.StaleCall{
			Node:      row.Node,
			CallID:    row.CallID,
			StartedAt: row.StartedAt,
		})
	}
	return result, nil
}

// MarkStaleQueueAttempts closes queue attempts that never received a terminal
// update. Calls are process-local, so an attempt older than stale_after cannot
// still be waiting after a restart.
func (r *sqlCDRBackend) MarkStaleQueueAttempts(
	ctx context.Context,
	before, at time.Time,
) (int64, error) {
	if at.IsZero() {
		at = time.Now()
	}
	var rows []model.CDRQueueAttempt
	if err := r.db.WithContext(ctx).
		Select("id", "domain", "enqueued_at").
		Where("finished = ? AND enqueued_at < ?", false, before).
		Find(&rows).Error; err != nil {
		return 0, fmt.Errorf("list stale cdr queue attempts: %w", err)
	}
	var total int64
	marked := make([]model.CDRQueueAttempt, 0, len(rows))
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, row := range rows {
			wait := int64(0)
			if at.After(row.EnqueuedAt) {
				wait = int64(at.Sub(row.EnqueuedAt) / time.Second)
			}
			res := tx.Model(&model.CDRQueueAttempt{}).
				Where("id = ? AND finished = ?", row.ID, false).
				Updates(map[string]any{
					"result":       "interrupted",
					"finished":     true,
					"dequeued_at":  at,
					"finalized_at": at,
					"wait_seconds": wait,
					"updated_at":   at,
				})
			if res.Error != nil {
				return fmt.Errorf("mark stale cdr queue attempt %s: %w", row.ID, res.Error)
			}
			total += res.RowsAffected
			if res.RowsAffected > 0 {
				marked = append(marked, model.CDRQueueAttempt{
					ID: row.ID, Domain: row.Domain, EnqueuedAt: row.EnqueuedAt, Finished: true,
				})
			}
		}
		return markQueueAttemptsDirtyTx(tx, marked)
	})
	if err != nil {
		return 0, err
	}
	return total, nil
}

// MarkCallInterrupted closes one stale call and its still-open legs. It
// reports false when the call was already finalized by a concurrent writer.
func (r *sqlCDRBackend) MarkCallInterrupted(
	ctx context.Context,
	node, callID string,
	at time.Time,
	cause string,
) (bool, error) {
	unlock := r.locks.lock([]string{node + "\x00" + callID})
	defer unlock()
	marked := false
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var call model.CDRCall
		if err := tx.Select("domain", "started_at").
			Where("node = ? AND call_id = ? AND state IN ?", node, callID, activeCDRStates).
			First(&call).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return fmt.Errorf("load stale cdr call %s: %w", callID, err)
		}
		var legs []model.CDRLeg
		if err := tx.Select("domain", "started_at").
			Where("node = ? AND call_id = ? AND hangup_at IS NULL", node, callID).
			Find(&legs).Error; err != nil {
			return fmt.Errorf("load stale cdr legs %s: %w", callID, err)
		}
		result := tx.Model(&model.CDRCall{}).
			Where("node = ? AND call_id = ? AND state IN ?", node, callID, activeCDRStates).
			Updates(map[string]any{
				"state":        "ended",
				"hangup_at":    at,
				"finalized_at": at,
				"hangup_cause": cause,
				"end_reason":   "interrupted",
				"updated_at":   at,
			})
		if result.Error != nil {
			return fmt.Errorf("mark stale cdr call %s: %w", callID, result.Error)
		}
		if result.RowsAffected == 0 {
			return nil
		}
		if err := tx.Model(&model.CDRLeg{}).
			Where("node = ? AND call_id = ? AND hangup_at IS NULL", node, callID).
			Updates(map[string]any{
				"state":        "ended",
				"hangup_at":    at,
				"hangup_cause": cause,
				"updated_at":   at,
			}).Error; err != nil {
			return fmt.Errorf("mark stale cdr legs %s: %w", callID, err)
		}
		marks := make(map[reportDirtyKey]struct{})
		if domain := normalizeFlowDomain(call.Domain); domain != "" && !call.StartedAt.IsZero() {
			addReportMark(marks, model.ReportKindCalls, domain, call.StartedAt)
		}
		for _, leg := range legs {
			domain := normalizeFlowDomain(leg.Domain)
			if domain == "" {
				domain = normalizeFlowDomain(call.Domain)
			}
			if domain != "" && !leg.StartedAt.IsZero() {
				addReportMark(marks, model.ReportKindAgentActivity, domain, leg.StartedAt)
			}
		}
		if err := markReportBucketsDirty(tx, marks); err != nil {
			return err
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
func (r *sqlCDRBackend) MarkStartupInterrupted(ctx context.Context, at time.Time) (int64, error) {
	if at.IsZero() {
		at = time.Now()
	}
	total := int64(0)
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var activeCalls []model.CDRCall
		if err := tx.Select("domain", "started_at").Where("state IN ?", activeCDRStates).Find(&activeCalls).Error; err != nil {
			return fmt.Errorf("list startup cdr calls: %w", err)
		}
		var openLegs []model.CDRLeg
		if err := tx.Select("domain", "started_at").Where("hangup_at IS NULL").Find(&openLegs).Error; err != nil {
			return fmt.Errorf("list startup cdr legs: %w", err)
		}
		var openAttempts []model.CDRQueueAttempt
		if err := tx.Select("id", "domain", "enqueued_at").
			Where("finished = ?", false).
			Find(&openAttempts).Error; err != nil {
			return fmt.Errorf("list startup queue attempts: %w", err)
		}
		res := tx.Model(&model.CDRCall{}).
			Where("state IN ?", activeCDRStates).
			Updates(map[string]any{
				"state":        "ended",
				"hangup_at":    gorm.Expr("COALESCE(hangup_at, ?)", at),
				"finalized_at": gorm.Expr("COALESCE(finalized_at, ?)", at),
				"hangup_cause": gorm.Expr("CASE WHEN hangup_cause = '' THEN ? ELSE hangup_cause END", "PROCESS_RESTART"),
				"end_reason":   gorm.Expr("CASE WHEN end_reason = '' THEN ? ELSE end_reason END", "interrupted"),
				"updated_at":   at,
			})
		if res.Error != nil {
			return fmt.Errorf("mark startup cdr calls interrupted: %w", res.Error)
		}
		total += res.RowsAffected

		legs := tx.Model(&model.CDRLeg{}).
			Where("hangup_at IS NULL").
			Updates(map[string]any{
				"state":        "ended",
				"hangup_at":    at,
				"hangup_cause": gorm.Expr("CASE WHEN hangup_cause = '' THEN ? ELSE hangup_cause END", "PROCESS_RESTART"),
				"updated_at":   at,
			})
		if legs.Error != nil {
			return fmt.Errorf("mark startup cdr legs interrupted: %w", legs.Error)
		}
		total += legs.RowsAffected

		markedAttempts := make([]model.CDRQueueAttempt, 0, len(openAttempts))
		for _, attempt := range openAttempts {
			wait := int64(0)
			if at.After(attempt.EnqueuedAt) {
				wait = int64(at.Sub(attempt.EnqueuedAt) / time.Second)
			}
			res := tx.Model(&model.CDRQueueAttempt{}).
				Where("id = ? AND finished = ?", attempt.ID, false).
				Updates(map[string]any{
					"result":       "interrupted",
					"finished":     true,
					"dequeued_at":  at,
					"finalized_at": at,
					"wait_seconds": wait,
					"updated_at":   at,
				})
			if res.Error != nil {
				return fmt.Errorf("mark startup queue attempt interrupted %s: %w", attempt.ID, res.Error)
			}
			total += res.RowsAffected
			if res.RowsAffected > 0 {
				markedAttempts = append(markedAttempts, model.CDRQueueAttempt{
					ID: attempt.ID, Domain: attempt.Domain, EnqueuedAt: attempt.EnqueuedAt, Finished: true,
				})
			}
		}
		marks := make(map[reportDirtyKey]struct{})
		for _, call := range activeCalls {
			if domain := normalizeFlowDomain(call.Domain); domain != "" && !call.StartedAt.IsZero() {
				addReportMark(marks, model.ReportKindCalls, domain, call.StartedAt)
			}
		}
		for _, leg := range openLegs {
			if domain := normalizeFlowDomain(leg.Domain); domain != "" && !leg.StartedAt.IsZero() {
				addReportMark(marks, model.ReportKindAgentActivity, domain, leg.StartedAt)
			}
		}
		if err := markQueueAttemptsDirtyTx(tx, markedAttempts); err != nil {
			return err
		}
		return markReportBucketsDirty(tx, marks)
	})
	if err != nil {
		return 0, err
	}
	return total, nil
}
