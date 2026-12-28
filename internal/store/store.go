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

// Store owns the primary control-plane GORM handle and the underlying
// *sql.DB. CDR fact persistence is attached as a separate backend so the
// store never depends on runtime or fact-storage packages.
type Store struct {
	db          *gorm.DB
	sqlDB       *sql.DB
	autoMigrate bool

	cdrKind    string
	cdrBackend CDRBackend
}

// AttachCDRBackend installs the configured CDR fact backend used by report
// queries, flow-step reads and annotation projection. The composition root
// calls this after constructing the chosen SQL or ClickHouse adapter.
func (s *Store) AttachCDRBackend(kind string, backend CDRBackend) {
	if s == nil {
		return
	}
	kind = strings.ToLower(strings.TrimSpace(kind))
	if kind == "" {
		kind = "sql"
	}
	s.cdrKind = kind
	s.cdrBackend = backend
}

// CDRBackendKind reports the configured CDR fact backend ("sql" or
// "clickhouse").
func (s *Store) CDRBackendKind() string {
	if s == nil || s.cdrKind == "" {
		return "sql"
	}
	return s.cdrKind
}

// CDR returns the attached CDR fact backend.
func (s *Store) CDR() CDRBackend {
	if s == nil {
		return nil
	}
	return s.cdrBackend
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
		db:          db,
		sqlDB:       sqlDB,
		autoMigrate: cfg.AutoMigrate,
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
	if s.sqlDB != nil {
		return s.sqlDB.Close()
	}
	return nil
}
