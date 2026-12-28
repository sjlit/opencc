package store

import (
	"context"
	"fmt"
	"time"

	"github.com/sjlit/opencc/internal/store/model"
	"github.com/sjlit/opencc/internal/timebase"
)

func (r *clickhouseCDRBackend) BootstrapEarliest(
	ctx context.Context, kind, domain string, now time.Time,
) (time.Time, bool, error) {
	domain = normalizeFlowDomain(domain)
	var row struct {
		Earliest time.Time `gorm:"column:earliest"`
	}
	var sql string
	args := []any{domain}
	switch kind {
	case model.ReportKindCalls:
		sql = "SELECT min(started_at) AS earliest FROM cdr_calls FINAL WHERE domain = ?"
	case model.ReportKindQueues:
		sql = "SELECT min(enqueued_at) AS earliest FROM cdr_queue_attempts FINAL WHERE domain = ?"
	case model.ReportKindAgentActivity:
		sql = "SELECT min(l.started_at) AS earliest FROM cdr_legs AS l FINAL " +
			"INNER JOIN cdr_calls AS c FINAL ON c.domain = l.domain AND c.node = l.node AND c.call_id = l.call_id " +
			"WHERE l.domain = ? AND l.leg_role = 'agent' AND l.user_id > 0"
	default:
		return time.Time{}, false, nil
	}
	if err := r.ch.WithContext(ctx).Raw(sql, args...).Scan(&row).Error; err != nil {
		return time.Time{}, false, fmt.Errorf("bootstrap report start %s/%s: %w", kind, domain, err)
	}
	parsed := chParseTime(row.Earliest, r.loc)
	if parsed.IsZero() {
		return time.Time{}, false, nil
	}
	return parsed, true, nil
}

