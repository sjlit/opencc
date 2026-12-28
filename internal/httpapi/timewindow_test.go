package httpapi

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/config"
)

func windowRequest(query string) *http.Request {
	return httptest.NewRequest(http.MethodGet, "/api/v1/test"+query, nil)
}

func TestParseTimeWindowDefaultsAndClamps(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	origLocal := time.Local
	time.Local = loc
	t.Cleanup(func() { time.Local = origLocal })
	now := time.Date(2026, 12, 22, 10, 30, 0, 0, loc)

	window, err := parseTimeWindow(windowRequest(""), policyCDRCalls, now)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !window.To.Equal(now) || !window.From.Equal(now.Add(-24*time.Hour)) {
		t.Fatalf("unexpected default window: %+v", window)
	}

	// Explicit future upper bound is clamped to now.
	window, err = parseTimeWindow(
		windowRequest("?from=2026-12-22T09:00:00%2B08:00&to=2026-12-23T00:00:00%2B08:00"),
		policyCDRCalls,
		now,
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !window.To.Equal(now) {
		t.Fatalf("to = %s, want %s", window.To, now)
	}

	// Missing from uses the default span relative to an explicit to.
	window, err = parseTimeWindow(windowRequest("?to=2026-12-22T08:00:00Z"), policyCDRCalls, now)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !window.From.Equal(time.Date(2026, 12, 21, 16, 0, 0, 0, loc)) {
		t.Fatalf("from = %s", window.From)
	}

	// Explicit fractional seconds are preserved and echoed in the system zone.
	window, err = parseTimeWindow(
		windowRequest("?from=2026-12-22T09:00:00.900%2B08:00&to=2026-12-22T10:00:00.900%2B08:00"),
		policyCDRCalls,
		now,
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := window.Response(); got.From != "2026-12-22T09:00:00.9+08:00" || got.To != "2026-12-22T10:00:00.9+08:00" {
		t.Fatalf("unexpected system-timezone window: %+v", got)
	}

	// Default "today" preset starts at system-timezone midnight.
	window, err = parseTimeWindow(windowRequest(""), policyReports, now)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	wantStart := time.Date(2026, 12, 22, 0, 0, 0, 0, loc)
	if !window.From.Equal(wantStart) || !window.To.Equal(now) {
		t.Fatalf("unexpected today window: %+v", window)
	}
}

func TestFlowRunsLast30dSurvivesClockSkew(t *testing.T) {
	click := time.Date(2026, 12, 22, 10, 30, 0, 900_000_000, time.UTC)
	from := click.Add(-30 * 24 * time.Hour).Truncate(time.Second)
	to := click.Truncate(time.Second)
	query := "?from=" + strconv.FormatInt(from.Unix(), 10) + "&to=" + strconv.FormatInt(to.Unix(), 10)
	// The server processes the request a moment later than the client click.
	window, err := parseTimeWindow(windowRequest(query), policyFlowRuns, click.Add(5*time.Second))
	if err != nil {
		t.Fatalf("last30d rejected across second boundary: %v", err)
	}
	if !window.From.Equal(from) || !window.To.Equal(to) {
		t.Fatalf("unexpected window: %+v", window)
	}
}

func TestParseTimeWindowRejectsInvalidWindows(t *testing.T) {
	now := time.Date(2026, 12, 22, 10, 30, 0, 0, time.UTC)
	cases := []struct {
		name  string
		query string
		code  string
	}{
		{"bad from", "?from=not-a-time", "INVALID_TIME_RANGE"},
		{"bad to", "?to=not-a-time", "INVALID_TIME_RANGE"},
		{"reversed", "?from=2026-12-22T10:00:00Z&to=2026-12-22T09:00:00Z", "INVALID_TIME_RANGE"},
		{"equal", "?from=2026-12-22T10:00:00Z&to=2026-12-22T10:00:00Z", "INVALID_TIME_RANGE"},
		{"too large", "?from=2026-11-01T00:00:00Z&to=2026-12-22T10:00:00Z", "TIME_RANGE_TOO_LARGE"},
		{"too old", "?from=2020-01-01T00:00:00Z&to=2020-01-02T00:00:00Z", "TIME_RANGE_OUT_OF_BOUNDS"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseTimeWindow(windowRequest(tc.query), policyCDRCalls, now)
			if err == nil {
				t.Fatalf("expected error")
			}
			if err.Code != tc.code {
				t.Fatalf("code = %s, want %s", err.Code, tc.code)
			}
		})
	}
}

func TestParseTimeWindowUnixSeconds(t *testing.T) {
	now := time.Date(2026, 12, 22, 10, 30, 0, 0, time.UTC)
	from := now.Add(-time.Hour).Unix()
	to := now.Unix()
	window, err := parseTimeWindow(
		windowRequest("?from="+strconv.FormatInt(from, 10)+"&to="+strconv.FormatInt(to, 10)),
		policyCDRCalls,
		now,
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if window.From.Unix() != from || window.To.Unix() != to {
		t.Fatalf("unexpected window: %+v", window)
	}
}

func TestQueryPoliciesEndpoint(t *testing.T) {
	cfg := config.Default()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := New(Deps{Config: cfg, Logger: logger})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/query-policies", nil)
	req = authorizeTestRequest(req, testDomain)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var body struct {
		Policies         map[string]timeWindowPolicyResponse `json:"policies"`
		Timezone         string                              `json:"timezone"`
		UTCOffsetSeconds int                                 `json:"utc_offset_seconds"`
		ServerNow        string                              `json:"server_now"`
	}
	if err := decodeAPIData(t, rec, &body); err != nil {
		t.Fatal(err)
	}
	cdr, ok := body.Policies["cdr_calls"]
	if !ok {
		t.Fatalf("missing cdr_calls policy: %+v", body.Policies)
	}
	if cdr.DefaultPreset != "last24h" || cdr.DefaultSpanSeconds != 86400 ||
		cdr.MaxSpanSeconds != 31*86400 || cdr.MaxLookbackSeconds != int64(fiveYearLookback/time.Second) {
		t.Fatalf("unexpected cdr policy: %+v", cdr)
	}
	if _, ok := body.Policies["audit_logs"]; !ok {
		t.Fatalf("missing audit policy")
	}
	if body.Timezone == "" || body.ServerNow == "" {
		t.Fatalf("query-policies must expose system timezone metadata: %+v", body)
	}
}
