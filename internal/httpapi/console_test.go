package httpapi

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/sjlit/opencc/internal/config"
)

func consoleTestAssets() fstest.MapFS {
	return fstest.MapFS{
		"index.html":         {Data: []byte("<!doctype html><div id=\"app\"></div>")},
		"static/app-abc.js":  {Data: []byte("console.log('ok')")},
		"static/app-abc.css": {Data: []byte("body{margin:0}")},
	}
}

func consoleTestServer(t *testing.T) *Server {
	t.Helper()
	cfg := config.Default()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return New(Deps{Config: cfg, Logger: logger, Console: consoleTestAssets()})
}

func TestConsoleRoutes(t *testing.T) {
	s := consoleTestServer(t)

	t.Run("root redirects to console", func(t *testing.T) {
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
		if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/console/" {
			t.Fatalf("expected redirect to /console/, got %d %q", rec.Code, rec.Header().Get("Location"))
		}
	})

	t.Run("console without slash redirects", func(t *testing.T) {
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/console", nil))
		if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/console/" {
			t.Fatalf("expected redirect to /console/, got %d %q", rec.Code, rec.Header().Get("Location"))
		}
	})

	t.Run("index served with no-cache and security headers", func(t *testing.T) {
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/console/", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), `id="app"`) {
			t.Fatalf("unexpected body: %s", rec.Body.String())
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-cache" {
			t.Fatalf("Cache-Control = %q", got)
		}
		if rec.Header().Get("X-Content-Type-Options") != "nosniff" ||
			rec.Header().Get("X-Frame-Options") != "DENY" ||
			rec.Header().Get("Referrer-Policy") != "strict-origin-when-cross-origin" {
			t.Fatalf("missing security headers: %v", rec.Header())
		}
	})

	t.Run("spa fallback returns index", func(t *testing.T) {
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/console/dashboard", nil))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `id="app"`) {
			t.Fatalf("expected index fallback, got %d %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("asset served immutable", func(t *testing.T) {
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/console/static/app-abc.js", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d", rec.Code)
		}
		if rec.Body.String() != "console.log('ok')" {
			t.Fatalf("unexpected asset body: %q", rec.Body.String())
		}
		if got := rec.Header().Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
			t.Fatalf("Cache-Control = %q", got)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "javascript") {
			t.Fatalf("Content-Type = %q", ct)
		}
	})

	t.Run("missing static asset is 404 not index", func(t *testing.T) {
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/console/static/missing.js", nil))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("missing file with extension is 404", func(t *testing.T) {
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/console/favicon.ico", nil))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d", rec.Code)
		}
	})

	t.Run("path traversal rejected", func(t *testing.T) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/console/../api/v1/version", nil)
		s.Handler().ServeHTTP(rec, req)
		if rec.Code == http.StatusOK && strings.Contains(rec.Body.String(), `id="app"`) {
			t.Fatalf("traversal should not serve index: %d %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("head request works", func(t *testing.T) {
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodHead, "/console/", nil))
		if rec.Code != http.StatusOK || rec.Body.Len() != 0 {
			t.Fatalf("head status = %d body len = %d", rec.Code, rec.Body.Len())
		}
	})

	t.Run("non-read methods are rejected", func(t *testing.T) {
		for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
			rec := httptest.NewRecorder()
			s.Handler().ServeHTTP(rec, httptest.NewRequest(method, "/console/", nil))
			if rec.Code != http.StatusMethodNotAllowed {
				t.Fatalf("%s status = %d", method, rec.Code)
			}
			if allow := rec.Header().Get("Allow"); allow != "GET, HEAD" {
				t.Fatalf("%s Allow = %q", method, allow)
			}
		}
	})
}

func TestConsoleDoesNotInterceptExistingRoutes(t *testing.T) {
	s := consoleTestServer(t)

	cases := []struct {
		path string
		code int
	}{
		{"/healthz", http.StatusOK},
		{"/readyz", http.StatusOK},
		{"/api/v1/version", http.StatusUnauthorized},
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if rec.Code != tc.code {
			t.Fatalf("%s status = %d, want %d body=%s", tc.path, rec.Code, tc.code, rec.Body.String())
		}
	}

	// Unknown API paths must stay JSON 404, not SPA HTML.
	rec := httptest.NewRecorder()
	req := authorizeTestRequest(httptest.NewRequest(http.MethodGet, "/api/v1/does-not-exist", nil), testDomain)
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), `id="app"`) {
		t.Fatalf("api 404 intercepted: %d %s", rec.Code, rec.Body.String())
	}
}

func TestConsoleDisabledWithoutAssets(t *testing.T) {
	cfg := config.Default()
	s := New(Deps{Config: cfg, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/console/", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 without console assets, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code == http.StatusFound {
		t.Fatalf("root should not redirect without console assets")
	}
}
