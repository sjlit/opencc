package chstore

import (
	"context"
	"fmt"
	"time"

	"gorm.io/gorm"

	"github.com/sjlit/opencc/internal/reportstate"
	"github.com/sjlit/opencc/internal/store/model"
	"github.com/sjlit/opencc/internal/timebase"
)

func (r *Backend) ReconcileReportDirty(ctx context.Context, since, until time.Time) (int, error) {
	if r == nil || r.db == nil || r.ch == nil {
		return 0, nil
	}
	if since.IsZero() || until.IsZero() || !since.Before(until) {
		return 0, nil
	}
	since = timebase.In(since)
	until = timebase.In(until)
	lookback := r.reportLookback()
	startedFrom := since.Add(-lookback)
	monthFrom := uint32(timebase.MonthKey(startedFrom))
	monthTo := uint32(timebase.MonthKey(until))
	marks := reportstate.NewDirtySet()

	var callRows []struct {
		Domain    string    `gorm:"column:domain"`
		StartedAt time.Time `gorm:"column:started_at"`
	}
	if err := r.ch.WithContext(ctx).Raw(
		"SELECT domain, started_at FROM cdr_calls FINAL "+
			"WHERE call_month >= ? AND call_month <= ? AND started_at >= ? AND started_at < ? "+
			"AND finalized_at >= ? AND finalized_at < ?",
		monthFrom, monthTo, startedFrom, until, since, until,
	).Scan(&callRows).Error; err != nil {
		return 0, fmt.Errorf("reconcile clickhouse call dirty buckets: %w", err)
	}
	for _, row := range callRows {
		marks.Add(model.ReportKindCalls, row.Domain, chParseTime(row.StartedAt, r.loc))
	}

	var queueRows []struct {
		Domain     string    `gorm:"column:domain"`
		EnqueuedAt time.Time `gorm:"column:enqueued_at"`
	}
	if err := r.ch.WithContext(ctx).Raw(
		"SELECT domain, enqueued_at FROM cdr_queue_attempts FINAL "+
			"WHERE call_month >= ? AND call_month <= ? AND enqueued_at >= ? AND enqueued_at < ? "+
			"AND finalized_at >= ? AND finalized_at < ?",
		monthFrom, monthTo, startedFrom, until, since, until,
	).Scan(&queueRows).Error; err != nil {
		return 0, fmt.Errorf("reconcile clickhouse queue dirty buckets: %w", err)
	}
	for _, row := range queueRows {
		marks.Add(model.ReportKindQueues, row.Domain, chParseTime(row.EnqueuedAt, r.loc))
	}

	var legRows []struct {
		Domain    string    `gorm:"column:domain"`
		StartedAt time.Time `gorm:"column:started_at"`
	}
	if err := r.ch.WithContext(ctx).Raw(
		"SELECT l.domain AS domain, l.started_at AS started_at "+
			"FROM cdr_legs AS l FINAL "+
			"INNER JOIN ("+
			"SELECT call_month, domain, node, call_id FROM cdr_calls FINAL "+
			"WHERE call_month >= ? AND call_month <= ? AND finalized_at >= ? AND finalized_at < ? "+
			"GROUP BY call_month, domain, node, call_id"+
			") AS c ON c.call_month = l.call_month AND c.domain = l.domain AND c.node = l.node AND c.call_id = l.call_id "+
			"WHERE l.leg_role = 'agent' AND l.user_id > 0 "+
			"AND (l.queue_attempt_id != '' OR l.queue_name != '') "+
			"AND l.started_at >= ? AND l.started_at < ? "+
			"AND l.call_month >= ? AND l.call_month <= ?",
		monthFrom, monthTo, since, until, startedFrom, until, monthFrom, monthTo,
	).Scan(&legRows).Error; err != nil {
		return 0, fmt.Errorf("reconcile clickhouse agent activity dirty buckets: %w", err)
	}
	for _, row := range legRows {
		marks.Add(model.ReportKindAgentActivity, row.Domain, chParseTime(row.StartedAt, r.loc))
	}

	if len(marks) == 0 {
		return 0, nil
	}
	if err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return marks.MarkTx(tx)
	}); err != nil {
		return 0, fmt.Errorf("mark reconciled report dirty buckets: %w", err)
	}
	return len(marks), nil
}
