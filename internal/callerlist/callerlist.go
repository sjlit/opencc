// Package callerlist contains the pure caller-list configuration models.
package callerlist

import (
	"errors"
	"time"
)

var (
	ErrCallerListNotFound  = errors.New("caller list not found")
	ErrCallerListExists    = errors.New("caller list already exists")
	ErrCallerListInvalid   = errors.New("caller list is invalid")
	ErrCallerEntryNotFound = errors.New("caller entry not found")
)

const MaxCallerEntries = 50000

// CallerList is the API/config view of one named caller list.
type CallerList struct {
	ID          uint64
	Domain      string
	Name        string
	Kind        string
	Description string
	Enabled     bool
	Revision    uint64
	EntryCount  int64
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// CallerEntry is one number/note pair in a caller list.
type CallerEntry struct {
	Number string
	Note   string
}

// CallerEntryRecord is one entry row with its owning list id for snapshot loading.
type CallerEntryRecord struct {
	ListID uint64
	Number string
	Note   string
}
