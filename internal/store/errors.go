package store

import (
	"github.com/sjlit/opencc/internal/configstate"
	tenantdomain "github.com/sjlit/opencc/internal/domain"
	"github.com/sjlit/opencc/internal/queue"
	"github.com/sjlit/opencc/internal/routing"
)

// Compatibility aliases keep persistence code and older callers on the same
// error values as the pure model packages.
var (
	ErrRevisionConflict    = configstate.ErrRevisionConflict
	ErrRevisionRequired    = configstate.ErrRevisionRequired
	ErrDirectoryUserExists = routing.ErrDirectoryUserExists
	ErrQueueMemberInvalid  = queue.ErrQueueMemberInvalid
	ErrDomainNotFound      = tenantdomain.ErrNotFound
)
