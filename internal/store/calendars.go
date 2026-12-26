package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/sjlit/opencc/internal/store/model"
	"github.com/sjlit/opencc/internal/timebase"
)

var (
	ErrCalendarNotFound = errors.New("calendar not found")
	ErrCalendarExists   = errors.New("calendar already exists")
	ErrCalendarInvalid  = errors.New("calendar rules are invalid")
)

var calendarNamePattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

// Calendar is the API/configuration view of one named schedule. Rules is the
// JSON document accepted by ValidateCalendarRules/EvaluateCalendar.
type Calendar struct {
	ID          uint64
	Domain      string
	Name        string
	DisplayName string
	Rules       string
	Enabled     bool
	Revision    uint64
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// CalendarRules is the stored JSON shape. Weekday uses ISO numbering:
// 1 = Monday ... 7 = Sunday. Times are server-time-zone "HH:MM" wall-clock
// strings; an end of "24:00" is allowed. A weekly range whose end is earlier
// than its start crosses midnight and belongs to the starting weekday.
type CalendarRules struct {
	Weekly     []CalendarWeeklyRule `json:"weekly"`
	Exceptions []CalendarException  `json:"exceptions,omitempty"`
}

type CalendarWeeklyRule struct {
	Weekday int    `json:"weekday"`
	Start   string `json:"start"`
	End     string `json:"end"`
}

type CalendarRange struct {
	Start string `json:"start"`
	End   string `json:"end"`
}

// CalendarException overrides the weekly schedule for one date or an
// inclusive date range. Closed=true closes the whole day. Closed=false with
// ranges opens only those ranges; Closed=false with no ranges falls through to
// the weekly schedule. Exceptions are evaluated in order and the first match
// wins.
type CalendarException struct {
	Date      string          `json:"date,omitempty"`
	StartDate string          `json:"start_date,omitempty"`
	EndDate   string          `json:"end_date,omitempty"`
	Closed    bool            `json:"closed"`
	Ranges    []CalendarRange `json:"ranges,omitempty"`
}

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
	if err := ValidateCalendarRules(calendar.Rules); err != nil {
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

// ValidateCalendarRules checks the JSON shape and all dates/times.
func ValidateCalendarRules(raw string) error {
	_, err := ParseCalendarRules(raw)
	return err
}

// ParseCalendarRules decodes and validates the rules JSON.
func ParseCalendarRules(raw string) (CalendarRules, error) {
	var rules CalendarRules
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return rules, nil
	}
	if err := json.Unmarshal([]byte(raw), &rules); err != nil {
		return CalendarRules{}, fmt.Errorf("%w: rules must be valid JSON: %v", ErrCalendarInvalid, err)
	}
	for i, rule := range rules.Weekly {
		if rule.Weekday < 1 || rule.Weekday > 7 {
			return CalendarRules{}, fmt.Errorf("%w: weekly[%d].weekday must be 1 (Monday) to 7 (Sunday)", ErrCalendarInvalid, i)
		}
		if err := validateRuleRange(rule.Start, rule.End, true); err != nil {
			return CalendarRules{}, fmt.Errorf("%w: weekly[%d]: %v", ErrCalendarInvalid, i, err)
		}
	}
	for i, ex := range rules.Exceptions {
		if err := validateException(ex); err != nil {
			return CalendarRules{}, fmt.Errorf("%w: exceptions[%d]: %v", ErrCalendarInvalid, i, err)
		}
	}
	return rules, nil
}

func validateException(ex CalendarException) error {
	date := strings.TrimSpace(ex.Date)
	startDate := strings.TrimSpace(ex.StartDate)
	endDate := strings.TrimSpace(ex.EndDate)
	switch {
	case date != "":
		if startDate != "" || endDate != "" {
			return errors.New("date cannot be combined with start_date/end_date")
		}
		if _, err := time.ParseInLocation("2006-01-02", date, timebase.Location()); err != nil {
			return fmt.Errorf("invalid date %q (want YYYY-MM-DD)", ex.Date)
		}
	case startDate != "" || endDate != "":
		if startDate == "" || endDate == "" {
			return errors.New("start_date and end_date must be set together")
		}
		start, err := time.ParseInLocation("2006-01-02", startDate, timebase.Location())
		if err != nil {
			return fmt.Errorf("invalid start_date %q (want YYYY-MM-DD)", ex.StartDate)
		}
		end, err := time.ParseInLocation("2006-01-02", endDate, timebase.Location())
		if err != nil {
			return fmt.Errorf("invalid end_date %q (want YYYY-MM-DD)", ex.EndDate)
		}
		if end.Before(start) {
			return errors.New("end_date must not be before start_date")
		}
	default:
		return errors.New("exception needs date or start_date/end_date")
	}
	if !ex.Closed {
		for i, item := range ex.Ranges {
			if err := validateRuleRange(item.Start, item.End, false); err != nil {
				return fmt.Errorf("ranges[%d]: %v", i, err)
			}
		}
	}
	return nil
}

func validateRuleRange(start, end string, allowCrossMidnight bool) error {
	startMin, err := parseClock(start)
	if err != nil {
		return fmt.Errorf("invalid start time: %v", err)
	}
	endMin, err := parseClockAllow24(end)
	if err != nil {
		return fmt.Errorf("invalid end time: %v", err)
	}
	if startMin == endMin {
		return errors.New("start and end must differ")
	}
	if startMin > endMin {
		if !allowCrossMidnight {
			return errors.New("end time must be after start time")
		}
		return nil
	}
	if startMin == 24*60 {
		return errors.New("start time must be before 24:00")
	}
	return nil
}

func parseClock(value string) (int, error) {
	minutes, err := parseClockAllow24(value)
	if err != nil {
		return 0, err
	}
	if minutes >= 24*60 {
		return 0, errors.New("time must be HH:MM before 24:00")
	}
	return minutes, nil
}

func parseClockAllow24(value string) (int, error) {
	value = strings.TrimSpace(value)
	parts := strings.Split(value, ":")
	if len(parts) != 2 {
		return 0, fmt.Errorf("invalid time %q (want HH:MM)", value)
	}
	hour, err := strconv.Atoi(parts[0])
	if err != nil || hour < 0 || hour > 24 || len(parts[0]) == 0 {
		return 0, fmt.Errorf("invalid hour in %q", value)
	}
	minute, err := strconv.Atoi(parts[1])
	if err != nil || minute < 0 || minute > 59 || len(parts[1]) != 2 {
		return 0, fmt.Errorf("invalid minute in %q", value)
	}
	if hour == 24 && minute != 0 {
		return 0, fmt.Errorf("invalid time %q (24:MM is not allowed)", value)
	}
	return hour*60 + minute, nil
}

// EvaluateCalendar evaluates one calendar's rules at now using the process-wide
// server time zone (internal/timebase). A disabled calendar is closed.
func EvaluateCalendar(rulesJSON string, now time.Time) (bool, error) {
	rules, err := ParseCalendarRules(rulesJSON)
	if err != nil {
		return false, err
	}
	return evaluateRules(rules, now), nil
}

func evaluateRules(rules CalendarRules, now time.Time) bool {
	local := timebase.In(now)
	date := local.Format("2006-01-02")
	for _, ex := range rules.Exceptions {
		if !exceptionMatchesDate(ex, date, local.Location()) {
			continue
		}
		if ex.Closed {
			return false
		}
		if len(ex.Ranges) > 0 {
			return inRanges(ex.Ranges, local)
		}
		break
	}
	weekday := isoWeekday(local.Weekday())
	prev := weekday - 1
	if prev == 0 {
		prev = 7
	}
	minutes := local.Hour()*60 + local.Minute()
	for _, rule := range rules.Weekly {
		start, _ := parseClockAllow24(rule.Start)
		end, _ := parseClockAllow24(rule.End)
		if rule.Weekday == weekday {
			if start < end {
				if minutes >= start && minutes < end {
					return true
				}
			} else if start > end && minutes >= start {
				return true
			}
		}
		// The after-midnight part of a cross-midnight rule belongs to the
		// previous weekday's rule.
		if rule.Weekday == prev && start > end && minutes < end {
			return true
		}
	}
	return false
}

func exceptionMatchesDate(ex CalendarException, date string, loc *time.Location) bool {
	if d := strings.TrimSpace(ex.Date); d != "" {
		return d == date
	}
	start, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(ex.StartDate), loc)
	if err != nil {
		return false
	}
	end, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(ex.EndDate), loc)
	if err != nil {
		return false
	}
	current, err := time.ParseInLocation("2006-01-02", date, loc)
	if err != nil {
		return false
	}
	return !current.Before(start) && !current.After(end)
}

func inRanges(ranges []CalendarRange, local time.Time) bool {
	minutes := local.Hour()*60 + local.Minute()
	for _, item := range ranges {
		start, _ := parseClockAllow24(item.Start)
		end, _ := parseClockAllow24(item.End)
		if minutes >= start && minutes < end {
			return true
		}
	}
	return false
}

func isoWeekday(day time.Weekday) int {
	if day == time.Sunday {
		return 7
	}
	return int(day)
}
