package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// AuditLog is one mutating API request. Request bodies are deliberately not
// stored so passwords and trunk credentials never reach the audit table.
type AuditLog struct {
	ID         uint64
	RequestID  string
	UserID     uint64
	Username   string
	Domain     string
	Method     string
	Path       string
	Status     int
	RemoteAddr string
	UserAgent  string
	DurationMS int
	CreatedAt  time.Time
}

type AuditLogFilter struct {
	Domain   string
	Username string
	Method   string
	Path     string
	From     time.Time
	To       time.Time
	Limit    int
	Offset   int
}

type AuditRepository struct {
	db *sql.DB
}

func (s *Store) AuditLogs() *AuditRepository {
	return &AuditRepository{db: s.db}
}

func (r *AuditRepository) Write(ctx context.Context, entry AuditLog) error {
	_, err := r.db.ExecContext(ctx, `
INSERT INTO audit_logs
(request_id, user_id, username, domain, method, path, status, remote_addr, user_agent, duration_ms)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		entry.RequestID, entry.UserID, entry.Username, normalizeFlowDomain(entry.Domain),
		entry.Method, entry.Path, entry.Status, entry.RemoteAddr, entry.UserAgent, entry.DurationMS)
	if err != nil {
		return fmt.Errorf("write audit log: %w", err)
	}
	return nil
}

func (r *AuditRepository) List(ctx context.Context, filter AuditLogFilter) ([]AuditLog, int64, error) {
	where := []string{"domain = ?"}
	args := []any{normalizeFlowDomain(filter.Domain)}
	if filter.Username != "" {
		where = append(where, "username = ?")
		args = append(args, strings.TrimSpace(filter.Username))
	}
	if filter.Method != "" {
		where = append(where, "method = ?")
		args = append(args, strings.ToUpper(strings.TrimSpace(filter.Method)))
	}
	if filter.Path != "" {
		where = append(where, "path = ?")
		args = append(args, strings.TrimSpace(filter.Path))
	}
	if !filter.From.IsZero() {
		where = append(where, "created_at >= ?")
		args = append(args, filter.From)
	}
	if !filter.To.IsZero() {
		where = append(where, "created_at <= ?")
		args = append(args, filter.To)
	}
	clause := " WHERE " + strings.Join(where, " AND ")

	var total int64
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_logs`+clause, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count audit logs: %w", err)
	}
	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}
	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}
	queryArgs := append(append([]any{}, args...), limit, offset)
	rows, err := r.db.QueryContext(ctx, `
SELECT id, request_id, user_id, username, domain, method, path, status,
       remote_addr, user_agent, duration_ms, created_at
FROM audit_logs`+clause+`
ORDER BY id DESC
LIMIT ? OFFSET ?`, queryArgs...)
	if err != nil {
		return nil, 0, fmt.Errorf("list audit logs: %w", err)
	}
	defer rows.Close()
	result := make([]AuditLog, 0, limit)
	for rows.Next() {
		var entry AuditLog
		if err := rows.Scan(
			&entry.ID, &entry.RequestID, &entry.UserID, &entry.Username, &entry.Domain,
			&entry.Method, &entry.Path, &entry.Status, &entry.RemoteAddr,
			&entry.UserAgent, &entry.DurationMS, &entry.CreatedAt,
		); err != nil {
			return nil, 0, fmt.Errorf("scan audit log: %w", err)
		}
		result = append(result, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	return result, total, nil
}
