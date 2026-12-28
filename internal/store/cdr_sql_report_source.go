package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/sjlit/opencc/internal/flow"
	"github.com/sjlit/opencc/internal/store/model"
	"github.com/sjlit/opencc/internal/timebase"
)

func (r *sqlCDRBackend) ListFlowSteps(ctx context.Context, runID string) ([]flow.FlowRunStep, error) {
	var rows []model.FlowRunStep
	if err := r.db.WithContext(ctx).
		Where("run_id = ?", runID).
		Order("seq ASC").
		Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list flow run steps %s: %w", runID, err)
	}
	result := make([]flow.FlowRunStep, 0, len(rows))
	for _, row := range rows {
		result = append(result, flow.FlowRunStep{
			ID:        row.ID,
			RunID:     row.RunID,
			Seq:       row.Seq,
			NodeID:    row.NodeID,
			Title:     row.Title,
			Runnable:  row.Runnable,
			Arguments: row.Arguments,
			Result:    row.Result,
			Error:     row.Error,
			StartedAt: row.StartedAt,
			EndedAt:   row.EndedAt,
		})
	}
	return result, nil
}

func (r *sqlCDRBackend) PurgeFlowStepsBefore(ctx context.Context, before time.Time) (int64, error) {
	runs := r.db.WithContext(ctx).Model(&model.FlowRun{}).Select("id").
		Where("ended_at IS NOT NULL AND ended_at < ?", before)
	result := r.db.WithContext(ctx).Where("run_id IN (?)", runs).Delete(&model.FlowRunStep{})
	if result.Error != nil {
		return 0, fmt.Errorf("purge flow run steps: %w", result.Error)
	}
	return result.RowsAffected, nil
}

func (r *sqlCDRBackend) BootstrapEarliest(
	ctx context.Context,
	kind, domain string,
	now time.Time,
) (time.Time, bool, error) {
	var query string
	var args []any
	switch kind {
	case model.ReportKindCalls:
		query = "SELECT MIN(started_at) FROM cdr_calls WHERE domain = ?"
		args = []any{normalizeFlowDomain(domain)}
	case model.ReportKindQueues:
		query = "SELECT MIN(enqueued_at) FROM cdr_queue_attempts WHERE domain = ?"
		args = []any{normalizeFlowDomain(domain)}
	case model.ReportKindAgentActivity:
		query = `SELECT MIN(l.started_at) FROM cdr_legs AS l
			JOIN cdr_calls AS c ON c.node = l.node AND c.call_id = l.call_id
			WHERE l.domain = ? AND l.leg_role = ? AND l.user_id > 0`
		args = []any{normalizeFlowDomain(domain), "agent"}
	default:
		return time.Time{}, false, nil
	}
	var earliest sql.NullTime
	if err := r.db.WithContext(ctx).Raw(query, args...).Row().Scan(&earliest); err != nil {
		return time.Time{}, false, fmt.Errorf("bootstrap report start %s/%s: %w", kind, domain, err)
	}
	if !earliest.Valid || earliest.Time.IsZero() {
		return time.Time{}, false, nil
	}
	return timebase.In(earliest.Time), true, nil
}

