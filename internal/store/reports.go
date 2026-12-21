package store

import (
	"context"
	"fmt"

	"gorm.io/gorm"

	"github.com/sjlit/opencc/internal/reports"
	"github.com/sjlit/opencc/internal/store/model"
)

// ReportRepository backs agent state history persistence and report queries.
type ReportRepository struct {
	db *gorm.DB
}

func (s *Store) Reports() *ReportRepository {
	return &ReportRepository{db: s.db}
}

// --- reports.HistoryStore ---

func (r *ReportRepository) CreateInterval(ctx context.Context, row reports.StateInterval) (uint64, error) {
	m := model.AgentStateInterval{
		Domain:          normalizeFlowDomain(row.Domain),
		UserID:          row.UserID,
		DeviceNumber:    row.DeviceNumber,
		State:           row.State,
		PauseReason:     row.PauseReason,
		CallID:          row.CallID,
		StartedEpoch:    row.StartedEpoch,
		LastSeenEpoch:   row.LastSeenEpoch,
		EndedEpoch:      row.EndedEpoch,
		DurationSeconds: row.DurationSeconds,
		EndReason:       row.EndReason,
	}
	if err := r.db.WithContext(ctx).Create(&m).Error; err != nil {
		return 0, fmt.Errorf("create agent interval: %w", err)
	}
	return m.ID, nil
}

func (r *ReportRepository) CloseInterval(ctx context.Context, id uint64, endedEpoch int64, endReason string) error {
	res := r.db.WithContext(ctx).Model(&model.AgentStateInterval{}).
		Where("id = ? AND ended_epoch = 0", id).
		Updates(map[string]any{
			"ended_epoch": endedEpoch,
			"last_seen_epoch": gorm.Expr(
				"CASE WHEN last_seen_epoch < ? THEN ? ELSE last_seen_epoch END",
				endedEpoch, endedEpoch,
			),
			"duration_seconds": gorm.Expr(
				"CASE WHEN ? > started_epoch THEN ? - started_epoch ELSE 0 END",
				endedEpoch, endedEpoch,
			),
			"end_reason": endReason,
		})
	if res.Error != nil {
		return fmt.Errorf("close agent interval %d: %w", id, res.Error)
	}
	return nil
}

func (r *ReportRepository) TouchIntervals(ctx context.Context, ids []uint64, epoch int64) error {
	if len(ids) == 0 {
		return nil
	}
	return r.db.WithContext(ctx).Model(&model.AgentStateInterval{}).
		Where("id IN ? AND ended_epoch = 0", ids).
		Update("last_seen_epoch", gorm.Expr(
			"CASE WHEN last_seen_epoch < ? THEN ? ELSE last_seen_epoch END",
			epoch, epoch,
		)).Error
}

func (r *ReportRepository) CloseStaleOpen(ctx context.Context, endReason string) (int64, error) {
	res := r.db.WithContext(ctx).Model(&model.AgentStateInterval{}).
		Where("ended_epoch = 0").
		Updates(map[string]any{
			"ended_epoch": gorm.Expr(
				"CASE WHEN last_seen_epoch > started_epoch THEN last_seen_epoch ELSE started_epoch END",
			),
			"last_seen_epoch": gorm.Expr(
				"CASE WHEN last_seen_epoch > started_epoch THEN last_seen_epoch ELSE started_epoch END",
			),
			"duration_seconds": gorm.Expr(
				"CASE WHEN last_seen_epoch > started_epoch THEN last_seen_epoch - started_epoch ELSE 0 END",
			),
			"end_reason": endReason,
		})
	if res.Error != nil {
		return 0, fmt.Errorf("close stale agent intervals: %w", res.Error)
	}
	return res.RowsAffected, nil
}

func (r *ReportRepository) DeleteClosedIntervalsBefore(ctx context.Context, cutoffEpoch int64, limit int) (int64, error) {
	if limit <= 0 {
		limit = 1000
	}
	var ids []uint64
	if err := r.db.WithContext(ctx).Model(&model.AgentStateInterval{}).
		Where("ended_epoch > 0 AND ended_epoch < ?", cutoffEpoch).
		Order("id").
		Limit(limit).
		Pluck("id", &ids).Error; err != nil {
		return 0, fmt.Errorf("list expired agent intervals: %w", err)
	}
	if len(ids) == 0 {
		return 0, nil
	}
	res := r.db.WithContext(ctx).Where("id IN ?", ids).Delete(&model.AgentStateInterval{})
	if res.Error != nil {
		return 0, fmt.Errorf("delete expired agent intervals: %w", res.Error)
	}
	return res.RowsAffected, nil
}

