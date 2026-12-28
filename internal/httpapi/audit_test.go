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
	"time"

	auditmodel "github.com/sjlit/opencc/internal/audit"
	"github.com/sjlit/opencc/internal/config"
)

type fakeAuditStore struct {
	mu      sync.Mutex
	entries []auditmodel.Log
	err     error
}

func (f *fakeAuditStore) Write(_ context.Context, entry auditmodel.Log) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	f.entries = append(f.entries, entry)
	return nil
}

func (f *fakeAuditStore) List(_ context.Context, filter auditmodel.Filter) ([]auditmodel.Log, int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, 0, f.err
	}
	result := make([]auditmodel.Log, 0)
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
	if rec.Code != http.StatusOK {
		t.Fatalf("logout status = %d", rec.Code)
	}
	s.Close(context.Background())
	if len(audit.entries) != 1 {
		t.Fatalf("audit entries = %d", len(audit.entries))
	}
	entry := audit.entries[0]
	if entry.Method != http.MethodPost || entry.Path != "/api/v1/auth/logout" ||
		entry.Username != "tester" || entry.Domain != testDomain || entry.Status != http.StatusOK {
		t.Fatalf("unexpected audit entry: %+v", entry)
	}
}

func TestAuditLogQueryRequiresAdmin(t *testing.T) {
	audit := &fakeAuditStore{entries: []auditmodel.Log{
		{Domain: testDomain, Username: "tester", Method: http.MethodPost, Path: "/api/v1/devices", Status: 201},
	}}
	cfg := config.Default()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := New(Deps{Config: cfg, Logger: logger, Audit: audit, Auth: &fakeAuthService{}})
	t.Cleanup(func() { s.Close(context.Background()) })

	req := authorizeTestRequest(httptest.NewRequest(http.MethodGet, "/api/v1/audit-logs", nil), testDomain)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"total":1`) ||
		!strings.Contains(rec.Body.String(), `"items"`) || !strings.Contains(rec.Body.String(), `"window"`) {
		t.Fatalf("audit list status=%d body=%s", rec.Code, rec.Body.String())
	}

	req = authorizeTestRequestWith(httptest.NewRequest(http.MethodGet, "/api/v1/audit-logs", nil), testDomain, "agent", "1001")
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("agent audit list status = %d", rec.Code)
	}
}

type slowAuditStore struct {
	delay time.Duration
}

func (s slowAuditStore) Write(context.Context, auditmodel.Log) error {
	time.Sleep(s.delay)
	return nil
}

func (s slowAuditStore) List(context.Context, auditmodel.Filter) ([]auditmodel.Log, int64, error) {
	return nil, 0, nil
}

func TestAuditCloseHonorsContextDeadline(t *testing.T) {
	cfg := config.Default()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := New(Deps{
		Config: cfg,
		Logger: logger,
		Audit:  slowAuditStore{delay: 500 * time.Millisecond},
		Auth:   &fakeAuthService{},
	})

	req := authorizeTestRequest(httptest.NewRequest(http.MethodPost, "/api/v1/auth/logout", nil), testDomain)
	s.Handler().ServeHTTP(httptest.NewRecorder(), req)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	start := time.Now()
	s.Close(ctx)
	if elapsed := time.Since(start); elapsed > 200*time.Millisecond {
		t.Fatalf("Close took %s, want it to honor the context deadline", elapsed)
	}
}
