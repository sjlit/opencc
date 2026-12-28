package httpapi

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/config"
	"github.com/sjlit/opencc/internal/reports"
	"github.com/sjlit/opencc/internal/retention"
)

type fakeReportService struct {
	calls    reports.CallReport
	queues   reports.QueueReport
	agents   reports.AgentReport
	timeline reports.TimelineReport
	last     reports.Query
	err      error
}

func (f *fakeReportService) Calls(_ context.Context, q reports.Query) (reports.CallReport, error) {
	f.last = q
	return f.calls, f.err
}

func (f *fakeReportService) Queues(_ context.Context, q reports.Query) (reports.QueueReport, error) {
	f.last = q
	return f.queues, f.err
}

func (f *fakeReportService) Agents(_ context.Context, q reports.Query) (reports.AgentReport, error) {
	f.last = q
	return f.agents, f.err
}

func (f *fakeReportService) Timeline(_ context.Context, _ string, userID uint64, _, _ time.Time, _ *time.Location) (reports.TimelineReport, error) {
	f.last = reports.Query{UserID: userID}
	return f.timeline, f.err
}

type fakeRetentionStatus struct {
	statuses []retention.Status
}

func (f fakeRetentionStatus) Status() []retention.Status { return f.statuses }

func newReportsTestServer(svc *fakeReportService) *Server {
	cfg := config.Default()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return New(Deps{
		Config:        cfg,
		Logger:        logger,
		ReportService: svc,
		Retention: fakeRetentionStatus{statuses: []retention.Status{
			{Target: retention.TargetCDR, Configured: true, RetentionSeconds: 3600, LastDeletedRows: 5},
		}},
	})
}

func reportRequest(method, target string) *http.Request {
	req := httptest.NewRequest(method, target, nil)
	return authorizeTestRequest(req, testDomain)
}

func TestReportsHTTPValidationAndJSON(t *testing.T) {
	svc := &fakeReportService{
		calls: reports.CallReport{
			From: "2026-12-21T00:00:00Z", To: "2026-12-21T01:00:00Z",
			DataUntil: "2026-12-21T01:00:00Z", Truncated: true, Interval: "hour", Timezone: "UTC",
			Summary: reports.CallSummary{Total: 2, Answered: 1},
			Series:  []reports.CallBucket{{Bucket: "2026-12-21T00:00:00Z", Total: 2, Answered: 1}},
		},
		queues: reports.QueueReport{
			DataUntil: "2026-12-21T01:00:00Z",
			Summary:   reports.QueueStats{Offered: 3, Answered: 2, ServiceLevelPct: 50},
			Queues:    []reports.QueueRow{{QueueName: "sales", QueueStats: reports.QueueStats{Offered: 3, Answered: 2}}},
		},
		agents: reports.AgentReport{
			DataUntil: "2026-12-21T01:00:00Z",
			Agents:    []reports.AgentRow{{UserID: 7, Username: "alice", OccupancyPct: 33.33}},
			Summary:   reports.AgentRow{LoggedInSeconds: 3600, OccupancyPct: 33.33},
		},
		timeline: reports.TimelineReport{UserID: 7, Intervals: []reports.TimelineInterval{{ID: 1, State: reports.StateIdle}}},
	}
	server := newReportsTestServer(svc)
	from := "2026-12-21T00:00:00Z"
	to := "2026-12-21T01:00:00Z"
	baseQuery := "?from=" + from + "&to=" + to

	// Valid calls query passes direction/interval to the service.
	rec := httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, reportRequest(http.MethodGet,
		"/api/v1/reports/calls"+baseQuery+"&interval=hour&direction=inbound&tz=Asia/Shanghai"))
	if rec.Code != http.StatusOK {
		t.Fatalf("calls report status=%d body=%s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("X-Report-Data-Until"); got != "2026-12-21T01:00:00Z" {
		t.Fatalf("X-Report-Data-Until = %q", got)
	}
	if svc.last.Interval != "hour" || svc.last.Direction != "inbound" {
		t.Fatalf("unexpected query passthrough: %+v", svc.last)
	}
	var body reports.CallReport
	if err := decodeAPIData(t, rec, &body); err != nil || body.Summary.Total != 2 || !body.Truncated {
		t.Fatalf("unexpected calls body: %s err=%v", rec.Body.String(), err)
	}

	// Queues and agents endpoints.
	rec = httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, reportRequest(http.MethodGet, "/api/v1/reports/queues"+baseQuery+"&queue_name=sales"))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"queue_name":"sales"`) {
		t.Fatalf("queues report: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, reportRequest(http.MethodGet, "/api/v1/reports/agents"+baseQuery+"&user_id=7"))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"username":"alice"`) || svc.last.UserID != 7 {
		t.Fatalf("agents report: %d %s last=%+v", rec.Code, rec.Body.String(), svc.last)
	}

	// CSV export includes BOM/header/TOTAL.
	rec = httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, reportRequest(http.MethodGet, "/api/v1/reports/calls"+baseQuery+"&format=csv"))
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Body.String(), "\xEF\xBB\xBF") ||
		!strings.Contains(rec.Header().Get("Content-Type"), "text/csv") ||
		rec.Header().Get("X-Report-Data-Until") != "2026-12-21T01:00:00Z" ||
		!strings.Contains(rec.Body.String(), "TOTAL") {
		t.Fatalf("calls csv: %d headers=%v body=%q", rec.Code, rec.Header(), rec.Body.String())
	}

	// Timeline endpoint.
	rec = httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, reportRequest(http.MethodGet, "/api/v1/reports/agents/7/intervals"+baseQuery))
	if rec.Code != http.StatusOK || svc.last.UserID != 7 || !strings.Contains(rec.Body.String(), `"state":"idle"`) {
		t.Fatalf("timeline: %d %s last=%+v", rec.Code, rec.Body.String(), svc.last)
	}

	// Missing from/to now falls back to the default report window.
	rec = httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, reportRequest(http.MethodGet, "/api/v1/reports/calls"))
	if rec.Code != http.StatusOK {
		t.Fatalf("default report window status=%d body=%s", rec.Code, rec.Body.String())
	}
	if svc.last.From.IsZero() || svc.last.To.IsZero() || !svc.last.From.Before(svc.last.To) {
		t.Fatalf("default report window not applied: %+v", svc.last)
	}

	// Validation failures.
	badPaths := []string{
		"/api/v1/reports/calls?from=bad",
		"/api/v1/reports/calls?from=" + to + "&to=" + from,
		"/api/v1/reports/calls" + baseQuery + "&interval=minute",
		"/api/v1/reports/calls?from=2019-01-01T00:00:00Z&to=2026-12-21T00:00:00Z",
		"/api/v1/reports/agents/7/intervals?from=2026-12-01T00:00:00Z&to=2026-12-21T00:00:00Z",
		"/api/v1/reports/agents" + baseQuery + "&user_id=abc",
		"/api/v1/reports/agents/abc/intervals" + baseQuery,
	}
	for _, path := range badPaths {
		rec = httptest.NewRecorder()
		server.Handler().ServeHTTP(rec, reportRequest(http.MethodGet, path))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status=%d body=%s", path, rec.Code, rec.Body.String())
		}
	}

	// Unavailable service.
	empty := New(Deps{Config: config.Default(), Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	rec = httptest.NewRecorder()
	empty.Handler().ServeHTTP(rec, reportRequest(http.MethodGet, "/api/v1/reports/calls"+baseQuery))
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "REPORT_UNAVAILABLE") {
		t.Fatalf("unavailable report: %d %s", rec.Code, rec.Body.String())
	}
}

