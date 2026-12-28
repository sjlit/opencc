package identity

import (
	"errors"
	"time"
)

var (
	ErrUserNotFound = errors.New("user not found")
	ErrUserExists   = errors.New("user already exists")
	// ErrUserPrimaryDeviceTaken is returned when a non-empty primary device is
	// already bound to another account in the same domain.
	ErrUserPrimaryDeviceTaken = errors.New("primary device already bound to another user")
	ErrRoleNotFound           = errors.New("role not found")
	ErrRoleCodeExists         = errors.New("role code already exists")
	ErrRoleInUse              = errors.New("role is in use")
	ErrLastRoleManager        = errors.New("at least one enabled user with organize.role.edit is required")
	ErrSessionNotFound        = errors.New("session not found")
	ErrSessionExpired         = errors.New("session expired")
	ErrSessionRevoked         = errors.New("session revoked")
	ErrSessionReuse           = errors.New("refresh token reuse detected")
)

// User is an API login account. PrimaryDeviceNumber and ACDEnabled decide
// whether the user can act as an ACD agent on a device.
type User struct {
	ID                  uint64
	Domain              string
	Username            string
	DisplayName         string
	PasswordHash        string
	RoleID              uint64
	RoleCode            string
	RoleName            string
	Permissions         []string
	DepartmentID        *uint64
	DepartmentName      string
	PrimaryDeviceNumber string
	ACDEnabled          bool
	Enabled             bool
	Revision            uint64
	LastLoginAt         *time.Time
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

type Role struct {
	ID          uint64
	Domain      string
	Code        string
	Name        string
	Description string
	Revision    uint64
	Permissions []string
	UserCount   int64
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// SessionOwnerError wraps a session failure that also revoked every session
// for one user. Callers can errors.Is against the wrapped error and target
// cache invalidation at UserID without clearing unrelated users' state.
type SessionOwnerError struct {
	Err    error
	UserID uint64
}

func (e *SessionOwnerError) Error() string {
	if e == nil || e.Err == nil {
		return "session owner error"
	}
	return e.Err.Error()
}

func (e *SessionOwnerError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// AuthSession is one login session. Refresh tokens are stored as SHA-256
// hashes only; the raw token is returned to the client once.
type AuthSession struct {
	ID                string
	UserID            uint64
	TokenHash         string
	PreviousTokenHash string
	UserAgent         string
	RemoteAddr        string
	ExpiresAt         time.Time
	RevokedAt         *time.Time
	LastUsedAt        *time.Time
	CreatedAt         time.Time
}

var (
	ErrDepartmentNotFound      = errors.New("department not found")
	ErrDepartmentNameExists    = errors.New("department name already exists under parent")
	ErrDepartmentInUse         = errors.New("department has users")
	ErrDepartmentHasChildren   = errors.New("department has children")
	ErrDepartmentCycle         = errors.New("department move would create a cycle")
	ErrDepartmentParentInvalid = errors.New("invalid department parent")
	ErrRoleRequiresPageView    = errors.New("role must grant at least one page view permission")
)

type Department struct {
	ID        uint64
	Domain    string
	ParentID  *uint64
	Name      string
	Path      string
	Sort      int
	Revision  uint64
	UserCount int64
	CreatedAt time.Time
	UpdatedAt time.Time
}

type UserListFilter struct {
	Domain          string
	Query           string
	RoleID          uint64
	DepartmentID    uint64
	IncludeChildren bool
	Enabled         *bool
	Limit           int
	Offset          int
}

type RoleListFilter struct {
	Domain string
	Query  string
	Limit  int
	Offset int
}
