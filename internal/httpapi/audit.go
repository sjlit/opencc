package httpapi

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/sjlit/opencc/internal/auth"
	"github.com/sjlit/opencc/internal/store"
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
		entry := store.AuditLog{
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
			s.logger.Warn("audit writer stopped; dropping entry",
				"request_id", entry.RequestID,
				"method", entry.Method,
				"path", entry.Path,
			)
		default:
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
	principal, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	from, err := parseAuditTime(r.URL.Query().Get("from"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid from: "+err.Error(), requestID(r.Context()))
		return
	}
	to, err := parseAuditTime(r.URL.Query().Get("to"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid to: "+err.Error(), requestID(r.Context()))
		return
	}
	limit, offset, err := parseAuditPagination(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	logs, total, err := s.audit.List(r.Context(), store.AuditLogFilter{
		Domain:   principal.Domain,
		Username: strings.TrimSpace(r.URL.Query().Get("username")),
		Method:   strings.TrimSpace(r.URL.Query().Get("method")),
		Path:     strings.TrimSpace(r.URL.Query().Get("path")),
		From:     from,
		To:       to,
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
	writeJSON(w, http.StatusOK, map[string]any{
		"logs":   result,
		"total":  total,
		"limit":  limit,
		"offset": offset,
	})
}

func parseAuditTime(raw string) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, nil
	}
	if epoch, err := strconv.ParseInt(raw, 10, 64); err == nil {
		return time.Unix(epoch, 0), nil
	}
	return time.Parse(time.RFC3339, raw)
}

func parseAuditPagination(r *http.Request) (int, int, error) {
	limit := 50
	offset := 0
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value <= 0 {
			return 0, 0, errors.New("limit must be a positive integer")
		}
		if value > 500 {
			value = 500
		}
		limit = value
	}
	if raw := strings.TrimSpace(r.URL.Query().Get("offset")); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 0 {
			return 0, 0, errors.New("offset must be a non-negative integer")
		}
		offset = value
	}
	return limit, offset, nil
}