// --- reports.QueryStore ---

func (r *ReportRepository) ForEachCallRow(
	ctx context.Context,
	domain string,
	from, to int64,
	fn func(reports.CallRow) error,
) error {
	rows, err := r.db.WithContext(ctx).Model(&model.CDRCall{}).
		Select("started_epoch, direction, answered_epoch, first_agent_answered_epoch, bill_seconds, agent_talk_seconds").
		Where("domain = ? AND started_epoch >= ? AND started_epoch < ?", normalizeFlowDomain(domain), from, to).
		Order("started_epoch, id").
		Rows()
	if err != nil {
		return fmt.Errorf("report call rows: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var row reports.CallRow
		if err := rows.Scan(
			&row.StartedEpoch,
			&row.Direction,
			&row.AnsweredEpoch,
			&row.FirstAgentAnsweredEpoch,
			&row.BillSeconds,
			&row.AgentTalkSeconds,
		); err != nil {
			return fmt.Errorf("scan report call row: %w", err)
		}
		if err := fn(row); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate report call rows: %w", err)
	}
	return nil
}

func (r *ReportRepository) ForEachQueueAttemptRow(
	ctx context.Context,
	domain string,
	from, to int64,
	queueName string,
	fn func(reports.QueueAttemptRow) error,
) error {
	query := r.db.WithContext(ctx).Model(&model.CDRQueueAttempt{}).
		Select("queue_name, enqueued_epoch, wait_seconds, service_level_target_seconds, result, finished").
		Where("domain = ? AND enqueued_epoch >= ? AND enqueued_epoch < ?", normalizeFlowDomain(domain), from, to)
	if queueName != "" {
		query = query.Where("queue_name = ?", queueName)
	}
	rows, err := query.Order("enqueued_epoch, id").Rows()
	if err != nil {
		return fmt.Errorf("report queue attempt rows: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var row reports.QueueAttemptRow
		if err := rows.Scan(
			&row.QueueName,
			&row.EnqueuedEpoch,
			&row.WaitSeconds,
			&row.ServiceLevelTargetSeconds,
			&row.Result,
			&row.Finished,
		); err != nil {
			return fmt.Errorf("scan report queue attempt row: %w", err)
		}
		if err := fn(row); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate report queue attempt rows: %w", err)
	}
	return nil
}

func (r *ReportRepository) ForEachAgentLegRow(
	ctx context.Context,
	domain string,
	from, to int64,
	userID uint64,
	fn func(reports.AgentLegRow) error,
) error {
	query := r.db.WithContext(ctx).Table("cdr_legs").
		Select("user_id, call_id, device_number, COALESCE(queue_attempt_id, '') AS queue_attempt_id, queue_name, started_epoch, answered_epoch, bill_seconds").
		Where("domain = ? AND leg_role = ? AND user_id > 0 AND started_epoch >= ? AND started_epoch < ?",
			normalizeFlowDomain(domain), "agent", from, to)
	if userID > 0 {
		query = query.Where("user_id = ?", userID)
	}
	rows, err := query.Order("started_epoch, id").Rows()
	if err != nil {
		return fmt.Errorf("report agent leg rows: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var row reports.AgentLegRow
		if err := rows.Scan(
			&row.UserID,
			&row.CallID,
			&row.DeviceNumber,
			&row.QueueAttemptID,
			&row.QueueName,
			&row.StartedEpoch,
			&row.AnsweredEpoch,
			&row.BillSeconds,
		); err != nil {
			return fmt.Errorf("scan report agent leg row: %w", err)
		}
		if err := fn(row); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate report agent leg rows: %w", err)
	}
	return nil
}

func (r *ReportRepository) ForEachAgentInterval(
	ctx context.Context,
	domain string,
	userID uint64,
	from, to int64,
	fn func(reports.StateInterval) error,
) error {
	query := r.db.WithContext(ctx).Model(&model.AgentStateInterval{}).
		Select("id, domain, user_id, device_number, state, pause_reason, call_id, "+
			"started_epoch, ended_epoch, last_seen_epoch, duration_seconds, end_reason").
		Where("domain = ? AND started_epoch < ? AND (ended_epoch = 0 OR ended_epoch > ?)",
			normalizeFlowDomain(domain), to, from)
	if userID > 0 {
		query = query.Where("user_id = ?", userID)
	}
	rows, err := query.Order("started_epoch, id").Rows()
	if err != nil {
		return fmt.Errorf("report agent intervals: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var row reports.StateInterval
		if err := rows.Scan(
			&row.ID,
			&row.Domain,
			&row.UserID,
			&row.DeviceNumber,
			&row.State,
			&row.PauseReason,
			&row.CallID,
			&row.StartedEpoch,
			&row.EndedEpoch,
			&row.LastSeenEpoch,
			&row.DurationSeconds,
			&row.EndReason,
		); err != nil {
			return fmt.Errorf("scan report agent interval: %w", err)
		}
		if err := fn(row); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate report agent intervals: %w", err)
	}
	return nil
}

func (r *ReportRepository) ReportAgentUsers(ctx context.Context, domain string) ([]reports.UserRow, error) {
	var rows []model.User
	if err := r.db.WithContext(ctx).
		Where("domain = ? AND role = ?", normalizeFlowDomain(domain), UserRoleAgent).
		Order("id").
		Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("report agent users: %w", err)
	}
	result := make([]reports.UserRow, 0, len(rows))
	for _, row := range rows {
		result = append(result, reports.UserRow{
			UserID:      row.ID,
			Username:    row.Username,
			DisplayName: row.DisplayName,
			Enabled:     row.Enabled,
		})
	}
	return result, nil
}

// PurgeCDRBefore removes one batch from each CDR table older than the cutoff.
// It is used by the retention manager in a loop until no rows remain.
func (r *CDRRepository) PurgeCDRBefore(ctx context.Context, cutoffEpoch int64, batch int, node string) (int64, error) {
	if batch <= 0 {
		batch = 1000
	}
	db := r.db.WithContext(ctx)
	var total int64
	nodeFilter := func(q *gorm.DB) *gorm.DB {
		if node != "" {
			return q.Where("node = ?", node)
		}
		return q
	}

	// cdr_flows
	var flowIDs []uint64
	if err := nodeFilter(db.Model(&model.CDRFlow{})).
		Where("started_epoch < ?", cutoffEpoch).Order("id").Limit(batch).
		Pluck("id", &flowIDs).Error; err != nil {
		return total, fmt.Errorf("list expired cdr flows: %w", err)
	}
	if len(flowIDs) > 0 {
		res := db.Where("id IN ?", flowIDs).Delete(&model.CDRFlow{})
		if res.Error != nil {
			return total, fmt.Errorf("purge cdr flows: %w", res.Error)
		}
		total += res.RowsAffected
	}

	// cdr_queue_attempts (string primary key)
	var attemptIDs []string
	if err := nodeFilter(db.Model(&model.CDRQueueAttempt{})).
		Where("enqueued_epoch < ?", cutoffEpoch).Order("id").Limit(batch).
		Pluck("id", &attemptIDs).Error; err != nil {
		return total, fmt.Errorf("list expired queue attempts: %w", err)
	}
	if len(attemptIDs) > 0 {
		res := db.Where("id IN ?", attemptIDs).Delete(&model.CDRQueueAttempt{})
		if res.Error != nil {
			return total, fmt.Errorf("purge queue attempts: %w", res.Error)
		}
		total += res.RowsAffected
	}

	// cdr_legs
	var legIDs []uint64
	if err := nodeFilter(db.Model(&model.CDRLeg{})).
		Where("started_epoch < ?", cutoffEpoch).Order("id").Limit(batch).
		Pluck("id", &legIDs).Error; err != nil {
		return total, fmt.Errorf("list expired cdr legs: %w", err)
	}
	if len(legIDs) > 0 {
		res := db.Where("id IN ?", legIDs).Delete(&model.CDRLeg{})
		if res.Error != nil {
			return total, fmt.Errorf("purge cdr legs: %w", res.Error)
		}
		total += res.RowsAffected
	}

	// cdr_calls
	var callIDs []uint64
	if err := nodeFilter(db.Model(&model.CDRCall{})).
		Where("started_epoch < ?", cutoffEpoch).Order("id").Limit(batch).
		Pluck("id", &callIDs).Error; err != nil {
		return total, fmt.Errorf("list expired cdr calls: %w", err)
	}
	if len(callIDs) > 0 {
		res := db.Where("id IN ?", callIDs).Delete(&model.CDRCall{})
		if res.Error != nil {
			return total, fmt.Errorf("purge cdr calls: %w", res.Error)
		}
		total += res.RowsAffected
	}
	return total, nil
}
