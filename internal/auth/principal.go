package auth

import (
	"context"
	"sort"
)

// Principal is the authenticated caller for one API request. Domain and
// PrimaryDeviceNumber are the tenant and default device bound to the account.
type Principal struct {
	UserID              uint64
	Username            string
	DisplayName         string
	Domain              string
	RoleID              uint64
	RoleCode            string
	RoleName            string
	DepartmentID        *uint64
	DepartmentName      string
	Permissions         map[string]struct{}
	PrimaryDeviceNumber string
	Enabled             bool
	SessionID           string
}

// HasPermission reports whether the principal holds a permission code. It
// never inspects role codes or names.
func (p Principal) HasPermission(code string) bool {
	if code == "" {
		return false
	}
	_, ok := p.Permissions[code]
	return ok
}

// PermissionCodes returns the principal permissions in stable order.
func (p Principal) PermissionCodes() []string {
	codes := make([]string, 0, len(p.Permissions))
	for code := range p.Permissions {
		codes = append(codes, code)
	}
	sort.Strings(codes)
	return codes
}

type contextKey string

const principalKey contextKey = "auth_principal"

// WithPrincipal attaches a principal to a context. The value is stored behind
// a pointer so the auth middleware and login handler can fill it in after the
// request has started.
func WithPrincipal(ctx context.Context, principal Principal) context.Context {
	return context.WithValue(ctx, principalKey, &principal)
}

// SetPrincipal updates the principal already attached by WithPrincipal. It is
// a no-op when no principal holder exists.
func SetPrincipal(ctx context.Context, principal Principal) {
	if ptr, ok := ctx.Value(principalKey).(*Principal); ok {
		*ptr = principal
	}
}

func PrincipalFromContext(ctx context.Context) (Principal, bool) {
	ptr, ok := ctx.Value(principalKey).(*Principal)
	if !ok || ptr == nil {
		return Principal{}, false
	}
	return *ptr, true
}
