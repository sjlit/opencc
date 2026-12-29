// Package disposition contains the pure call disposition-code model.
package disposition

import (
	"errors"
	"time"
)

var (
	ErrCodeNotFound = errors.New("disposition code not found")
	ErrCodeExists   = errors.New("disposition code already exists")
	ErrCodeInvalid  = errors.New("disposition code is invalid")
	ErrNotFound     = errors.New("call disposition not found")
	ErrInvalid      = errors.New("call disposition is invalid")

	ErrAgentNotFound           = errors.New("agent state not found")
	ErrAgentControlUnavailable = errors.New("device control is not configured")
	ErrWrapUpNotActive         = errors.New("no recent call to file a disposition for")
	ErrDispositionRequired     = errors.New("this queue requires a disposition code")
	ErrDispositionNoteRequired = errors.New("disposition code requires a note")
	ErrDispositionCodeInvalid  = errors.New("disposition code is not available for this queue")
	ErrNoteTooLong             = errors.New("note must be at most 2000 bytes")
	ErrDomainRequired          = errors.New("login account has no domain")
)

// DeviceControlError marks a device-control failure during the wrap-up
// workflow so the transport can preserve its original error mapping.
type DeviceControlError struct {
	Err error
}

func (e *DeviceControlError) Error() string { return e.Err.Error() }
func (e *DeviceControlError) Unwrap() error { return e.Err }

// DispositionCode is the API view of one selectable call outcome.
type DispositionCode struct {
	ID          uint64
	Domain      string
	QueueName   string
	Code        string
	Label       string
	RequireNote bool
	Enabled     bool
	Sort        int
	Revision    uint64
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// DispositionCodeFilter selects codes for the list and lookup endpoints.
type DispositionCodeFilter struct {
	Domain    string
	QueueName string
	// EnabledOnly drops disabled codes, as the agent workbench needs.
	EnabledOnly bool
}
