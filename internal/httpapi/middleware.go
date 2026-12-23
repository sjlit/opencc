package httpapi

import (
	"encoding/json"
	"net/http"
	"runtime/debug"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/sjlit/opencc/internal/auth"
	"github.com/sjlit/opencc/internal/logger"
	"github.com/sjlit/opencc/internal/metrics"
)

func (s *Server) requestIDMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get("X-Request-ID")
		if id == "" {
			id = uuid.NewString()
		}
		w.Header().Set("X-Request-ID", id)
		r.Header.Set("X-Request-ID", id)
		ctx := withRequestID(r.Context(), id)
		ctx = logger.WithFields(ctx, "request_id", id)
		// Attach a mutable principal holder so outer logging/audit middleware
		// can see the identity filled in by auth or the login handler.
		if _, ok := auth.PrincipalFromContext(ctx); !ok {
			ctx = auth.WithPrincipal(ctx, auth.Principal{})
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (s *Server) loggingMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(sw, r)
		status := sw.status
		if status == 0 {
			status = http.StatusOK
		}
		route := r.Pattern
		if route == "" {
			route = "unmatched"
		}
		elapsed := time.Since(start)
		metrics.Counter("http_requests_total", map[string]string{
			"method": r.Method,
			"route":  route,
			"status": strconv.Itoa(status),
		}).Add(1)
		s.requestDurationHistogram(r.Method, route, strconv.Itoa(status)).ObserveDuration(elapsed)
		principal, _ := auth.PrincipalFromContext(r.Context())
		log := logger.From(r.Context(), s.logger)
		logAt := log.Info
		switch route {
		case "GET /metrics", "GET /healthz", "GET /readyz":
			// Probes and Prometheus scrapes are periodic; keep them out of the
			// normal access log unless debug logging is enabled.
			logAt = log.Debug
		}
		logAt("http request",
			"user_id", principal.UserID,
			"username", principal.Username,
			"domain", principal.Domain,
			"method", r.Method,
			"path", r.URL.Path,
			"status", status,
			"bytes", sw.bytes,
			"duration", elapsed,
			"remote", r.RemoteAddr,
		)
	})
}

func (s *Server) requestDurationHistogram(method, route, status string) *metrics.Histogram {
	key := method + "\x00" + route + "\x00" + status
	if cached, ok := s.durationHistograms.Load(key); ok {
		return cached.(*metrics.Histogram)
	}
	h := metrics.HistogramSeries("http_request_duration_seconds", map[string]string{
		"method": method,
		"route":  route,
		"status": status,
	}, nil)
	actual, _ := s.durationHistograms.LoadOrStore(key, h)
	return actual.(*metrics.Histogram)
}

func (s *Server) recoverMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if value := recover(); value != nil {
				logger.From(r.Context(), s.logger).Error("http panic",
					"method", r.Method,
					"path", r.URL.Path,
					"panic", value,
					"stack", string(debug.Stack()),
				)
				writeError(w, http.StatusInternalServerError, "INTERNAL", "internal server error", requestID(r.Context()))
			}
		}()
		next.ServeHTTP(w, r)
	})
}

const maxJSONBodyBytes = 1 << 20

func decodeJSONBody(w http.ResponseWriter, r *http.Request, dst any) error {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxJSONBodyBytes))
	decoder.DisallowUnknownFields()
	return decoder.Decode(dst)
}

// apiEnvelope is the uniform JSON response for every /api/v1 JSON endpoint.
// HTTP status continues to carry transport semantics; code carries a stable
// machine-readable business code.
type apiEnvelope struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Data      any    `json:"data"`
	RequestID string `json:"request_id"`
}

func writeEnvelope(w http.ResponseWriter, status int, code, message string, data any, requestID string) {
	if requestID == "" {
		requestID = w.Header().Get("X-Request-ID")
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(apiEnvelope{
		Code:      code,
		Message:   message,
		Data:      data,
		RequestID: requestID,
	})
}

// writeJSON writes a successful API response wrapped in the uniform envelope.
func writeJSON(w http.ResponseWriter, status int, value any) {
	writeEnvelope(w, status, "OK", "ok", value, "")
}

// writeRawJSON writes a body without the API envelope. It is reserved for
// infrastructure endpoints such as /healthz and /readyz.
func writeRawJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, status int, code, message, requestID string) {
	writeEnvelope(w, status, code, message, nil, requestID)
}