func (r *sqlCDRBackend) AggregateCallRollup(
	ctx context.Context,
	domain string,
	from, to time.Time,
) ([]CDRCallRollupAggregate, error) {
	var rows []struct {
		Direction                string `gorm:"column:direction"`
		Total                    int64  `gorm:"column:total"`
		SystemAnswered           int64  `gorm:"column:system_answered"`
		Answered                 int64  `gorm:"column:answered"`
		BillSeconds              int64  `gorm:"column:bill_seconds"`
		AgentTalkSeconds         int64  `gorm:"column:agent_talk_seconds"`
		AnsweredBillSeconds      int64  `gorm:"column:answered_bill_seconds"`
		AnsweredAgentTalkSeconds int64  `gorm:"column:answered_agent_talk_seconds"`
	}
	if err := r.db.WithContext(ctx).Model(&model.CDRCall{}).
		Select(`direction,
			COUNT(*) AS total,
			SUM(CASE WHEN answered_at IS NOT NULL THEN 1 ELSE 0 END) AS system_answered,
			SUM(CASE WHEN first_agent_answered_at IS NOT NULL THEN 1 ELSE 0 END) AS answered,
			COALESCE(SUM(bill_seconds), 0) AS bill_seconds,
			COALESCE(SUM(agent_talk_seconds), 0) AS agent_talk_seconds,
			COALESCE(SUM(CASE WHEN first_agent_answered_at IS NOT NULL THEN bill_seconds ELSE 0 END), 0) AS answered_bill_seconds,
			COALESCE(SUM(CASE WHEN first_agent_answered_at IS NOT NULL THEN agent_talk_seconds ELSE 0 END), 0) AS answered_agent_talk_seconds`).
		Where("domain = ? AND started_at >= ? AND started_at < ? AND finalized_at IS NOT NULL AND call_month >= ? AND call_month <= ?",
			normalizeFlowDomain(domain), from, to, timebase.MonthKey(from), timebase.MonthKey(to.Add(-time.Nanosecond))).
		Group("direction").
		Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("aggregate call rollup: %w", err)
	}
	result := make([]CDRCallRollupAggregate, 0, len(rows))
	for _, row := range rows {
		result = append(result, CDRCallRollupAggregate{
			Direction:                row.Direction,
			Total:                    row.Total,
			SystemAnswered:           row.SystemAnswered,
			Answered:                 row.Answered,
			BillSeconds:              row.BillSeconds,
			AgentTalkSeconds:         row.AgentTalkSeconds,
			AnsweredBillSeconds:      row.AnsweredBillSeconds,
			AnsweredAgentTalkSeconds: row.AnsweredAgentTalkSeconds,
		})
	}
	return result, nil
}

func (r *sqlCDRBackend) AggregateQueueRollup(
	ctx context.Context,
	domain string,
	from, to time.Time,
) ([]CDRQueueRollupAggregate, error) {
	var rows []struct {
		QueueName              string `gorm:"column:queue_name"`
		Result                 string `gorm:"column:result"`
		Count                  int64  `gorm:"column:bucket_count"`
		Finished               int64  `gorm:"column:finished"`
		WaitSumSeconds         int64  `gorm:"column:wait_sum_seconds"`
		WaitCount              int64  `gorm:"column:wait_count"`
		AnsweredWaitSumSeconds int64  `gorm:"column:answered_wait_sum_seconds"`
		AnsweredCount          int64  `gorm:"column:answered_count"`
		AnsweredWithinTarget   int64  `gorm:"column:answered_within_target"`
		MaxWaitSeconds         int64  `gorm:"column:max_wait_seconds"`
	}
	if err := r.db.WithContext(ctx).Model(&model.CDRQueueAttempt{}).
		Select(`queue_name, result,
			COUNT(*) AS bucket_count,
			COUNT(*) AS finished,
			COALESCE(SUM(wait_seconds), 0) AS wait_sum_seconds,
			COUNT(*) AS wait_count,
			COALESCE(SUM(CASE WHEN LOWER(TRIM(result)) = 'answered' THEN wait_seconds ELSE 0 END), 0) AS answered_wait_sum_seconds,
			SUM(CASE WHEN LOWER(TRIM(result)) = 'answered' THEN 1 ELSE 0 END) AS answered_count,
			SUM(CASE WHEN LOWER(TRIM(result)) = 'answered' AND service_level_target_seconds > 0 AND wait_seconds <= service_level_target_seconds THEN 1 ELSE 0 END) AS answered_within_target,
			COALESCE(MAX(wait_seconds), 0) AS max_wait_seconds`).
		Where("domain = ? AND enqueued_at >= ? AND enqueued_at < ? AND finished = ? AND call_month >= ? AND call_month <= ?",
			normalizeFlowDomain(domain), from, to, true,
			timebase.MonthKey(from.Add(-r.reportLookback())), timebase.MonthKey(to)).
		Group("queue_name, result").
		Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("aggregate queue rollup: %w", err)
	}
	result := make([]CDRQueueRollupAggregate, 0, len(rows))
	for _, row := range rows {
		result = append(result, CDRQueueRollupAggregate{
			QueueName:              row.QueueName,
			Result:                 row.Result,
			Count:                  row.Count,
			Finished:               row.Finished,
			WaitSumSeconds:         row.WaitSumSeconds,
			WaitCount:              row.WaitCount,
			AnsweredWaitSumSeconds: row.AnsweredWaitSumSeconds,
			AnsweredCount:          row.AnsweredCount,
			AnsweredWithinTarget:   row.AnsweredWithinTarget,
			MaxWaitSeconds:         row.MaxWaitSeconds,
		})
	}
	return result, nil
}

