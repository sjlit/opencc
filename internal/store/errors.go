package store

import (
	"github.com/sjlit/opencc/internal/configstate"
	"github.com/sjlit/opencc/internal/queue"
	"github.com/sjlit/opencc/internal/routing"
	"github.com/sjlit/opencc/internal/tenant"
)

// Compatibility aliases keep persistence code and older callers on the same
// error values as the pure model packages.
var (
	ErrRevisionConflict    = configstate.ErrRevisionConflict
	ErrRevisionRequired    = configstate.ErrRevisionRequired
	ErrDirectoryUserExists = routing.ErrDirectoryUserExists
	ErrQueueMemberInvalid  = queue.ErrQueueMemberInvalid
	ErrDomainNotFound      = tenant.ErrNotFound
)
