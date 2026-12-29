package httpapi

import (
	"context"
	"net/http"
	"strings"

	teldomain "github.com/sjlit/opencc/internal/telephony/domain"

	"github.com/sjlit/opencc/internal/auth"
	"github.com/sjlit/opencc/internal/authz"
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
	domain := teldomain.NormalizeDomain(principal.Domain)
	if domain == "" {
		writeError(w, http.StatusForbidden, "FORBIDDEN", "login account has no domain", requestID(r.Context()))
		return "", false
	}
	return domain, true
}

// requestPrimaryDeviceNumber returns the default device bound to the account.
func (s *Server) requestPrimaryDeviceNumber(w http.ResponseWriter, r *http.Request) (string, bool) {
	principal, ok := s.requestPrincipal(w, r)
	if !ok {
		return "", false
	}
	number := strings.TrimSpace(principal.PrimaryDeviceNumber)
	if number == "" {
		writeError(w, http.StatusBadRequest, "DEVICE_REQUIRED", "login account has no primary device", requestID(r.Context()))
		return "", false
	}
	return number, true
}

// targetDomain resolves an optional transfer target domain. Cross-domain
// transfers are rejected until a platform administrator role exists.
func (s *Server) targetDomain(w http.ResponseWriter, r *http.Request, requested string) (string, bool) {
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return "", false
	}
	target := teldomain.NormalizeDomain(requested)
	if target == "" {
		target = domain
	}
	if target != domain {
		writeError(w, http.StatusForbidden, "CROSS_DOMAIN_FORBIDDEN", "cross-domain transfer is not allowed", requestID(r.Context()))
		return "", false
	}
	return target, true
}

func (s *Server) requirePermission(w http.ResponseWriter, r *http.Request, code string) (auth.Principal, bool) {
	principal, ok := s.requestPrincipal(w, r)
	if !ok {
		return auth.Principal{}, false
	}
	if !principal.HasPermission(code) {
		writeError(w, http.StatusForbidden, "FORBIDDEN", "permission required: "+code, requestID(r.Context()))
		return auth.Principal{}, false
	}
	return principal, true
}

// allowPermission wraps a handler with a single permission check.
func (s *Server) allowPermission(code string) func(http.HandlerFunc) http.HandlerFunc {
	return func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if _, ok := s.requirePermission(w, r, code); !ok {
				return
			}
			next(w, r)
		}
	}
}

// allowView allows any one of the listed page view permissions.
func (s *Server) allowView(pagePaths ...string) func(http.HandlerFunc) http.HandlerFunc {
	codes := make([]string, 0, len(pagePaths))
	for _, path := range pagePaths {
		if code := authz.ViewCode(path); code != "" {
			codes = append(codes, code)
		}
	}
	return s.allowAny(codes...)
}

func (s *Server) allowAction(code string) func(http.HandlerFunc) http.HandlerFunc {
	return s.allowPermission(code)
}

// allowActionOrView allows either one operation permission or any of the
// listed page view permissions. It is used by shared read endpoints whose
// callers span monitoring and administration pages.
func (s *Server) allowActionOrView(code string, pagePaths ...string) func(http.HandlerFunc) http.HandlerFunc {
	codes := make([]string, 0, len(pagePaths)+1)
	if code != "" {
		codes = append(codes, code)
	}
	for _, path := range pagePaths {
		if view := authz.ViewCode(path); view != "" {
			codes = append(codes, view)
		}
	}
	return s.allowAny(codes...)
}

func (s *Server) allowAny(codes ...string) func(http.HandlerFunc) http.HandlerFunc {
	return func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			principal, ok := s.requestPrincipal(w, r)
			if !ok {
				return
			}
			for _, code := range codes {
				if principal.HasPermission(code) {
					next(w, r)
					return
				}
			}
			writeError(w, http.StatusForbidden, "FORBIDDEN", "insufficient permission", requestID(r.Context()))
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
