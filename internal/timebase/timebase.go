// Package timebase provides the single business time zone of the process.
// All parsing, bucket boundaries, report output and API timestamps use the
// operating system time zone (time.Local), never a hard-coded UTC zone.
package timebase

import (
	"os"
	"strings"
	"time"
)

// Location returns the process-wide business time zone: the operating system
// local time zone.
func Location() *time.Location { return time.Local }

// Now returns the current time in the system time zone.
func Now() time.Time { return time.Now().In(Location()) }

// In converts t to the system time zone. Zero times are returned unchanged.
func In(t time.Time) time.Time {
	if t.IsZero() {
		return t
	}
	return t.In(Location())
}

// Format renders t as RFC3339Nano in the system time zone. A zero time
// returns an empty string.
func Format(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return In(t).Format(time.RFC3339Nano)
}

// StartOfHour returns the start of the system-time-zone hour containing t.
func StartOfHour(t time.Time) time.Time {
	t = In(t)
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), 0, 0, 0, Location())
}

// NextHour returns the wall-clock start of the hour after the one containing
// t. Using wall-clock fields keeps DST transitions aligned.
func NextHour(t time.Time) time.Time {
	start := StartOfHour(t)
	next := time.Date(start.Year(), start.Month(), start.Day(), start.Hour()+1, 0, 0, 0, Location())
	if !next.After(start) {
		return start.Add(time.Hour)
	}
	return next
}

// MonthKey returns the local-calendar month of t as YYYYMM. Zero times return
// zero. It is the physical partition key shared by every CDR fact table.
func MonthKey(t time.Time) int {
	if t.IsZero() {
		return 0
	}
	t = In(t)
	return t.Year()*100 + int(t.Month())
}

// StartOfMonth returns the start of the system-time-zone month containing t.
func StartOfMonth(t time.Time) time.Time {
	t = In(t)
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, Location())
}

// StartOfDay returns the start of the system-time-zone day containing t.
func StartOfDay(t time.Time) time.Time {
	t = In(t)
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, Location())
}

// Truncate returns t at the start of the hour or day bucket in the system
// time zone. Unknown granularities default to hour.
func Truncate(t time.Time, granularity string) time.Time {
	switch strings.ToLower(strings.TrimSpace(granularity)) {
	case "day":
		return StartOfDay(t)
	default:
		return StartOfHour(t)
	}
}

// ZoneName returns a readable name for the configured system time zone.
func ZoneName() string {
	if tz := strings.TrimSpace(os.Getenv("TZ")); tz != "" {
		return strings.TrimPrefix(tz, ":")
	}
	for _, path := range []string{"/etc/timezone", "/var/db/timezone/zoneinfo"} {
		if data, err := os.ReadFile(path); err == nil {
			if name := strings.TrimSpace(string(data)); name != "" {
				return name
			}
		}
	}
	if target, err := os.Readlink("/etc/localtime"); err == nil {
		const marker = "zoneinfo/"
		if idx := strings.LastIndex(target, marker); idx >= 0 && idx+len(marker) < len(target) {
			return target[idx+len(marker):]
		}
	}
	if name := Location().String(); name != "" {
		return name
	}
	return "Local"
}

// OffsetSeconds returns the current offset from UTC in seconds for the system
// time zone at the supplied instant.
func OffsetSeconds(at time.Time) int {
	if at.IsZero() {
		at = Now()
	}
	_, offset := In(at).Zone()
	return offset
}

// ZoneInfo describes the system time zone for API clients and logs.
type ZoneInfo struct {
	Name          string `json:"timezone"`
	OffsetSeconds int    `json:"utc_offset_seconds"`
	Now           string `json:"server_now"`
}

// Info returns the current system time zone metadata.
func Info() ZoneInfo {
	now := Now()
	return ZoneInfo{
		Name:          ZoneName(),
		OffsetSeconds: OffsetSeconds(now),
		Now:           Format(now),
	}
}