func (r *sqlCDRBackend) AggregateAgentActivity(
	ctx context.Context,
	domain string,
	from, to time.Time,
) ([]CDRAgentActivityAggregate, map[uint64]int64, error) {
	domain = normalizeFlowDomain(domain)
	var activityRows []struct {
		UserID      uint64 `gorm:"column:user_id"`
		Offered     int64  `gorm:"column:offered"`
		Answered    int64  `gorm:"column:answered"`
		TalkSeconds int64  `gorm:"column:talk_seconds"`
	}
	if err := r.db.WithContext(ctx).Table("cdr_legs AS l").
		Joins("JOIN cdr_calls AS c ON c.call_month = l.call_month AND c.node = l.node AND c.call_id = l.call_id").
		Select(`l.user_id,
			COUNT(*) AS offered,
			SUM(CASE WHEN l.answered_at IS NOT NULL THEN 1 ELSE 0 END) AS answered,
			COALESCE(SUM(CASE WHEN l.answered_at IS NOT NULL THEN l.bill_seconds ELSE 0 END), 0) AS talk_seconds`).
		Where(`l.domain = ? AND l.leg_role = ? AND l.user_id > 0
			AND (l.queue_attempt_id IS NOT NULL OR l.queue_name <> '')
			AND c.finalized_at IS NOT NULL
			AND l.started_at >= ? AND l.started_at < ?
			AND l.call_month >= ? AND l.call_month <= ?`,
			domain, "agent", from, to,
			timebase.MonthKey(from.Add(-r.reportLookback())), timebase.MonthKey(to)).
		Group("l.user_id").
		Scan(&activityRows).Error; err != nil {
		return nil, nil, fmt.Errorf("aggregate agent activity rollup: %w", err)
	}
	result := make([]CDRAgentActivityAggregate, 0, len(activityRows))
	for _, row := range activityRows {
		result = append(result, CDRAgentActivityAggregate{
			UserID:      row.UserID,
			Offered:     row.Offered,
			Answered:    row.Answered,
			TalkSeconds: row.TalkSeconds,
		})
	}

	// Attribute a call to the earliest agent leg bucket for each
	// (user, call) pair. This avoids a per-call MySQL attribution table.
	callFrom := from.Add(-r.reportLookback())
	var answerRows []struct {
		UserID        uint64 `gorm:"column:user_id"`
		AnsweredCalls int64  `gorm:"column:answered_calls"`
	}
	if err := r.db.WithContext(ctx).Raw(`
		SELECT x.user_id, COUNT(*) AS answered_calls
		FROM (
			SELECT l.user_id, l.call_id, MIN(l.started_at) AS first_started_at
			FROM cdr_legs AS l
			JOIN cdr_calls AS c ON c.call_month = l.call_month AND c.node = l.node AND c.call_id = l.call_id
			WHERE l.domain = ? AND l.leg_role = ? AND l.user_id > 0
				AND ((l.queue_attempt_id IS NOT NULL AND l.queue_attempt_id <> '') OR l.queue_name <> '')
				AND l.answered_at IS NOT NULL
				AND c.finalized_at IS NOT NULL
				AND c.started_at >= ? AND c.started_at < ?
				AND l.started_at >= ? AND l.started_at < ?
				AND l.call_month >= ? AND l.call_month <= ?
				AND c.call_month >= ? AND c.call_month <= ?
			GROUP BY l.user_id, l.call_id
			HAVING MIN(l.started_at) >= ? AND MIN(l.started_at) < ?
		) AS x
		GROUP BY x.user_id`, domain, "agent", callFrom, to, callFrom, to,
		timebase.MonthKey(callFrom), timebase.MonthKey(to.Add(-time.Nanosecond)),
		timebase.MonthKey(callFrom), timebase.MonthKey(to.Add(-time.Nanosecond)),
		from, to).
		Scan(&answerRows).Error; err != nil {
		return nil, nil, fmt.Errorf("aggregate answered call attribution: %w", err)
	}
	answeredCalls := make(map[uint64]int64, len(answerRows))
	for _, row := range answerRows {
		answeredCalls[row.UserID] = row.AnsweredCalls
	}
	return result, answeredCalls, nil
}
