package store

import (
	"context"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/sjlit/opencc/internal/store/model"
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
	db *gorm.DB
}

func (s *Store) AuditLogs() *AuditRepository {
	return &AuditRepository{db: s.db}
}

func (r *AuditRepository) Write(ctx context.Context, entry AuditLog) error {
	row := model.AuditLog{
		RequestID:  entry.RequestID,
		UserID:     entry.UserID,
		Username:   entry.Username,
		Domain:     normalizeFlowDomain(entry.Domain),
		Method:     entry.Method,
		Path:       entry.Path,
		Status:     entry.Status,
		RemoteAddr: entry.RemoteAddr,
		UserAgent:  entry.UserAgent,
		DurationMS: entry.DurationMS,
	}
	if err := r.db.WithContext(ctx).Create(&row).Error; err != nil {
		return fmt.Errorf("write audit log: %w", err)
	}
	return nil
}

func (r *AuditRepository) List(ctx context.Context, filter AuditLogFilter) ([]AuditLog, int64, error) {
	var total int64
	if err := auditLogQuery(r.db.WithContext(ctx), filter).Count(&total).Error; err != nil {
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
	var rows []model.AuditLog
	if err := auditLogQuery(r.db.WithContext(ctx), filter).
		Order("id DESC").
		Limit(limit).
		Offset(offset).
		Find(&rows).Error; err != nil {
		return nil, 0, fmt.Errorf("list audit logs: %w", err)
	}
	result := make([]AuditLog, 0, len(rows))
	for _, row := range rows {
		result = append(result, AuditLog{
			ID:         row.ID,
			RequestID:  row.RequestID,
			UserID:     row.UserID,
			Username:   row.Username,
			Domain:     row.Domain,
			Method:     row.Method,
			Path:       row.Path,
			Status:     row.Status,
			RemoteAddr: row.RemoteAddr,
			UserAgent:  row.UserAgent,
			DurationMS: row.DurationMS,
			CreatedAt:  row.CreatedAt,
		})
	}
	return result, total, nil
}

func auditLogQuery(db *gorm.DB, filter AuditLogFilter) *gorm.DB {
	query := db.Model(&model.AuditLog{}).
		Where("domain = ?", normalizeFlowDomain(filter.Domain))
	if filter.Username != "" {
		query = query.Where("username = ?", strings.TrimSpace(filter.Username))
	}
	if filter.Method != "" {
		query = query.Where("method = ?", strings.ToUpper(strings.TrimSpace(filter.Method)))
	}
	if filter.Path != "" {
		query = query.Where("path = ?", strings.TrimSpace(filter.Path))
	}
	if !filter.From.IsZero() {
		query = query.Where("created_at >= ?", filter.From)
	}
	if !filter.To.IsZero() {
		query = query.Where("created_at <= ?", filter.To)
	}
	return query
}
