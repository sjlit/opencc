package calendar

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/sjlit/opencc/internal/timebase"
)

// Rules is the stored JSON shape. Weekday uses ISO numbering:
// 1 = Monday ... 7 = Sunday. Times are server-time-zone "HH:MM" wall-clock
// strings; an end of "24:00" is allowed. A weekly range whose end is earlier
// than its start crosses midnight and belongs to the starting weekday.
type Rules struct {
	Weekly     []WeeklyRule `json:"weekly"`
	Exceptions []Exception  `json:"exceptions,omitempty"`
}

type WeeklyRule struct {
	Weekday int    `json:"weekday"`
	Start   string `json:"start"`
	End     string `json:"end"`
}

type Range struct {
	Start string `json:"start"`
	End   string `json:"end"`
}

// Exception overrides the weekly schedule for one date or an inclusive date
// range. Closed=true closes the whole day. Closed=false with ranges opens only
// those ranges; Closed=false with no ranges falls through to the weekly
// schedule. Exceptions are evaluated in order and the first match wins.
type Exception struct {
	Date      string  `json:"date,omitempty"`
	StartDate string  `json:"start_date,omitempty"`
	EndDate   string  `json:"end_date,omitempty"`
	Closed    bool    `json:"closed"`
	Ranges    []Range `json:"ranges,omitempty"`
}

// ValidateRules checks the JSON shape and all dates/times.
func ValidateRules(raw string) error {
	_, err := ParseRules(raw)
	return err
}

// ParseRules decodes and validates the rules JSON.
func ParseRules(raw string) (Rules, error) {
	var rules Rules
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return rules, nil
	}
	if err := json.Unmarshal([]byte(raw), &rules); err != nil {
		return Rules{}, fmt.Errorf("%w: rules must be valid JSON: %v", ErrCalendarInvalid, err)
	}
	for i, rule := range rules.Weekly {
		if rule.Weekday < 1 || rule.Weekday > 7 {
			return Rules{}, fmt.Errorf("%w: weekly[%d].weekday must be 1 (Monday) to 7 (Sunday)", ErrCalendarInvalid, i)
		}
		if err := validateRuleRange(rule.Start, rule.End, true); err != nil {
			return Rules{}, fmt.Errorf("%w: weekly[%d]: %v", ErrCalendarInvalid, i, err)
		}
	}
	for i, ex := range rules.Exceptions {
		if err := validateException(ex); err != nil {
			return Rules{}, fmt.Errorf("%w: exceptions[%d]: %v", ErrCalendarInvalid, i, err)
		}
	}
	return rules, nil
}

func validateException(ex Exception) error {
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

// Evaluate evaluates one calendar's rules at now using the process-wide server
// time zone (internal/timebase).
func Evaluate(rulesJSON string, now time.Time) (bool, error) {
	rules, err := ParseRules(rulesJSON)
	if err != nil {
		return false, err
	}
	return evaluateRules(rules, now), nil
}

func evaluateRules(rules Rules, now time.Time) bool {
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

func exceptionMatchesDate(ex Exception, date string, loc *time.Location) bool {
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

func inRanges(ranges []Range, local time.Time) bool {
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
