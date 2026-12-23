package store

import (
	"context"
	"fmt"
	"time"

	"gorm.io/gorm"

	"github.com/sjlit/opencc/internal/reports"
	"github.com/sjlit/opencc/internal/store/model"
	"github.com/sjlit/opencc/internal/timebase"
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
		StartedAt:       timebase.In(row.StartedAt),
		LastSeenAt:      timePtr(row.LastSeenAt),
		EndedAt:         timePtr(row.EndedAt),
		DurationSeconds: row.DurationSeconds,
		EndReason:       row.EndReason,
		UpdatedAt:       timebase.Now(),
	}
	if err := r.db.WithContext(ctx).Create(&m).Error; err != nil {
		return 0, fmt.Errorf("create agent interval: %w", err)
	}
	return m.ID, nil
}

func (r *ReportRepository) CloseInterval(ctx context.Context, id uint64, endedAt time.Time, endReason string) error {
	endedAt = timebase.In(endedAt)
	var row model.AgentStateInterval
	if err := r.db.WithContext(ctx).Where("id = ? AND ended_at IS NULL", id).First(&row).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil
		}
		return fmt.Errorf("load agent interval %d: %w", id, err)
	}
	lastSeen := row.StartedAt
	if endedAt.After(lastSeen) {
		lastSeen = endedAt
	}
	if row.LastSeenAt != nil && row.LastSeenAt.After(lastSeen) {
		lastSeen = *row.LastSeenAt
	}
	var seconds int64
	if endedAt.After(row.StartedAt) {
		seconds = int64(endedAt.Sub(row.StartedAt) / time.Second)
	}
	res := r.db.WithContext(ctx).Model(&model.AgentStateInterval{}).
		Where("id = ? AND ended_at IS NULL", id).
		Updates(map[string]any{
			"ended_at":         endedAt,
			"last_seen_at":     lastSeen,
			"duration_seconds": seconds,
			"end_reason":       endReason,
			"updated_at":       timebase.Now(),
		})
	if res.Error != nil {
		return fmt.Errorf("close agent interval %d: %w", id, res.Error)
	}
	return nil
}

func (r *ReportRepository) TouchIntervals(ctx context.Context, ids []uint64, at time.Time) error {
	if len(ids) == 0 {
		return nil
	}
	return r.db.WithContext(ctx).Model(&model.AgentStateInterval{}).
		Where("id IN ? AND ended_at IS NULL", ids).
		Updates(map[string]any{"last_seen_at": timebase.In(at), "updated_at": timebase.Now()}).Error
}

func (r *ReportRepository) CloseStaleOpen(ctx context.Context, endReason string) (int64, error) {
	var rows []model.AgentStateInterval
	if err := r.db.WithContext(ctx).Where("ended_at IS NULL").Find(&rows).Error; err != nil {
		return 0, fmt.Errorf("list stale agent intervals: %w", err)
	}
	var affected int64
	for _, row := range rows {
		endedAt := row.StartedAt
		if row.LastSeenAt != nil && row.LastSeenAt.After(endedAt) {
			endedAt = *row.LastSeenAt
		}
		var seconds int64
		if endedAt.After(row.StartedAt) {
			seconds = int64(endedAt.Sub(row.StartedAt) / time.Second)
		}
		res := r.db.WithContext(ctx).Model(&model.AgentStateInterval{}).
			Where("id = ? AND ended_at IS NULL", row.ID).
			Updates(map[string]any{
				"ended_at":         endedAt,
				"last_seen_at":     endedAt,
				"duration_seconds": seconds,
				"end_reason":       endReason,
				"updated_at":       timebase.Now(),
			})
		if res.Error != nil {
			return affected, fmt.Errorf("close stale agent interval %d: %w", row.ID, res.Error)
		}
		affected += res.RowsAffected
	}
	return affected, nil
}

func (r *ReportRepository) DeleteClosedIntervalsBefore(ctx context.Context, cutoff time.Time, limit int) (int64, error) {
	if limit <= 0 {
		limit = 1000
	}
	var ids []uint64
	if err := r.db.WithContext(ctx).Model(&model.AgentStateInterval{}).
		Where("ended_at IS NOT NULL AND ended_at < ?", timebase.In(cutoff)).
		Order("id").
		Limit(limit).
		Pluck("id", &ids).Error; err != nil {
		return 0, fmt.Errorf("list expired agent intervals: %w", err)
	}
	var deleted int64
	if len(ids) > 0 {
		res := r.db.WithContext(ctx).Where("id IN ?", ids).Delete(&model.AgentStateInterval{})
		if res.Error != nil {
			return 0, fmt.Errorf("delete expired agent intervals: %w", res.Error)
		}
		deleted = res.RowsAffected
	}
	// Always sweep expired rollups, even when no raw intervals were left in
	// this batch. Otherwise a failed follow-up rollup purge would never be
	// retried once the raw rows are gone.
	if err := r.db.WithContext(ctx).
		Where("bucket_start < ?", timebase.In(cutoff)).
		Delete(&model.ReportAgentStateRollup{}).Error; err != nil {
		return deleted, fmt.Errorf("purge expired agent state rollups: %w", err)
	}
	return deleted, nil
}

