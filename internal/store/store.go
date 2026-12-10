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

	"github.com/sjlit/opencc/internal/config"
)

// Store owns the GORM handle and the underlying *sql.DB. Repositories are
// thin views over the same handle. DB is kept for health checks.
type Store struct {
	db          *gorm.DB
	sqlDB       *sql.DB
	autoMigrate bool
	cdrLocks    *cdrCallLocks
}

// normalizeDSN aligns the MySQL session time zone with Go's local zone so
// CURRENT_TIMESTAMP / DATETIME columns are parsed with the same offset they
// were written with. It also forces parseTime because the GORM MySQL driver
// expects time.Time values.
func normalizeDSN(raw string) (string, error) {
	dsn, err := mysqldriver.ParseDSN(raw)
	if err != nil {
		return "", fmt.Errorf("parse database dsn: %w", err)
	}
	dsn.Loc = time.Local
	dsn.ParseTime = true
	if dsn.Params == nil {
		dsn.Params = make(map[string]string)
	}
	_, offset := time.Now().In(time.Local).Zone()
	dsn.Params["time_zone"] = "'" + formatZoneOffset(offset) + "'"
	return dsn.FormatDSN(), nil
}

func formatZoneOffset(offset int) string {
	sign := "+"
	if offset < 0 {
		sign = "-"
		offset = -offset
	}
	return fmt.Sprintf("%s%02d:%02d", sign, offset/3600, (offset%3600)/60)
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
		db:          db,
		sqlDB:       sqlDB,
		autoMigrate: cfg.AutoMigrate,
		cdrLocks:    newCDRCallLocks(),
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
	if s == nil || s.sqlDB == nil {
		return nil
	}
	return s.sqlDB.Close()
}
