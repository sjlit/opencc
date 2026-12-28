package chstore

import (
	"context"
	"fmt"
	"time"

	"gorm.io/gorm"

	"github.com/sjlit/opencc/internal/cdr/lock"
	"github.com/sjlit/opencc/internal/clickhouse"
)

// Backend implements the CDR fact store on ClickHouse while keeping
// checkpoint, outbox and report dirty-marker control state in the primary
// SQL database.
type Backend struct {
	db              *gorm.DB // MySQL/PostgreSQL control-plane database
	ch              *gorm.DB // ClickHouse CDR database
	database        string
	timezone        string
	loc             *time.Location
	locks           *lock.CallLocks
	maxCallLookback time.Duration
}

func New(db, ch *gorm.DB, database, timezone string, maxCallLookback time.Duration) (*Backend, error) {
	if ch == nil {
		return nil, clickhouse.ErrNotConfigured
	}
	loc, err := time.LoadLocation(timezone)
	if err != nil {
		return nil, fmt.Errorf("load clickhouse timezone %q: %w", timezone, err)
	}
	if maxCallLookback <= 0 {
		maxCallLookback = defaultMaxCallLookback
	}
	return &Backend{
		db: db, ch: ch, database: database, timezone: timezone, loc: loc,
		locks: lock.NewCallLocks(), maxCallLookback: maxCallLookback,
	}, nil
}

func (r *Backend) Migrate(ctx context.Context, now time.Time) error {
	return clickhouse.Migrate(ctx, r.ch, r.database, r.timezone)
}

func (r *Backend) DropExpiredPartitions(
	ctx context.Context, now time.Time, years int, grace time.Duration,
) ([]clickhouse.DroppedPartition, error) {
	return clickhouse.DropExpiredPartitions(ctx, r.ch, r.database, r.timezone, now, years, grace)
}

func (r *Backend) reportLookback() time.Duration {
	if r.maxCallLookback > 0 {
		return r.maxCallLookback
	}
	return defaultMaxCallLookback
}

func (r *Backend) Close() error {
	if r == nil || r.ch == nil {
		return nil
	}
	sqlDB, err := r.ch.DB()
	if err != nil {
		return err
	}
	return sqlDB.Close()
}