// --- reports.QueryStore ---

func (r *ReportRepository) ForEachCallRow(
	ctx context.Context,
	domain string,
	from, to time.Time,
	fn func(reports.CallRow) error,
) error {
	query := r.db.WithContext(ctx).Model(&model.CDRCall{}).
		Select("started_at, direction, answered_at, first_agent_answered_at, bill_seconds, agent_talk_seconds").
		Where("domain = ?", normalizeFlowDomain(domain))
	if !from.IsZero() {
		query = query.Where("started_at >= ?", timebase.In(from))
	}
	if !to.IsZero() {
		query = query.Where("started_at < ?", timebase.In(to))
	}
	rows, err := query.Order("started_at, id").Rows()
	if err != nil {
		return fmt.Errorf("report call rows: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var row reports.CallRow
		var answeredAt, firstAgentAnsweredAt *time.Time
		if err := rows.Scan(
			&row.StartedAt,
			&row.Direction,
			&answeredAt,
			&firstAgentAnsweredAt,
			&row.BillSeconds,
			&row.AgentTalkSeconds,
		); err != nil {
			return fmt.Errorf("scan report call row: %w", err)
		}
		row.StartedAt = timebase.In(row.StartedAt)
		row.AnsweredAt = derefTime(answeredAt)
		row.FirstAgentAnsweredAt = derefTime(firstAgentAnsweredAt)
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
	from, to time.Time,
	queueName string,
	fn func(reports.QueueAttemptRow) error,
) error {
	query := r.db.WithContext(ctx).Model(&model.CDRQueueAttempt{}).
		Select("queue_name, enqueued_at, wait_seconds, service_level_target_seconds, result, finished").
		Where("domain = ?", normalizeFlowDomain(domain))
	if !from.IsZero() {
		query = query.Where("enqueued_at >= ?", timebase.In(from))
	}
	if !to.IsZero() {
		query = query.Where("enqueued_at < ?", timebase.In(to))
	}
	if queueName != "" {
		query = query.Where("queue_name = ?", queueName)
	}
	rows, err := query.Order("enqueued_at, id").Rows()
	if err != nil {
		return fmt.Errorf("report queue attempt rows: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var row reports.QueueAttemptRow
		if err := rows.Scan(
			&row.QueueName,
			&row.EnqueuedAt,
			&row.WaitSeconds,
			&row.ServiceLevelTargetSeconds,
			&row.Result,
			&row.Finished,
		); err != nil {
			return fmt.Errorf("scan report queue attempt row: %w", err)
		}
		row.EnqueuedAt = timebase.In(row.EnqueuedAt)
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
	from, to time.Time,
	userID uint64,
	fn func(reports.AgentLegRow) error,
) error {
	query := r.db.WithContext(ctx).Table("cdr_legs").
		Select("user_id, call_id, device_number, COALESCE(queue_attempt_id, '') AS queue_attempt_id, queue_name, started_at, answered_at, bill_seconds").
		Where("domain = ? AND leg_role = ? AND user_id > 0",
			normalizeFlowDomain(domain), "agent")
	if !from.IsZero() {
		query = query.Where("started_at >= ?", timebase.In(from))
	}
	if !to.IsZero() {
		query = query.Where("started_at < ?", timebase.In(to))
	}
	if userID > 0 {
		query = query.Where("user_id = ?", userID)
	}
	rows, err := query.Order("started_at, id").Rows()
	if err != nil {
		return fmt.Errorf("report agent leg rows: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var row reports.AgentLegRow
		var answeredAt *time.Time
		if err := rows.Scan(
			&row.UserID,
			&row.CallID,
			&row.DeviceNumber,
			&row.QueueAttemptID,
			&row.QueueName,
			&row.StartedAt,
			&answeredAt,
			&row.BillSeconds,
		); err != nil {
			return fmt.Errorf("scan report agent leg row: %w", err)
		}
		row.StartedAt = timebase.In(row.StartedAt)
		row.AnsweredAt = derefTime(answeredAt)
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
	from, to time.Time,
	fn func(reports.StateInterval) error,
) error {
	query := r.db.WithContext(ctx).Model(&model.AgentStateInterval{}).
		Select("id, domain, user_id, device_number, state, pause_reason, call_id, "+
			"started_at, ended_at, last_seen_at, duration_seconds, end_reason").
		Where("domain = ?", normalizeFlowDomain(domain))
	if !from.IsZero() {
		query = query.Where("started_at < ? AND (ended_at IS NULL OR ended_at > ?)", timebase.In(to), timebase.In(from))
	}
	if userID > 0 {
		query = query.Where("user_id = ?", userID)
	}
	rows, err := query.Order("started_at, id").Rows()
	if err != nil {
		return fmt.Errorf("report agent intervals: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var row reports.StateInterval
		var endedAt, lastSeenAt *time.Time
		if err := rows.Scan(
			&row.ID,
			&row.Domain,
			&row.UserID,
			&row.DeviceNumber,
			&row.State,
			&row.PauseReason,
			&row.CallID,
			&row.StartedAt,
			&endedAt,
			&lastSeenAt,
			&row.DurationSeconds,
			&row.EndReason,
		); err != nil {
			return fmt.Errorf("scan report agent interval: %w", err)
		}
		row.StartedAt = timebase.In(row.StartedAt)
		row.EndedAt = derefTime(endedAt)
		row.LastSeenAt = derefTime(lastSeenAt)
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

// PurgeCDRBefore removes one batch of expired calls and all rows attached to
// those calls in a single transaction. Retention by call key prevents orphan
// legs / queue attempts / flow rows when tables are purged on separate clocks.
func (r *CDRRepository) PurgeCDRBefore(ctx context.Context, cutoff time.Time, batch int, node string) (int64, error) {
	if batch <= 0 {
		batch = 1000
	}
	db := r.db.WithContext(ctx)
	nodeFilter := func(q *gorm.DB) *gorm.DB {
		if node != "" {
			return q.Where("node = ?", node)
		}
		return q
	}
	type key struct {
		Node   string
		CallID string
	}
	var calls []model.CDRCall
	q := nodeFilter(db.Model(&model.CDRCall{})).
		Select("node", "call_id").
		Where("started_at < ?", timebase.In(cutoff)).
		Order("started_at, id").
		Limit(batch)
	if err := q.Find(&calls).Error; err != nil {
		return 0, fmt.Errorf("list expired cdr calls: %w", err)
	}
	if len(calls) == 0 {
		cutoffAt := timebase.In(cutoff)
		return 0, r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			for _, rollup := range []any{&model.ReportCallRollup{}, &model.ReportQueueRollup{}, &model.ReportAgentActivityRollup{}} {
				if err := tx.Where("bucket_start < ?", cutoffAt).Delete(rollup).Error; err != nil {
					return fmt.Errorf("purge expired cdr rollups: %w", err)
				}
			}
			return nil
		})
	}
	keys := make([]key, 0, len(calls))
	seen := make(map[key]struct{}, len(calls))
	for _, call := range calls {
		k := key{Node: call.Node, CallID: call.CallID}
		if _, ok := seen[k]; ok {
			continue
		}
		seen[k] = struct{}{}
		keys = append(keys, k)
	}
	var deleted int64
	err := r.transaction(ctx, func(tx *gorm.DB) error {
		for _, k := range keys {
			for _, target := range []any{&model.CDRFlow{}, &model.CDRQueueAttempt{}, &model.CDRLeg{}} {
				if err := tx.Where("node = ? AND call_id = ?", k.Node, k.CallID).Delete(target).Error; err != nil {
					return fmt.Errorf("purge cdr child rows for %s: %w", k.CallID, err)
				}
			}
			res := tx.Where("node = ? AND call_id = ?", k.Node, k.CallID).Delete(&model.CDRCall{})
			if res.Error != nil {
				return fmt.Errorf("purge cdr call %s: %w", k.CallID, res.Error)
			}
			deleted += res.RowsAffected
		}
		cutoffAt := timebase.In(cutoff)
		for _, rollup := range []any{&model.ReportCallRollup{}, &model.ReportQueueRollup{}, &model.ReportAgentActivityRollup{}} {
			if err := tx.Where("bucket_start < ?", cutoffAt).Delete(rollup).Error; err != nil {
				return fmt.Errorf("purge expired cdr rollups: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return deleted, nil
}
