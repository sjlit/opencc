package store

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	calendarmodel "github.com/sjlit/opencc/internal/calendar"
	"github.com/sjlit/opencc/internal/store/model"
)

var calendarNamePattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

type CalendarRepository struct {
	db *gorm.DB
}

func (s *Store) Calendars() *CalendarRepository { return &CalendarRepository{db: s.db} }

func (r *CalendarRepository) ListCalendars(ctx context.Context, domain string, enabledOnly bool) ([]Calendar, error) {
	query := r.db.WithContext(ctx).Model(&model.Calendar{}).Where("domain = ?", normalizeFlowDomain(domain))
	if enabledOnly {
		query = query.Where("enabled = ?", true)
	}
	var rows []model.Calendar
	if err := query.Order("name ASC").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list calendars: %w", err)
	}
	result := make([]Calendar, 0, len(rows))
	for _, row := range rows {
		result = append(result, calendarFromModel(row))
	}
	return result, nil
}

func (r *CalendarRepository) ListAllCalendars(ctx context.Context) ([]Calendar, error) {
	var rows []model.Calendar
	if err := r.db.WithContext(ctx).Order("domain ASC, name ASC").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list all calendars: %w", err)
	}
	result := make([]Calendar, 0, len(rows))
	for _, row := range rows {
		result = append(result, calendarFromModel(row))
	}
	return result, nil
}

func (r *CalendarRepository) GetCalendar(ctx context.Context, domain, name string) (*Calendar, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, ErrCalendarNotFound
	}
	var row model.Calendar
	if err := r.db.WithContext(ctx).
		Where("domain = ? AND name = ?", normalizeFlowDomain(domain), name).
		First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrCalendarNotFound
		}
		return nil, fmt.Errorf("get calendar %s/%s: %w", domain, name, err)
	}
	calendar := calendarFromModel(row)
	return &calendar, nil
}

func (r *CalendarRepository) CreateCalendar(ctx context.Context, calendar Calendar) (*Calendar, error) {
	normalized, err := normalizeCalendar(calendar)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	row := model.Calendar{
		Domain: normalized.Domain, Name: normalized.Name, DisplayName: normalized.DisplayName,
		Rules: normalized.Rules, Enabled: normalized.Enabled, Revision: 1, CreatedAt: now, UpdatedAt: now,
	}
	if err := r.db.WithContext(ctx).Create(&row).Error; err != nil {
		if isDuplicateKey(err) {
			return nil, ErrCalendarExists
		}
		if mapped := classifyDomainError(ctx, r.db, normalized.Domain, err); mapped != nil {
			return nil, mapped
		}
		return nil, fmt.Errorf("create calendar: %w", err)
	}
	created := calendarFromModel(row)
	return &created, nil
}

func (r *CalendarRepository) UpdateCalendar(ctx context.Context, calendar Calendar) error {
	normalized, err := normalizeCalendar(calendar)
	if err != nil {
		return err
	}
	err = r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row model.Calendar
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("domain = ? AND name = ?", normalized.Domain, normalized.Name).
			First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrCalendarNotFound
			}
			return fmt.Errorf("load calendar %s/%s: %w", normalized.Domain, normalized.Name, err)
		}
		if normalized.Revision == 0 || row.Revision != normalized.Revision {
			return ErrRevisionConflict
		}
		if err := tx.Model(&model.Calendar{}).Where("id = ?", row.ID).Updates(map[string]any{
			"display_name": normalized.DisplayName,
			"rules":        normalized.Rules,
			"enabled":      normalized.Enabled,
			"revision":     gorm.Expr("revision + 1"),
			"updated_at":   time.Now(),
		}).Error; err != nil {
			return fmt.Errorf("update calendar %s/%s: %w", normalized.Domain, normalized.Name, err)
		}
		return nil
	})
	return err
}

func (r *CalendarRepository) DeleteCalendar(ctx context.Context, domain, name string) error {
	name = strings.TrimSpace(name)
	result := r.db.WithContext(ctx).
		Where("domain = ? AND name = ?", normalizeFlowDomain(domain), name).
		Delete(&model.Calendar{})
	if result.Error != nil {
		return fmt.Errorf("delete calendar %s/%s: %w", domain, name, result.Error)
	}
	if result.RowsAffected == 0 {
		return ErrCalendarNotFound
	}
	return nil
}

func normalizeCalendar(calendar Calendar) (Calendar, error) {
	calendar.Domain = normalizeFlowDomain(calendar.Domain)
	calendar.Name = strings.TrimSpace(calendar.Name)
	calendar.DisplayName = strings.TrimSpace(calendar.DisplayName)
	calendar.Rules = strings.TrimSpace(calendar.Rules)
	if calendar.Rules == "" {
		calendar.Rules = "{}"
	}
	if !calendarNamePattern.MatchString(calendar.Name) {
		return Calendar{}, fmt.Errorf("%w: name must match %s", ErrCalendarInvalid, calendarNamePattern.String())
	}
	if calendar.DisplayName == "" {
		calendar.DisplayName = calendar.Name
	}
	if len(calendar.DisplayName) > 128 {
		return Calendar{}, fmt.Errorf("%w: display_name must be at most 128 bytes", ErrCalendarInvalid)
	}
	if err := calendarmodel.ValidateRules(calendar.Rules); err != nil {
		return Calendar{}, err
	}
	return calendar, nil
}

func calendarFromModel(row model.Calendar) Calendar {
	return Calendar{
		ID: row.ID, Domain: row.Domain, Name: row.Name, DisplayName: row.DisplayName,
		Rules: row.Rules, Enabled: row.Enabled, Revision: row.Revision,
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}
}
