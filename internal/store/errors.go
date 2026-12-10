package store

import "errors"

var (
	// ErrRevisionConflict is returned when an optimistic-lock update does not
	// match the current row revision.
	ErrRevisionConflict = errors.New("config revision conflict")
	// ErrDirectoryUserExists is returned when a device number and a
	// remote-register trunk username collide in the same domain.
	ErrDirectoryUserExists = errors.New("directory user already exists")
	// ErrRevisionRequired is returned by stores when an update needs a revision
	// but the caller supplied 0. The HTTP layer normally catches this first.
	ErrRevisionRequired = errors.New("config revision is required")
)
