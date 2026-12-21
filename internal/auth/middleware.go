package auth

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
)

// Middleware requires a Bearer access token for every /api/v1 route except
// login and refresh. Requests that already carry a principal (internal
// composition or tests) pass through unchanged.
func (s *Service) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if principal, ok := PrincipalFromContext(r.Context()); ok && principal.Username != "" {
			next.ServeHTTP(w, r)
			return
		}
		ctx := r.Context()
		if _, ok := PrincipalFromContext(ctx); !ok {
			ctx = WithPrincipal(ctx, Principal{})
			r = r.WithContext(ctx)
		}

		if isPublicAuthPath(r) {
			next.ServeHTTP(w, r)
			return
		}
		raw, ok := bearerToken(r)
		if !ok {
			writeAuthError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "missing bearer token")
			return
		}
		principal, err := s.Authenticate(ctx, raw)
		if err != nil {
			if errors.Is(err, ErrTokenExpired) {
				writeAuthError(w, r, http.StatusUnauthorized, "TOKEN_EXPIRED", "access token expired")
				return
			}
			writeAuthError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "invalid access token")
			return
		}
		SetPrincipal(ctx, principal)
		next.ServeHTTP(w, r)
	})
}

// RequirePrincipal is the fallback middleware used when no auth service is
// configured (unit tests inject a principal into the request context). It
// never allows an unauthenticated production request through.
func RequirePrincipal(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if principal, ok := PrincipalFromContext(r.Context()); ok && principal.Username != "" {
			next.ServeHTTP(w, r)
			return
		}
		writeAuthError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "authentication is not configured")
	})
}

func isPublicAuthPath(r *http.Request) bool {
	switch r.Method + " " + r.URL.Path {
	case "POST /api/v1/auth/login",
		"POST /api/v1/auth/refresh",
		// The WebSocket handshake cannot carry a Bearer header from a
		// browser; the handler validates a one-time ticket instead.
		"GET /api/v1/events/ws":
		return true
	default:
		return false
	}
}

func bearerToken(r *http.Request) (string, bool) {
	header := strings.TrimSpace(r.Header.Get("Authorization"))
	if header == "" {
		return "", false
	}
	scheme, value, ok := strings.Cut(header, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	value = strings.TrimSpace(value)
	if value == "" {
		return "", false
	}
	return value, true
}

func writeAuthError(w http.ResponseWriter, r *http.Request, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("WWW-Authenticate", "Bearer")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"code":       code,
		"message":    message,
		"request_id": r.Header.Get("X-Request-ID"),
	})
}
