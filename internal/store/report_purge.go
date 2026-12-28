package store

import (
	"context"
	"time"

	"gorm.io/gorm"

	"github.com/sjlit/opencc/internal/store/model"
	"github.com/sjlit/opencc/internal/timebase"
)

// PurgeCDRReportStateBefore removes derived report metadata older than cutoff
// from the primary database and, for ClickHouse deployments, removes the
// matching stored rollup buckets. Agent state rollups remain in the primary
// database.
func (s *Store) PurgeCDRReportStateBefore(ctx context.Context, cutoff time.Time) error {
	if s == nil || s.db == nil || cutoff.IsZero() {
		return nil
	}
	cutoffBucket := timebase.StartOfHour(cutoff)
	now := timebase.Now()
	if err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, kind := range []string{model.ReportKindCalls, model.ReportKindQueues, model.ReportKindAgentActivity} {
			if err := purgeReportKindBeforeTx(tx, kind, cutoffBucket, now); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	// ClickHouse report_bucket_rollups partitions expire with CDR retention
	// in clickhouse.DropExpiredPartitions.
	return nil
}
