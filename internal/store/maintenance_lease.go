package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// WithMaintenanceLease runs fn while holding a cross-instance advisory lock
// on the primary database connection. If another process already holds the
// lock, fn is skipped and nil is returned (the other owner is doing the work).
// The lock is held on a dedicated connection so it stays valid for the whole
// DDL/cleanup run.
func (s *Store) WithMaintenanceLease(ctx context.Context, name string, fn func() error) error {
	if fn == nil {
		return nil
	}
	if s == nil || s.sqlDB == nil || s.db == nil {
		return fn()
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = "maintenance"
	}
	driver := strings.ToLower(strings.TrimSpace(s.db.Dialector.Name()))
	if driver != "mysql" && driver != "postgres" && driver != "postgresql" {
		return fn()
	}
	conn, err := s.sqlDB.Conn(ctx)
	if err != nil {
		return fmt.Errorf("acquire maintenance lock connection: %w", err)
	}
	defer conn.Close()

	lockName := "opencc:" + name
	var acquired bool
	var releaseQuery string
	switch driver {
	case "mysql":
		var got sql.NullInt64
		if err := conn.QueryRowContext(ctx, "SELECT GET_LOCK(?, 0)", lockName).Scan(&got); err != nil {
			return fmt.Errorf("acquire maintenance lock %s: %w", name, err)
		}
		acquired = got.Valid && got.Int64 == 1
		releaseQuery = "SELECT RELEASE_LOCK(?)"
	default:
		if err := conn.QueryRowContext(ctx, "SELECT pg_try_advisory_lock(hashtext($1))", lockName).Scan(&acquired); err != nil {
			return fmt.Errorf("acquire maintenance lock %s: %w", name, err)
		}
		releaseQuery = "SELECT pg_advisory_unlock(hashtext($1))"
	}
	if !acquired {
		return nil
	}
	defer func() {
		releaseCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if _, err := conn.ExecContext(releaseCtx, releaseQuery, lockName); err != nil && !errors.Is(err, context.Canceled) {
			// Best effort: closing the connection also releases session locks.
		}
	}()
	return fn()
}
