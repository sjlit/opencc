package store

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"strings"
	"time"

	mysqldriver "github.com/go-sql-driver/mysql"
	gormmysql "gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/sjlit/opencc/internal/clickhouse"
	"github.com/sjlit/opencc/internal/config"
)

// Store owns the GORM handle and the underlying *sql.DB. Repositories are
// thin views over the same handle. DB is kept for health checks.
type Store struct {
	db          *gorm.DB
	sqlDB       *sql.DB
	autoMigrate bool
	cdrLocks    *cdrCallLocks

	cdrKind         string
	cdrBackend      CDRBackend
	chDB            *gorm.DB
	chDatabase      string
	chTimezone      string
	maxCallLookback time.Duration
}

// SetMaxCallLookback sets the report attribution lookback used when finding
// calls that may have started before a report bucket. Zero/negative means no
// configured call-duration cap, so a conservative 30-day lookback is used.
func (s *Store) SetMaxCallLookback(d time.Duration) {
	if s == nil {
		return
	}
	if d <= 0 {
		d = 30 * 24 * time.Hour
	}
	s.maxCallLookback = d
	if backend, ok := s.cdrBackend.(*sqlCDRBackend); ok {
		backend.maxCallLookback = d
	}
	if backend, ok := s.cdrBackend.(*clickhouseCDRBackend); ok {
		backend.maxCallLookback = d
	}
}

func (s *Store) reportLookback() time.Duration {
	if s != nil && s.maxCallLookback > 0 {
		return s.maxCallLookback
	}
	return defaultMaxCallLookback
}

// CDRBackendKind reports the configured CDR fact backend ("sql" or
// "clickhouse").
func (s *Store) CDRBackendKind() string {
	if s == nil || s.cdrKind == "" {
		return "sql"
	}
	return s.cdrKind
}

// UseSQLCDR selects the primary relational database (MySQL/PostgreSQL via
// GORM) for CDR facts.
func (s *Store) UseSQLCDR() {
	if s == nil {
		return
	}
	if s.cdrLocks == nil {
		s.cdrLocks = newCDRCallLocks()
	}
	s.cdrKind = "sql"
	s.cdrBackend = &sqlCDRBackend{db: s.db, locks: s.cdrLocks, maxCallLookback: s.reportLookback()}
}

// UseClickHouseCDR selects ClickHouse for CDR facts. GORM's MySQL/PostgreSQL
// handle remains the control-plane and report-rollup database.
func (s *Store) UseClickHouseCDR(chDB *gorm.DB, database, timezone string) error {
	if s == nil || chDB == nil {
		return clickhouse.ErrNotConfigured
	}
	if _, err := time.LoadLocation(timezone); err != nil {
		return fmt.Errorf("load clickhouse timezone %q: %w", timezone, err)
	}
	if s.cdrLocks == nil {
		s.cdrLocks = newCDRCallLocks()
	}
	s.cdrKind = "clickhouse"
	s.chDB = chDB
	s.chDatabase = database
	s.chTimezone = timezone
	s.cdrBackend = newClickHouseCDRBackend(s.db, chDB, database, timezone, s.cdrLocks)
	if backend, ok := s.cdrBackend.(*clickhouseCDRBackend); ok {
		backend.maxCallLookback = s.reportLookback()
	}
	return nil
}

// CDR returns the configured CDR fact backend. The same handle satisfies the
// writer, query, maintenance, report-source and retention interfaces.
func (s *Store) CDR() CDRBackend {
	if s == nil {
		return nil
	}
	if s.cdrBackend == nil {
		s.UseSQLCDR()
	}
	return s.cdrBackend
}

// DropExpiredClickHousePartitions enforces the local-calendar retention policy
// on the active ClickHouse CDR backend.
func (s *Store) DropExpiredClickHousePartitions(
	ctx context.Context, now time.Time, years int, grace time.Duration,
) ([]clickhouse.DroppedPartition, error) {
	if s == nil || s.cdrKind != "clickhouse" || s.chDB == nil {
		return nil, nil
	}
	return clickhouse.DropExpiredPartitions(ctx, s.chDB, s.chDatabase, s.chTimezone, now, years, grace)
}

// normalizeDSN forces the driver location to the operating system time zone
// and parseTime so time.Time values round-trip in the system time zone. It
// deliberately does not pin a fixed numeric session offset: that would become
// wrong across daylight-saving transitions or when the system zone changes.
func normalizeDSN(raw string) (string, error) {
	dsn, err := mysqldriver.ParseDSN(raw)
	if err != nil {
		return "", fmt.Errorf("parse database dsn: %w", err)
	}
	dsn.Loc = time.Local
	dsn.ParseTime = true
	return dsn.FormatDSN(), nil
}

func Open(ctx context.Context, cfg config.Database) (*Store, error) {
	return OpenWithLogger(ctx, cfg, slog.Default())
}

// OpenWithLogger is Open with an explicit slog logger for GORM diagnostics.
func OpenWithLogger(ctx context.Context, cfg config.Database, logger *slog.Logger) (*Store, error) {
	driver := strings.ToLower(strings.TrimSpace(cfg.Driver))
	var dialector gorm.Dialector
	switch driver {
	case "mysql":
		dsn, err := normalizeDSN(cfg.DSN)
		if err != nil {
			return nil, err
		}
		dialector = gormmysql.Open(dsn)
	case "postgres", "postgresql":
		dialector = postgres.Open(cfg.DSN)
	default:
		return nil, fmt.Errorf("unsupported database driver %q", cfg.Driver)
	}

	db, err := gorm.Open(dialector, &gorm.Config{
		TranslateError: true,
		Logger:         newGormLogger(logger),
	})
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		return nil, fmt.Errorf("get database handle: %w", err)
	}
	sqlDB.SetMaxOpenConns(cfg.MaxOpenConns)
	sqlDB.SetMaxIdleConns(cfg.MaxIdleConns)
	sqlDB.SetConnMaxLifetime(cfg.ConnMaxLifetime.Duration)

	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err = sqlDB.PingContext(pingCtx); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}
	return &Store{
		db:              db,
		sqlDB:           sqlDB,
		autoMigrate:     cfg.AutoMigrate,
		cdrLocks:        newCDRCallLocks(),
		cdrKind:         "sql",
		maxCallLookback: defaultMaxCallLookback,
	}, nil
}

// DB returns the underlying database handle for health checks.
func (s *Store) DB() *sql.DB {
	if s == nil {
		return nil
	}
	return s.sqlDB
}

// GORM exposes the GORM handle. Tests use it for raw cleanup and assertions;
// application code should go through the repositories.
func (s *Store) GORM() *gorm.DB {
	if s == nil {
		return nil
	}
	return s.db
}

func (s *Store) Close() error {
	if s == nil {
		return nil
	}
	var firstErr error
	if s.sqlDB != nil {
		firstErr = s.sqlDB.Close()
	}
	if s.chDB != nil {
		if chSQL, err := s.chDB.DB(); err == nil {
			if closeErr := chSQL.Close(); firstErr == nil {
				firstErr = closeErr
			}
		}
	}
	return firstErr
}
