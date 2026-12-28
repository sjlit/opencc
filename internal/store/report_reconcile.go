package store

import (
	"context"
	"fmt"
	"time"

	"gorm.io/gorm"

	"github.com/sjlit/opencc/internal/store/model"
	"github.com/sjlit/opencc/internal/timebase"
)

// ReconcileClickHouseReportDirty repairs report dirty markers for final facts
// archived during [since, until). It is a safety net for the small window
// between a ClickHouse insert and the MySQL report dirty transaction when the
// local spool was unavailable or lost. It never changes facts or rollups.
func (s *Store) ReconcileClickHouseReportDirty(ctx context.Context, since, until time.Time) (int, error) {
	if s == nil || s.db == nil {
		return 0, nil
	}
	ch, ok := s.CDR().(*clickhouseCDRBackend)
	if !ok || ch == nil || ch.ch == nil {
		return 0, nil
	}
	if since.IsZero() || until.IsZero() || !since.Before(until) {
		return 0, nil
	}
	since = timebase.In(since)
	until = timebase.In(until)
	lookback := s.reportLookback()
	startedFrom := since.Add(-lookback)
	monthFrom := uint32(timebase.MonthKey(startedFrom))
	monthTo := uint32(timebase.MonthKey(until))
	marks := make(map[reportDirtyKey]struct{})

	var callRows []struct {
		Domain    string    `gorm:"column:domain"`
		StartedAt time.Time `gorm:"column:started_at"`
	}
	if err := ch.ch.WithContext(ctx).Raw(
		"SELECT domain, started_at FROM cdr_calls FINAL "+
			"WHERE call_month >= ? AND call_month <= ? AND started_at >= ? AND started_at < ? "+
			"AND finalized_at >= ? AND finalized_at < ?",
		monthFrom, monthTo, startedFrom, until, since, until,
	).Scan(&callRows).Error; err != nil {
		return 0, fmt.Errorf("reconcile clickhouse call dirty buckets: %w", err)
	}
	for _, row := range callRows {
		addReportMark(marks, model.ReportKindCalls, row.Domain, chParseTime(row.StartedAt, ch.loc))
	}

	var queueRows []struct {
		Domain     string    `gorm:"column:domain"`
		EnqueuedAt time.Time `gorm:"column:enqueued_at"`
	}
	if err := ch.ch.WithContext(ctx).Raw(
		"SELECT domain, enqueued_at FROM cdr_queue_attempts FINAL "+
			"WHERE call_month >= ? AND call_month <= ? AND enqueued_at >= ? AND enqueued_at < ? "+
			"AND finalized_at >= ? AND finalized_at < ?",
		monthFrom, monthTo, startedFrom, until, since, until,
	).Scan(&queueRows).Error; err != nil {
		return 0, fmt.Errorf("reconcile clickhouse queue dirty buckets: %w", err)
	}
	for _, row := range queueRows {
		addReportMark(marks, model.ReportKindQueues, row.Domain, chParseTime(row.EnqueuedAt, ch.loc))
	}

	var legRows []struct {
		Domain    string    `gorm:"column:domain"`
		StartedAt time.Time `gorm:"column:started_at"`
	}
	if err := ch.ch.WithContext(ctx).Raw(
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
		addReportMark(marks, model.ReportKindAgentActivity, row.Domain, chParseTime(row.StartedAt, ch.loc))
	}

	if len(marks) == 0 {
		return 0, nil
	}
	if err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return markReportBucketsDirty(tx, marks)
	}); err != nil {
		return 0, fmt.Errorf("mark reconciled report dirty buckets: %w", err)
	}
	return len(marks), nil
}
