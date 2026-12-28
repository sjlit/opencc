// Package calendar contains the pure named-schedule configuration model.
package calendar

import (
	"errors"
	"time"
)

var (
	ErrCalendarNotFound = errors.New("calendar not found")
	ErrCalendarExists   = errors.New("calendar already exists")
	ErrCalendarInvalid  = errors.New("calendar rules are invalid")
)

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
