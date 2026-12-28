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

func (r *sqlCDRBackend) ForEachCallRow(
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
		query = query.Where("call_month >= ?", timebase.MonthKey(from))
	}
	if !to.IsZero() {
		query = query.Where("started_at < ?", timebase.In(to))
		query = query.Where("call_month <= ?", timebase.MonthKey(to.Add(-time.Nanosecond)))
	}
	rows, err := query.Order("started_at, call_id").Rows()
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

func (r *sqlCDRBackend) ForEachQueueAttemptRow(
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
		query = query.Where("call_month >= ?", timebase.MonthKey(from.AddDate(0, -2, 0)))
	}
	if !to.IsZero() {
		query = query.Where("enqueued_at < ?", timebase.In(to))
		query = query.Where("call_month <= ?", timebase.MonthKey(to))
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

func (r *sqlCDRBackend) ForEachAgentLegRow(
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
		query = query.Where("call_month >= ?", timebase.MonthKey(from.AddDate(0, -2, 0)))
	}
	if !to.IsZero() {
		query = query.Where("started_at < ?", timebase.In(to))
		query = query.Where("call_month <= ?", timebase.MonthKey(to))
	}
	if userID > 0 {
		query = query.Where("user_id = ?", userID)
	}
	rows, err := query.Order("started_at, call_id").Rows()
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

// PurgeCDRBefore removes one batch of expired calls and their children from
// the SQL backend, plus expired flow steps. Answered-call attribution is
// computed from facts at rollup time for both backends; there is no separate
// attribution table.
func (r *sqlCDRBackend) PurgeCDRBefore(ctx context.Context, cutoff time.Time, batch int, node string) (int64, error) {
	if batch <= 0 {
		batch = 1000
	}
	cutoffAt := timebase.In(cutoff)
	cutoffBucket := timebase.StartOfHour(cutoffAt)
	db := r.db.WithContext(ctx)
	nodeFilter := func(q *gorm.DB) *gorm.DB {
		if node != "" {
			return q.Where("node = ?", node)
		}
		return q
	}
	type callRow struct {
		Node      string
		CallID    string
		Domain    string
		StartedAt time.Time
	}
	var calls []callRow
	q := nodeFilter(db.Model(&model.CDRCall{})).
		Select("node", "call_id", "domain", "started_at").
		Where("started_at < ?", cutoffAt).
		Order("started_at, call_id").
		Limit(batch)
	if err := q.Find(&calls).Error; err != nil {
		return 0, fmt.Errorf("list expired cdr calls: %w", err)
	}
	keys := make([]nodeCallPair, 0, len(calls))
	seen := make(map[nodeCallPair]struct{}, len(calls))
	callDomain := make(map[nodeCallPair]string, len(calls))
	for _, call := range calls {
		k := nodeCallPair{Node: call.Node, CallID: call.CallID}
		if _, ok := seen[k]; ok {
			continue
		}
		seen[k] = struct{}{}
		callDomain[k] = normalizeFlowDomain(call.Domain)
		keys = append(keys, k)
	}
	var deleted int64
	err := r.transaction(ctx, func(tx *gorm.DB) error {
		marks := make(map[reportDirtyKey]struct{})
		for _, call := range calls {
			domain := normalizeFlowDomain(call.Domain)
			if domain == "" {
				continue
			}
			if !call.StartedAt.Before(cutoffBucket) {
				addReportMark(marks, model.ReportKindCalls, domain, call.StartedAt)
			}
		}
		for start := 0; start < len(keys); start += 200 {
			end := start + 200
			if end > len(keys) {
				end = len(keys)
			}
			chunk := keys[start:end]
			var legs []struct {
				Node      string
				CallID    string
				Domain    string
				StartedAt time.Time
			}
			if err := nodeCallPairQuery(tx.Model(&model.CDRLeg{}).
				Select("node", "call_id", "domain", "started_at"), chunk).Find(&legs).Error; err != nil {
				return fmt.Errorf("load purge leg times: %w", err)
			}
			for _, leg := range legs {
				domain := normalizeFlowDomain(leg.Domain)
				if domain == "" {
					domain = callDomain[nodeCallPair{Node: leg.Node, CallID: leg.CallID}]
				}
				if domain != "" && !leg.StartedAt.Before(cutoffBucket) {
					addReportMark(marks, model.ReportKindAgentActivity, domain, leg.StartedAt)
				}
			}
			var attempts []struct {
				Node       string
				CallID     string
				Domain     string
				EnqueuedAt time.Time
			}
			if err := nodeCallPairQuery(tx.Model(&model.CDRQueueAttempt{}).
				Select("node", "call_id", "domain", "enqueued_at"), chunk).Find(&attempts).Error; err != nil {
				return fmt.Errorf("load purge attempt times: %w", err)
			}
			for _, attempt := range attempts {
				domain := normalizeFlowDomain(attempt.Domain)
				if domain == "" {
					domain = callDomain[nodeCallPair{Node: attempt.Node, CallID: attempt.CallID}]
				}
				if domain != "" && !attempt.EnqueuedAt.Before(cutoffBucket) {
					addReportMark(marks, model.ReportKindQueues, domain, attempt.EnqueuedAt)
				}
			}
			for _, target := range []any{&model.CDRQueueAttempt{}, &model.CDRLeg{}} {
				if err := nodeCallPairQuery(tx, chunk).Delete(target).Error; err != nil {
					return fmt.Errorf("purge cdr child rows: %w", err)
				}
			}
			res := nodeCallPairQuery(tx, chunk).Delete(&model.CDRCall{})
			if res.Error != nil {
				return fmt.Errorf("purge cdr calls: %w", res.Error)
			}
			deleted += res.RowsAffected
		}
		// Flow step facts use their own started_at timestamp (they can outlive
		// the original call row time), so expire them with the same cutoff.
		steps := nodeFilter(tx.Where("started_at < ?", cutoffAt)).Delete(&model.FlowRunStep{})
		if steps.Error != nil {
			return fmt.Errorf("purge flow run steps: %w", steps.Error)
		}
		now := timebase.Now()
		for _, kind := range []string{model.ReportKindCalls, model.ReportKindQueues, model.ReportKindAgentActivity} {
			if err := purgeReportKindBeforeTx(tx, kind, cutoffBucket, now); err != nil {
				return err
			}
		}
		if len(marks) > 0 {
			filtered := make(map[reportDirtyKey]struct{}, len(marks))
			for key := range marks {
				if key.kind == "" || key.bucket.Before(cutoffBucket) {
					continue
				}
				filtered[key] = struct{}{}
			}
			if err := markReportBucketsDirty(tx, filtered); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return deleted, nil
}
