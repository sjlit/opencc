// Package identity contains pure authenticated-principal value types shared
// by auth, HTTP and push without pulling in persistence or runtime packages.
package identity

import "sort"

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
