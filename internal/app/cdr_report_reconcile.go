package app

import (
	"context"
	"time"

	"github.com/sjlit/opencc/internal/timebase"
)

// reportReconcileLoop is a self-healing safety net for the ClickHouse -> MySQL
// report dirty marker boundary. Normal writes mark buckets in the same spool
// transaction; this loop catches the rare lost-marker window.
func (a *App) reportReconcileLoop(ctx context.Context) {
	if a.store == nil || a.store.CDRBackendKind() != "clickhouse" {
		return
	}
	since := timebase.Now().Add(-24 * time.Hour)
	run := func() {
		now := timebase.Now()
		runCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		err := a.store.WithMaintenanceLease(runCtx, "cdr-report-reconcile", func() error {
			_, err := a.store.ReconcileClickHouseReportDirty(runCtx, since, now)
			return err
		})
		if err != nil {
			a.logger.Warn("reconcile clickhouse report dirty markers failed", "error", err)
			return
		}
		// Keep a small overlap so late-visible ClickHouse rows are revisited.
		since = now.Add(-5 * time.Minute)
	}
	run()
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			run()
		}
	}
}
