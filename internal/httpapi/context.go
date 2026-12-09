package httpapi

import (
	"context"
	"net/http"
	"strings"

	"github.com/sjlit/opencc/internal/auth"
	"github.com/sjlit/opencc/internal/store"
	"github.com/sjlit/opencc/internal/telephony"
)

type contextKey string

const (
	requestIDKey contextKey = "request_id"
)

func withRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, requestIDKey, id)
}

func requestID(ctx context.Context) string {
	if id, ok := ctx.Value(requestIDKey).(string); ok {
		return id
	}
	return ""
}

// requestPrincipal returns the authenticated principal or writes a 401. The
// auth middleware normally guarantees this, but handlers keep the check as a
// defence in depth.
func (s *Server) requestPrincipal(w http.ResponseWriter, r *http.Request) (auth.Principal, bool) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok || principal.Username == "" {
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "authentication required", requestID(r.Context()))
		return auth.Principal{}, false
	}
	return principal, true
}

// requestDomain resolves the tenant from the authenticated principal. All
// business handlers use this instead of a domain path value.
func (s *Server) requestDomain(w http.ResponseWriter, r *http.Request) (string, bool) {
	principal, ok := s.requestPrincipal(w, r)
	if !ok {
		return "", false
	}
	domain := telephony.NormalizeDomain(principal.Domain)
	if domain == "" {
		writeError(w, http.StatusForbidden, "FORBIDDEN", "login account has no domain", requestID(r.Context()))
		return "", false
	}
	return domain, true
}

// requestExtension returns the SIP extension bound to the login account.
func (s *Server) requestExtension(w http.ResponseWriter, r *http.Request) (string, bool) {
	principal, ok := s.requestPrincipal(w, r)
	if !ok {
		return "", false
	}
	extension := strings.TrimSpace(principal.Extension)
	if extension == "" {
		writeError(w, http.StatusBadRequest, "USER_EXTENSION_REQUIRED", "login account has no bound extension", requestID(r.Context()))
		return "", false
	}
	return extension, true
}

// targetDomain resolves an optional transfer target domain. Cross-domain
// transfers are rejected until a platform administrator role exists.
func (s *Server) targetDomain(w http.ResponseWriter, r *http.Request, requested string) (string, bool) {
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return "", false
	}
	target := telephony.NormalizeDomain(requested)
	if target == "" {
		target = domain
	}
	if target != domain {
		writeError(w, http.StatusForbidden, "CROSS_DOMAIN_FORBIDDEN", "cross-domain transfer is not allowed", requestID(r.Context()))
		return "", false
	}
	return target, true
}

func (s *Server) requireAdmin(w http.ResponseWriter, r *http.Request) (auth.Principal, bool) {
	principal, ok := s.requestPrincipal(w, r)
	if !ok {
		return auth.Principal{}, false
	}
	if principal.Role != store.UserRoleAdmin {
		writeError(w, http.StatusForbidden, "FORBIDDEN", "administrator role required", requestID(r.Context()))
		return auth.Principal{}, false
	}
	return principal, true
}

// requireRoles wraps a handler with a role check. It is used at route
// registration for business endpoints that are not restricted inside the
// handler itself.
func (s *Server) requireRoles(roles ...string) func(http.HandlerFunc) http.HandlerFunc {
	return func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			principal, ok := s.requestPrincipal(w, r)
			if !ok {
				return
			}
			for _, role := range roles {
				if principal.Role == role {
					next(w, r)
					return
				}
			}
			writeError(w, http.StatusForbidden, "FORBIDDEN", "insufficient role", requestID(r.Context()))
		}
	}
}

type statusWriter struct {
	http.ResponseWriter
	status int
	bytes  int
}

func (w *statusWriter) WriteHeader(status int) {
	if w.status != 0 {
		return
	}
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusWriter) Write(buf []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	n, err := w.ResponseWriter.Write(buf)
	w.bytes += n
	return n, err
}

// Unwrap lets http.ResponseController reach the underlying writer (Flush,
// deadlines, hijack) without losing the status/bytes accounting.
func (w *statusWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}