func (r *clickhouseCDRBackend) AggregateCallRollup(
	ctx context.Context, domain string, from, to time.Time,
) ([]CDRCallRollupAggregate, error) {
	zero := chZeroTime(r.loc)
	var rows []struct {
		Direction                string `gorm:"column:direction"`
		Total                    int64  `gorm:"column:total"`
		SystemAnswered           int64  `gorm:"column:system_answered"`
		Answered                 int64  `gorm:"column:answered"`
		BillSeconds              int64  `gorm:"column:total_bill_seconds"`
		AgentTalkSeconds         int64  `gorm:"column:total_agent_talk_seconds"`
		AnsweredBillSeconds      int64  `gorm:"column:answered_total_bill_seconds"`
		AnsweredAgentTalkSeconds int64  `gorm:"column:answered_total_agent_talk_seconds"`
	}
	sql := `SELECT direction,
		count() AS total,
		countIf(answered_at > ?) AS system_answered,
		countIf(first_agent_answered_at > ?) AS answered,
		sum(bill_seconds) AS total_bill_seconds,
		sum(agent_talk_seconds) AS total_agent_talk_seconds,
		sumIf(bill_seconds, first_agent_answered_at > ?) AS answered_total_bill_seconds,
		sumIf(agent_talk_seconds, first_agent_answered_at > ?) AS answered_total_agent_talk_seconds
	FROM cdr_calls FINAL
	WHERE domain = ? AND started_at >= ? AND started_at < ? AND finalized_at > ?
		AND call_month >= ? AND call_month <= ?
	GROUP BY direction`
	if err := r.ch.WithContext(ctx).Raw(sql, zero, zero, zero, zero,
		normalizeFlowDomain(domain), from, to, zero,
		uint32(timebase.MonthKey(from)), uint32(timebase.MonthKey(to.Add(-time.Nanosecond))),
	).Scan(&rows).Error; err != nil {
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

func (r *clickhouseCDRBackend) AggregateQueueRollup(
	ctx context.Context, domain string, from, to time.Time,
) ([]CDRQueueRollupAggregate, error) {
	var rows []struct {
		QueueName              string `gorm:"column:queue_name"`
		Result                 string `gorm:"column:result"`
		Count                  int64  `gorm:"column:bucket_count"`
		Finished               int64  `gorm:"column:finished_count"`
		WaitSumSeconds         int64  `gorm:"column:wait_total_seconds"`
		WaitCount              int64  `gorm:"column:wait_rows"`
		AnsweredWaitSumSeconds int64  `gorm:"column:answered_wait_total_seconds"`
		AnsweredCount          int64  `gorm:"column:answered_rows"`
		AnsweredWithinTarget   int64  `gorm:"column:answered_within"`
		MaxWaitSeconds         int64  `gorm:"column:wait_max_seconds"`
	}
	sql := `SELECT queue_name, result,
		count() AS bucket_count,
		count() AS finished_count,
		sum(wait_seconds) AS wait_total_seconds,
		count() AS wait_rows,
		sumIf(wait_seconds, lowerUTF8(trimBoth(result)) = 'answered') AS answered_wait_total_seconds,
		countIf(lowerUTF8(trimBoth(result)) = 'answered') AS answered_rows,
		countIf(lowerUTF8(trimBoth(result)) = 'answered' AND service_level_target_seconds > 0 AND wait_seconds <= service_level_target_seconds) AS answered_within,
		max(wait_seconds) AS wait_max_seconds
	FROM cdr_queue_attempts FINAL
	WHERE domain = ? AND enqueued_at >= ? AND enqueued_at < ? AND finished = 1
		AND call_month >= ? AND call_month <= ?
	GROUP BY queue_name, result`
	if err := r.ch.WithContext(ctx).Raw(sql, normalizeFlowDomain(domain), from, to,
		uint32(timebase.MonthKey(from.Add(-r.reportLookback()))), uint32(timebase.MonthKey(to)),
	).Scan(&rows).Error; err != nil {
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

func (r *clickhouseCDRBackend) AggregateAgentActivity(
	ctx context.Context, domain string, from, to time.Time,
) ([]CDRAgentActivityAggregate, map[uint64]int64, error) {
	domain = normalizeFlowDomain(domain)
	zero := chZeroTime(r.loc)
	callFrom := from.Add(-r.reportLookback())
	var activityRows []struct {
		UserID      uint64 `gorm:"column:user_id"`
		Offered     int64  `gorm:"column:offered"`
		Answered    int64  `gorm:"column:answered"`
		TalkSeconds int64  `gorm:"column:talk_seconds"`
	}
	activitySQL := `SELECT l.user_id AS user_id,
		count() AS offered,
		countIf(l.answered_at > ?) AS answered,
		sumIf(l.bill_seconds, l.answered_at > ?) AS talk_seconds
	FROM cdr_legs AS l FINAL
	INNER JOIN (
		SELECT domain, node, call_id
		FROM cdr_calls FINAL
		WHERE domain = ? AND finalized_at > ? AND started_at >= ? AND started_at < ?
			AND call_month >= ? AND call_month <= ?
		GROUP BY domain, node, call_id
	) AS c ON c.domain = l.domain AND c.node = l.node AND c.call_id = l.call_id
	WHERE l.domain = ? AND l.leg_role = 'agent' AND l.user_id > 0
		AND (l.queue_attempt_id != '' OR l.queue_name != '')
		AND l.started_at >= ? AND l.started_at < ?
		AND l.call_month >= ? AND l.call_month <= ?
	GROUP BY l.user_id`
	if err := r.ch.WithContext(ctx).Raw(activitySQL, zero, zero,
		domain, zero, callFrom, to,
		uint32(timebase.MonthKey(callFrom)), uint32(timebase.MonthKey(to.Add(-time.Nanosecond))),
		domain, from, to,
		uint32(timebase.MonthKey(callFrom)), uint32(timebase.MonthKey(to.Add(-time.Nanosecond))),
	).Scan(&activityRows).Error; err != nil {
		return nil, nil, fmt.Errorf("aggregate agent activity rollup: %w", err)
	}
	result := make([]CDRAgentActivityAggregate, 0, len(activityRows))
	for _, row := range activityRows {
		result = append(result, CDRAgentActivityAggregate{
			UserID: row.UserID, Offered: row.Offered, Answered: row.Answered, TalkSeconds: row.TalkSeconds,
		})
	}

	var answerRows []struct {
		UserID        uint64 `gorm:"column:user_id"`
		AnsweredCalls int64  `gorm:"column:answered_calls"`
	}
	answerSQL := `SELECT user_id, count() AS answered_calls
	FROM (
		SELECT l.user_id AS user_id, l.call_id AS call_id, min(l.started_at) AS first_started_at
		FROM cdr_legs AS l FINAL
		INNER JOIN (
			SELECT domain, node, call_id
			FROM cdr_calls FINAL
			WHERE domain = ? AND finalized_at > ? AND started_at >= ? AND started_at < ?
				AND call_month >= ? AND call_month <= ?
			GROUP BY domain, node, call_id
		) AS c ON c.domain = l.domain AND c.node = l.node AND c.call_id = l.call_id
		WHERE l.domain = ? AND l.leg_role = 'agent' AND l.user_id > 0
			AND (l.queue_attempt_id != '' OR l.queue_name != '')
			AND l.answered_at > ?
			AND l.started_at >= ? AND l.started_at < ?
			AND l.call_month >= ? AND l.call_month <= ?
		GROUP BY l.user_id, l.call_id
		HAVING first_started_at >= ? AND first_started_at < ?
	)
	GROUP BY user_id`
	if err := r.ch.WithContext(ctx).Raw(answerSQL,
		domain, zero, callFrom, to,
		uint32(timebase.MonthKey(callFrom)), uint32(timebase.MonthKey(to.Add(-time.Nanosecond))),
		domain, zero, callFrom, to,
		uint32(timebase.MonthKey(callFrom)), uint32(timebase.MonthKey(to.Add(-time.Nanosecond))),
		from, to,
	).Scan(&answerRows).Error; err != nil {
		return nil, nil, fmt.Errorf("aggregate answered call attribution: %w", err)
	}
	answeredCalls := make(map[uint64]int64, len(answerRows))
	for _, row := range answerRows {
		answeredCalls[row.UserID] = row.AnsweredCalls
	}
	return result, answeredCalls, nil
}
