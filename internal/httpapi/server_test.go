package httpapi

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/sjlit/opencc/internal/config"
)

func TestHealthAndAuth(t *testing.T) {
	cfg := config.Default()
	cfg.Auth.APIKey = "secret"
	s := New(cfg, nil, nil, nil, nil)

	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("health status %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/version", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected unauthorized, got %d", rec.Code)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/version", nil)
	req.Header.Set("X-API-Key", "secret")
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("version status %d", rec.Code)
	}
}

func TestDebugAndFSXMLAreGated(t *testing.T) {
	cfg := config.Default()
	cfg.Auth.APIKey = "secret"
	s := New(cfg, nil, nil, nil, nil)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/system/esl/api", nil)
	req.Header.Set("X-API-Key", "secret")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("debug API should be disabled, got %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/fs/xml", nil)
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("fsxml should be disabled, got %d", rec.Code)
	}
}
