package store

import "github.com/sjlit/opencc/internal/identity"

type (
	User              = identity.User
	Role              = identity.Role
	AuthSession       = identity.AuthSession
	SessionOwnerError = identity.SessionOwnerError
	Department        = identity.Department
)

var (
	ErrUserNotFound            = identity.ErrUserNotFound
	ErrUserExists              = identity.ErrUserExists
	ErrUserPrimaryDeviceTaken  = identity.ErrUserPrimaryDeviceTaken
	ErrRoleNotFound            = identity.ErrRoleNotFound
	ErrRoleCodeExists          = identity.ErrRoleCodeExists
	ErrRoleInUse               = identity.ErrRoleInUse
	ErrLastRoleManager         = identity.ErrLastRoleManager
	ErrSessionNotFound         = identity.ErrSessionNotFound
	ErrSessionExpired          = identity.ErrSessionExpired
	ErrSessionRevoked          = identity.ErrSessionRevoked
	ErrSessionReuse            = identity.ErrSessionReuse
	ErrDepartmentNotFound      = identity.ErrDepartmentNotFound
	ErrDepartmentNameExists    = identity.ErrDepartmentNameExists
	ErrDepartmentInUse         = identity.ErrDepartmentInUse
	ErrDepartmentHasChildren   = identity.ErrDepartmentHasChildren
	ErrDepartmentCycle         = identity.ErrDepartmentCycle
	ErrDepartmentParentInvalid = identity.ErrDepartmentParentInvalid
	ErrRoleRequiresPageView    = identity.ErrRoleRequiresPageView
)
