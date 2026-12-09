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