func TestReportsCSVFormulaCellsAreNeutralized(t *testing.T) {
	svc := &fakeReportService{
		queues: reports.QueueReport{
			Summary: reports.QueueStats{Offered: 1},
			Queues: []reports.QueueRow{
				{QueueName: "=cmd|' /C calc'!A0", QueueStats: reports.QueueStats{Offered: 1}},
			},
		},
		agents: reports.AgentReport{
			Agents: []reports.AgentRow{
				{UserID: 1, Username: "+sum", DisplayName: "@evil", OccupancyPct: 1},
				{UserID: 2, Username: " =1+1", DisplayName: "\n=2+2", OccupancyPct: 1},
			},
			Summary: reports.AgentRow{Username: "-1+1", DisplayName: "ok"},
		},
	}
	server := newReportsTestServer(svc)
	baseQuery := "?from=2026-12-21T00:00:00Z&to=2026-12-21T01:00:00Z&format=csv"

	rec := httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, reportRequest(http.MethodGet, "/api/v1/reports/queues"+baseQuery))
	if rec.Code != http.StatusOK {
		t.Fatalf("queues csv status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "'=cmd|") {
		t.Fatalf("queue formula not neutralized: %q", rec.Body.String())
	}

	rec = httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, reportRequest(http.MethodGet, "/api/v1/reports/agents"+baseQuery))
	if rec.Code != http.StatusOK {
		t.Fatalf("agents csv status=%d body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{"'+sum", "'@evil", "'-1+1", "' =1+1", "'\n=2+2"} {
		if !strings.Contains(body, want) {
			t.Fatalf("agent cell %q not neutralized: %q", want, body)
		}
	}
}

func TestRetentionStatusAPI(t *testing.T) {
	svc := &fakeReportService{}
	server := newReportsTestServer(svc)
	rec := httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, reportRequest(http.MethodGet, "/api/v1/system/retention/status"))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var body struct {
		Targets []retention.Status `json:"targets"`
	}
	if err := decodeAPIData(t, rec, &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Targets) != 1 || body.Targets[0].Target != retention.TargetCDR || body.Targets[0].LastDeletedRows != 5 {
		t.Fatalf("unexpected retention body: %+v", body)
	}
	// Supervisors cannot read admin retention status.
	req := reportRequest(http.MethodGet, "/api/v1/system/retention/status")
	req = authorizeTestRequestWith(req, testDomain, "supervisor", "1001")
	rec = httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("supervisor retention status=%d", rec.Code)
	}
}

func TestReportsRecomputingReturnsConflict(t *testing.T) {
	svc := &fakeReportService{
		err: &reports.RecomputingError{
			Kind:       reports.RollupKindCalls,
			Domain:     testDomain,
			Buckets:    []time.Time{time.Date(2026, 12, 21, 2, 0, 0, 0, time.UTC)},
			RetryAfter: 3 * time.Second,
		},
	}
	server := newReportsTestServer(svc)
	rec := httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, reportRequest(http.MethodGet,
		"/api/v1/reports/calls?from=2026-12-21T00:00:00Z&to=2026-12-21T01:00:00Z"))
	if rec.Code != http.StatusConflict ||
		!strings.Contains(rec.Body.String(), "REPORT_RECOMPUTING") ||
		rec.Header().Get("Retry-After") != "3" {
		t.Fatalf("recomputing response: status=%d headers=%v body=%s", rec.Code, rec.Header(), rec.Body.String())
	}
}
