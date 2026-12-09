package httpapi

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/sjlit/opencc/internal/config"
)

func TestMetricsEndpointDisabledByDefault(t *testing.T) {
	cfg := config.Default()
	s := New(Deps{Config: cfg, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d", rec.Code)
	}
}

func TestMetricsEndpointCIDR(t *testing.T) {
	cfg := config.Default()
	cfg.Metrics.Enabled = true
	cfg.Metrics.AllowedCIDRs = []string{"192.0.2.0/24"}
	s := New(Deps{Config: cfg, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})

	allowed := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	allowed.RemoteAddr = "192.0.2.10:1234"
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, allowed)
	if rec.Code != http.StatusOK {
		t.Fatalf("allowed status = %d: %s", rec.Code, rec.Body.String())
	}

	denied := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	denied.RemoteAddr = "10.0.0.1:1234"
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, denied)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("denied status = %d", rec.Code)
	}
}
