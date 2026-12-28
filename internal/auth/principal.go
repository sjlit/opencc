package auth

import (
	"context"

	"github.com/sjlit/opencc/internal/identity"
)

type Principal = identity.Principal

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
