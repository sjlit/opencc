package httpapi

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sjlit/opencc/internal/config"
)

func TestRecoverMiddlewareLogsRequestID(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, nil))
	server := &Server{logger: log}
	handler := server.requestIDMiddleware(server.recoverMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("boom")
	})))
	req := httptest.NewRequest(http.MethodGet, "/boom", nil)
	req.Header.Set("X-Request-ID", "req-panic")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	if got := rec.Header().Get("X-Request-ID"); got != "req-panic" {
		t.Fatalf("response X-Request-ID = %q", got)
	}
	logged := buf.String()
	if !strings.Contains(logged, "request_id=req-panic") {
		t.Fatalf("panic log missing request_id:\n%s", logged)
	}
}

func TestLoggingMiddlewareQuietsProbesAndMetrics(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	server := New(Deps{Config: config.Default(), Logger: logger})

	for _, path := range []string{"/healthz", "/readyz", "/metrics"} {
		rec := httptest.NewRecorder()
		server.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	}
	logged := buf.String()
	if strings.Contains(logged, "level=INFO") {
		t.Fatalf("probe/metrics request logged at INFO:\n%s", logged)
	}
	if !strings.Contains(logged, "level=DEBUG") {
		t.Fatalf("probe/metrics request was not logged at DEBUG:\n%s", logged)
	}
}
