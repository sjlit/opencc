package httpapi

import (
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	auditmodel "github.com/sjlit/opencc/internal/audit"

	"github.com/sjlit/opencc/internal/auth"
	"github.com/sjlit/opencc/internal/metrics"
)

func (s *Server) auditMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.audit == nil || !auditMethod(r.Method) {
			next.ServeHTTP(w, r)
			return
		}
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(sw, r)
		status := sw.status
		if status == 0 {
			status = http.StatusOK
		}
		principal, _ := auth.PrincipalFromContext(r.Context())
		if principal.Username == "" && r.URL.Path != "/api/v1/auth/login" && r.URL.Path != "/api/v1/auth/refresh" {
			return
		}
		entry := auditmodel.Log{
			RequestID:  requestID(r.Context()),
			UserID:     principal.UserID,
			Username:   principal.Username,
			Domain:     principal.Domain,
			Method:     r.Method,
			Path:       truncateAudit(r.URL.Path, 512),
			Status:     status,
			RemoteAddr: truncateAudit(r.RemoteAddr, 64),
			UserAgent:  truncateAudit(r.UserAgent(), 255),
			DurationMS: int(time.Since(start).Milliseconds()),
		}
		if s.auditCh == nil {
			return
		}
		select {
		case s.auditCh <- entry:
		case <-s.auditStop:
			metrics.Counter("audit_dropped_total", map[string]string{"reason": "stopped"}).Add(1)
			s.logger.Warn("audit writer stopped; dropping entry",
				"request_id", entry.RequestID,
				"method", entry.Method,
				"path", entry.Path,
			)
		default:
			metrics.Counter("audit_dropped_total", map[string]string{"reason": "queue_full"}).Add(1)
			s.logger.Error("audit queue full; dropping entry",
				"request_id", entry.RequestID,
				"method", entry.Method,
				"path", entry.Path,
			)
		}
	})
}

func auditMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

func truncateAudit(value string, max int) string {
	if len(value) <= max {
		return value
	}
	value = value[:max]
	for len(value) > 0 && !utf8.ValidString(value) {
		value = value[:len(value)-1]
	}
	return value
}

type auditLogResponse struct {
	ID         uint64    `json:"id"`
	RequestID  string    `json:"request_id"`
	UserID     uint64    `json:"user_id"`
	Username   string    `json:"username"`
	Domain     string    `json:"domain"`
	Method     string    `json:"method"`
	Path       string    `json:"path"`
	Status     int       `json:"status"`
	RemoteAddr string    `json:"remote_addr"`
	UserAgent  string    `json:"user_agent"`
	DurationMS int       `json:"duration_ms"`
	CreatedAt  time.Time `json:"created_at"`
}

func (s *Server) handleAuditLogs(w http.ResponseWriter, r *http.Request) {
	if s.audit == nil {
		writeError(w, http.StatusServiceUnavailable, "AUDIT_UNAVAILABLE", "audit store is not configured", requestID(r.Context()))
		return
	}
	principal, ok := s.requestPrincipal(w, r)
	if !ok {
		return
	}
	limit, offset, err := parsePageQuery(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	window, ok := s.parseTimeWindow(w, r, policyAuditLogs, time.Now())
	if !ok {
		return
	}
	logs, total, err := s.audit.List(r.Context(), auditmodel.Filter{
		Domain:   principal.Domain,
		Username: strings.TrimSpace(r.URL.Query().Get("username")),
		Method:   strings.TrimSpace(r.URL.Query().Get("method")),
		Path:     strings.TrimSpace(r.URL.Query().Get("path")),
		From:     window.From,
		To:       window.To,
		Limit:    limit,
		Offset:   offset,
	})
	if err != nil {
		s.logger.Error("list audit logs failed", "error", err, "request_id", requestID(r.Context()))
		writeError(w, http.StatusInternalServerError, "AUDIT_ERROR", "failed to list audit logs", requestID(r.Context()))
		return
	}
	result := make([]auditLogResponse, 0, len(logs))
	for _, entry := range logs {
		result = append(result, auditLogResponse{
			ID:         entry.ID,
			RequestID:  entry.RequestID,
			UserID:     entry.UserID,
			Username:   entry.Username,
			Domain:     entry.Domain,
			Method:     entry.Method,
			Path:       entry.Path,
			Status:     entry.Status,
			RemoteAddr: entry.RemoteAddr,
			UserAgent:  entry.UserAgent,
			DurationMS: entry.DurationMS,
			CreatedAt:  entry.CreatedAt,
		})
	}
	writeTimeWindowPage(w, http.StatusOK, result, total, limit, offset, window)
}
