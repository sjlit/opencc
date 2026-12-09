package httpapi

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/sjlit/opencc/internal/config"
	"github.com/sjlit/opencc/internal/store"
)

type fakeAuditStore struct {
	mu      sync.Mutex
	entries []store.AuditLog
	err     error
}

func (f *fakeAuditStore) Write(_ context.Context, entry store.AuditLog) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	f.entries = append(f.entries, entry)
	return nil
}

func (f *fakeAuditStore) List(_ context.Context, filter store.AuditLogFilter) ([]store.AuditLog, int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, 0, f.err
	}
	result := make([]store.AuditLog, 0)
	for _, entry := range f.entries {
		if entry.Domain == filter.Domain {
			result = append(result, entry)
		}
	}
	return result, int64(len(result)), nil
}

func TestAuditMiddlewareRecordsMutation(t *testing.T) {
	audit := &fakeAuditStore{}
	cfg := config.Default()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := New(Deps{Config: cfg, Logger: logger, Audit: audit, Auth: &fakeAuthService{}})

	req := authorizeTestRequest(httptest.NewRequest(http.MethodPost, "/api/v1/auth/logout", nil), testDomain)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("logout status = %d", rec.Code)
	}
	s.Close()
	if len(audit.entries) != 1 {
		t.Fatalf("audit entries = %d", len(audit.entries))
	}
	entry := audit.entries[0]
	if entry.Method != http.MethodPost || entry.Path != "/api/v1/auth/logout" ||
		entry.Username != "tester" || entry.Domain != testDomain || entry.Status != http.StatusNoContent {
		t.Fatalf("unexpected audit entry: %+v", entry)
	}
}

func TestAuditLogQueryRequiresAdmin(t *testing.T) {
	audit := &fakeAuditStore{entries: []store.AuditLog{
		{Domain: testDomain, Username: "tester", Method: http.MethodPost, Path: "/api/v1/devices", Status: 201},
	}}
	cfg := config.Default()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := New(Deps{Config: cfg, Logger: logger, Audit: audit, Auth: &fakeAuthService{}})
	t.Cleanup(s.Close)

	req := authorizeTestRequest(httptest.NewRequest(http.MethodGet, "/api/v1/audit-logs", nil), testDomain)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"total":1`) {
		t.Fatalf("audit list status=%d body=%s", rec.Code, rec.Body.String())
	}

	req = authorizeTestRequestWith(httptest.NewRequest(http.MethodGet, "/api/v1/audit-logs", nil), testDomain, "agent", "1001")
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("agent audit list status = %d", rec.Code)
	}
}
