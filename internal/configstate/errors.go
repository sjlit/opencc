package configstate

import "errors"

var (
	// ErrRevisionConflict is returned when an optimistic-lock update does not
	// match the current row revision.
	ErrRevisionConflict = errors.New("config revision conflict")
	// ErrRevisionRequired is returned when an update needs a revision but the
	// caller supplied 0. The HTTP layer normally catches this first.
	ErrRevisionRequired = errors.New("config revision is required")
)
