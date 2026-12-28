package store

import (
	"context"
	"time"
)

// reportDirtyReconciler is an optional capability implemented by backends
// whose fact store can lag the primary report dirty markers (ClickHouse).
type reportDirtyReconciler interface {
	ReconcileReportDirty(ctx context.Context, since, until time.Time) (int, error)
}

// ReconcileClickHouseReportDirty repairs report dirty markers for final facts
// archived during [since, until). It is a safety net for the small window
// between a ClickHouse insert and the MySQL report dirty transaction when the
// local spool was unavailable or lost. It never changes facts or rollups.
func (s *Store) ReconcileClickHouseReportDirty(ctx context.Context, since, until time.Time) (int, error) {
	if s == nil || s.db == nil {
		return 0, nil
	}
	reconciler, ok := s.CDR().(reportDirtyReconciler)
	if !ok || reconciler == nil {
		return 0, nil
	}
	return reconciler.ReconcileReportDirty(ctx, since, until)
}
