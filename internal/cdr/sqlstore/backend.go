package sqlstore

import (
	"context"
	"time"

	"gorm.io/gorm"

	"github.com/sjlit/opencc/internal/cdr/lock"
)

// Backend implements the SQL CDR fact store on the primary relational
// database (MySQL/PostgreSQL via GORM).
type Backend struct {
	db              *gorm.DB
	locks           *lock.CallLocks
	maxCallLookback time.Duration
}

func New(db *gorm.DB, maxCallLookback time.Duration) *Backend {
	if maxCallLookback <= 0 {
		maxCallLookback = defaultMaxCallLookback
	}
	return &Backend{db: db, locks: lock.NewCallLocks(), maxCallLookback: maxCallLookback}
}

func (r *Backend) Migrate(ctx context.Context, now time.Time) error {
	return migrateSQLCDRSchema(ctx, r.db, r.db.Dialector.Name(), now)
}

func (r *Backend) reportLookback() time.Duration {
	if r.maxCallLookback > 0 {
		return r.maxCallLookback
	}
	return defaultMaxCallLookback
}
