package store

import "errors"

var (
	// ErrVersionConflict is returned when an optimistic-lock update does not
	// match the current row version.
	ErrVersionConflict = errors.New("config version conflict")
	// ErrDirectoryUserExists is returned when a device extension and a
	// remote-register trunk username collide in the same domain.
	ErrDirectoryUserExists = errors.New("directory user already exists")
	// ErrVersionRequired is returned by stores when an update needs a version
	// but the caller supplied 0. The HTTP layer normally catches this first.
	ErrVersionRequired = errors.New("config version is required")
)
