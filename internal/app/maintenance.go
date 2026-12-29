package app

import (
	"context"
	"fmt"
	"time"

	"github.com/sjlit/opencc/internal/clickhouse"
	"github.com/sjlit/opencc/internal/store"
	"github.com/sjlit/opencc/internal/timebase"
)

type sqlCDRMaintainer interface {
	EnsurePartitions(ctx context.Context, now time.Time) error
	DropExpiredPartitions(ctx context.Context, cutoff time.Time) (int64, error)
}

type clickHousePartitionMaintainer interface {
	DropExpiredPartitions(
		ctx context.Context, now time.Time, years int, grace time.Duration,
	) ([]clickhouse.DroppedPartition, error)
}

type sqlPartitionRetention struct {
	store      *store.Store
	maintainer sqlCDRMaintainer
}

func (r sqlPartitionRetention) PurgeCDRBefore(ctx context.Context, cutoff time.Time, batch int, node string) (int64, error) {
	if r.store == nil || r.maintainer == nil || node != "" {
		return 0, nil
	}
	var dropped int64
	err := r.store.WithMaintenanceLease(ctx, "cdr-retention", func() error {
		var dropErr error
		dropped, dropErr = r.maintainer.DropExpiredPartitions(ctx, cutoff)
		if dropErr != nil {
			return dropErr
		}
		return r.store.PurgeCDRReportStateBefore(ctx, cutoff)
	})
	return dropped, err
}

// sqlCDRPartitionLoop keeps future monthly SQL partitions available and
// drops expired whole-month partitions after the mandatory retention window.
func (a *App) sqlCDRPartitionLoop(ctx context.Context) {
	if a.store == nil || a.store.CDRBackendKind() != "sql" {
		return
	}
	maintainer, ok := a.store.CDR().(sqlCDRMaintainer)
	if !ok {
		return
	}
	run := func() {
		runCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		err := a.store.WithMaintenanceLease(runCtx, "cdr-retention", func() error {
			if err := maintainer.EnsurePartitions(runCtx, timebase.Now()); err != nil {
				return fmt.Errorf("ensure sql cdr partitions: %w", err)
			}
			cutoff := timebase.Now().Add(-a.cfg.CDR.CallRetention.Duration)
			dropped, err := maintainer.DropExpiredPartitions(runCtx, cutoff)
			if err != nil {
				return fmt.Errorf("drop sql cdr partitions: %w", err)
			}
			if err := a.store.PurgeCDRReportStateBefore(runCtx, cutoff); err != nil {
				return fmt.Errorf("purge sql cdr report state: %w", err)
			}
			if dropped > 0 {
				a.logger.Info("sql cdr partitions dropped", "partitions", dropped)
			}
			return nil
		})
		if err != nil {
			a.logger.Warn("sql cdr partition retention failed", "error", err)
		}
	}
	run()
	ticker := time.NewTicker(24 * time.Hour)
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

// clickHouseRetentionLoop drops monthly ClickHouse partitions only after the
// configured whole-year retention window and grace period have elapsed.
func (a *App) clickHouseRetentionLoop(ctx context.Context) {
	if a.store == nil || a.store.CDRBackendKind() != "clickhouse" {
		return
	}
	maintainer, ok := a.store.CDR().(clickHousePartitionMaintainer)
	if !ok {
		return
	}
	interval := 24 * time.Hour
	run := func() {
		runCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		err := a.store.WithMaintenanceLease(runCtx, "cdr-retention", func() error {
			now := timebase.Now()
			dropped, err := maintainer.DropExpiredPartitions(
				runCtx,
				now,
				a.cfg.ClickHouse.RetentionYears,
				a.cfg.ClickHouse.RetentionGrace.Duration,
			)
			if err != nil {
				return fmt.Errorf("drop clickhouse partitions: %w", err)
			}
			for _, item := range dropped {
				a.logger.Info("clickhouse partition dropped",
					"table", item.Table, "partition", item.Partition)
			}
			cutoff := now.AddDate(-a.cfg.ClickHouse.RetentionYears, 0, 0).Add(-a.cfg.ClickHouse.RetentionGrace.Duration)
			if err := a.store.PurgeCDRReportStateBefore(runCtx, cutoff); err != nil {
				return fmt.Errorf("purge report state: %w", err)
			}
			return nil
		})
		if err != nil {
			a.logger.Warn("clickhouse partition retention failed", "error", err)
		}
	}
	run()
	ticker := time.NewTicker(interval)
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

// flowRunPurgeLoop removes finished flow runs older than the configured
// retention window. The interval and retention of zero disable it.
func (a *App) flowRunPurgeLoop(ctx context.Context) {
	interval := a.cfg.CDR.FlowRunPurgeInterval.Duration
	retention := a.cfg.CDR.FlowRunRetention.Duration
	if interval <= 0 || retention <= 0 || a.store == nil {
		return
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	purge := func() {
		cutoff := time.Now().Add(-retention)
		purgeCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		deleted, err := a.store.FlowRuns().PurgeBefore(purgeCtx, cutoff)
		if err != nil {
			a.logger.Warn("flow run purge failed", "error", err)
			return
		}
		if deleted > 0 {
			a.logger.Info("flow runs purged", "runs", deleted, "before", cutoff)
		}
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			purge()
		}
	}
}

// sessionJanitor deletes expired and long-revoked auth sessions off the
// credential path. Login and refresh no longer run table cleanup.
func (a *App) sessionJanitor(ctx context.Context) {
	const (
		interval  = 10 * time.Minute
		retention = 24 * time.Hour
	)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			cleanupCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			if err := a.auth.CleanupSessions(cleanupCtx, time.Now().Add(-retention)); err != nil {
				a.logger.Warn("auth session cleanup failed", "error", err)
			}
			cancel()
		}
	}
}
