// Package clickhouse opens and manages the ClickHouse CDR fact database. It
// uses the GORM ClickHouse driver for connection pooling and native protocol
// access, while schema DDL and ClickHouse-specific queries remain explicit SQL.
package clickhouse

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	gormclickhouse "gorm.io/driver/clickhouse"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// Open creates a GORM handle using gorm.io/driver/clickhouse. The driver uses
// GORM's default transaction wrapper to flush prepared INSERT batches, so
// SkipDefaultTransaction must remain false. These are driver-level batches,
// not multi-statement ClickHouse transactions.
type Options struct {
	DSN             string
	Database        string
	Timezone        string
	Timeout         time.Duration
	MaxOpenConns    int
	MaxIdleConns    int
	ConnMaxLifetime time.Duration
}

func Open(ctx context.Context, cfg Options) (*gorm.DB, *sql.DB, error) {
	dsn := strings.TrimSpace(cfg.DSN)
	if dsn == "" {
		return nil, nil, fmt.Errorf("clickhouse.dsn is required when cdr.backend=clickhouse")
	}
	if _, err := time.LoadLocation(cfg.Timezone); err != nil {
		return nil, nil, fmt.Errorf("load clickhouse timezone %q: %w", cfg.Timezone, err)
	}
	db, err := gorm.Open(gormclickhouse.Open(dsn), &gorm.Config{
		Logger: gormlogger.Default.LogMode(gormlogger.Silent),
	})
	if err != nil {
		return nil, nil, fmt.Errorf("open clickhouse: %w", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		return nil, nil, fmt.Errorf("get clickhouse database handle: %w", err)
	}
	if cfg.MaxOpenConns > 0 {
		sqlDB.SetMaxOpenConns(cfg.MaxOpenConns)
	}
	if cfg.MaxIdleConns >= 0 {
		sqlDB.SetMaxIdleConns(cfg.MaxIdleConns)
	}
	if cfg.ConnMaxLifetime > 0 {
		sqlDB.SetConnMaxLifetime(cfg.ConnMaxLifetime)
	}
	pingCtx := ctx
	var cancel context.CancelFunc
	if cfg.Timeout > 0 {
		pingCtx, cancel = context.WithTimeout(ctx, cfg.Timeout)
		defer cancel()
	}
	if err := sqlDB.PingContext(pingCtx); err != nil {
		_ = sqlDB.Close()
		return nil, nil, fmt.Errorf("ping clickhouse: %w", err)
	}
	var currentDatabase string
	if err := db.WithContext(pingCtx).Raw("SELECT currentDatabase()").Scan(&currentDatabase).Error; err != nil {
		_ = sqlDB.Close()
		return nil, nil, fmt.Errorf("read clickhouse database: %w", err)
	}
	if currentDatabase != cfg.Database {
		_ = sqlDB.Close()
		return nil, nil, fmt.Errorf("clickhouse dsn database %q does not match clickhouse.database %q", currentDatabase, cfg.Database)
	}
	var serverTimezone string
	if err := db.WithContext(pingCtx).Raw("SELECT timezone()").Scan(&serverTimezone).Error; err != nil {
		_ = sqlDB.Close()
		return nil, nil, fmt.Errorf("read clickhouse timezone: %w", err)
	}
	if serverTimezone != cfg.Timezone {
		_ = sqlDB.Close()
		return nil, nil, fmt.Errorf("clickhouse server timezone %q does not match clickhouse.timezone %q", serverTimezone, cfg.Timezone)
	}
	return db, sqlDB, nil
}
