package httpapi

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/sjlit/opencc/internal/timebase"
)

// timeWindowPolicy describes the server-enforced time range for a high-volume
// record query. The frontend fetches these values so its picker matches the
// server, but the server always validates the final request itself.
type timeWindowPolicy struct {
	DefaultPreset string
	DefaultSpan   time.Duration
	MaxSpan       time.Duration
	MaxLookback   time.Duration
	Presets       []string
}

type timeWindowPolicyResponse struct {
	DefaultPreset      string   `json:"default_preset"`
	DefaultSpanSeconds int64    `json:"default_span_seconds"`
	MaxSpanSeconds     int64    `json:"max_span_seconds"`
	MaxLookbackSeconds int64    `json:"max_lookback_seconds"`
	Presets            []string `json:"presets"`
}

// fiveYearLookback covers five calendar years plus the 35-day retention grace
// used by ClickHouse partition retention. Interactive detail queries still cap
// a single window; they can page backwards across the full retained history.
const fiveYearLookback = (5*366 + 35) * 24 * time.Hour

var (
	policyCDRCalls = timeWindowPolicy{
		DefaultPreset: "last24h",
		DefaultSpan:   24 * time.Hour,
		MaxSpan:       31 * 24 * time.Hour,
		MaxLookback:   fiveYearLookback,
		Presets:       []string{"today", "last24h", "last7d", "last30d"},
	}
	policyCDRQueueAttempts = timeWindowPolicy{
		DefaultPreset: "last24h",
		DefaultSpan:   24 * time.Hour,
		MaxSpan:       31 * 24 * time.Hour,
		MaxLookback:   fiveYearLookback,
		Presets:       []string{"today", "last24h", "last7d", "last30d"},
	}
	policyAuditLogs = timeWindowPolicy{
		DefaultPreset: "last7d",
		DefaultSpan:   7 * 24 * time.Hour,
		MaxSpan:       30 * 24 * time.Hour,
		MaxLookback:   90 * 24 * time.Hour,
		Presets:       []string{"last24h", "last7d", "last30d"},
	}
	policyFlowRuns = timeWindowPolicy{
		DefaultPreset: "last7d",
		DefaultSpan:   7 * 24 * time.Hour,
		MaxSpan:       30 * 24 * time.Hour,
		// Keep lookback strictly larger than MaxSpan so the "last30d"
		// shortcut remains valid across clock skew and second truncation.
		MaxLookback: 31 * 24 * time.Hour,
		Presets:     []string{"last24h", "last7d", "last30d"},
	}
	policyReports = timeWindowPolicy{
		DefaultPreset: "today",
		DefaultSpan:   24 * time.Hour,
		MaxSpan:       fiveYearLookback,
		Presets:       []string{"today", "yesterday", "last7d", "last30d"},
	}
	policyReportTimeline = timeWindowPolicy{
		DefaultPreset: "last7d",
		DefaultSpan:   7 * 24 * time.Hour,
		MaxSpan:       7 * 24 * time.Hour,
		Presets:       []string{"last24h", "last7d"},
	}
)

var queryPolicies = map[string]timeWindowPolicy{
	"cdr_calls":          policyCDRCalls,
	"cdr_queue_attempts": policyCDRQueueAttempts,
	"audit_logs":         policyAuditLogs,
	"flow_runs":          policyFlowRuns,
	"reports":            policyReports,
	"report_timeline":    policyReportTimeline,
}

type timeWindow struct {
	From time.Time
	To   time.Time
}

type timeWindowResponse struct {
	From string `json:"from"`
	To   string `json:"to"`
}

func (w timeWindow) Response() timeWindowResponse {
	return timeWindowResponse{
		From: timebase.Format(w.From),
		To:   timebase.Format(w.To),
	}
}

type timeWindowError struct {
	Code    string
	Message string
}

func (e *timeWindowError) Error() string { return e.Message }

func newTimeWindowError(code, format string, args ...any) *timeWindowError {
	return &timeWindowError{Code: code, Message: fmt.Sprintf(format, args...)}
}

// parseTimeParam accepts RFC3339 timestamps or unix seconds. Empty input
// returns the zero time.
func parseTimeParam(raw string) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, nil
	}
	if value, err := strconv.ParseInt(raw, 10, 64); err == nil {
		if value < 0 {
			return time.Time{}, fmt.Errorf("unix time must not be negative")
		}
		return timebase.In(time.Unix(value, 0)), nil
	}
	parsed, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, fmt.Errorf("must be RFC3339 or unix seconds")
	}
	return timebase.In(parsed), nil
}

// parseTimeWindow resolves optional from/to parameters against a policy.
// Ranges are half-open: [From, To). Missing bounds default to the policy's
// window ending at now, future bounds are clamped to now, and the effective
// window is returned so the caller can echo it in the response.
func parseTimeWindow(r *http.Request, policy timeWindowPolicy, now time.Time) (timeWindow, *timeWindowError) {
	now = timebase.In(now)
	rawFrom := strings.TrimSpace(r.URL.Query().Get("from"))
	rawTo := strings.TrimSpace(r.URL.Query().Get("to"))

	from, err := parseTimeParam(rawFrom)
	if err != nil {
		return timeWindow{}, newTimeWindowError("INVALID_TIME_RANGE", "from: %s", err.Error())
	}
	to, err := parseTimeParam(rawTo)
	if err != nil {
		return timeWindow{}, newTimeWindowError("INVALID_TIME_RANGE", "to: %s", err.Error())
	}
	if from.IsZero() && to.IsZero() {
		to = now
		from = defaultWindowStart(policy, to)
	} else {
		if to.IsZero() {
			to = now
		}
		if from.IsZero() {
			from = defaultWindowStart(policy, to)
		}
	}
	if to.After(now) {
		to = now
	}
	if !from.Before(to) {
		return timeWindow{}, newTimeWindowError("INVALID_TIME_RANGE", "from must be before to")
	}
	if policy.MaxSpan > 0 && to.Sub(from) > policy.MaxSpan {
		return timeWindow{}, newTimeWindowError(
			"TIME_RANGE_TOO_LARGE",
			"time range exceeds the maximum allowed window of %d seconds",
			int64(policy.MaxSpan/time.Second),
		)
	}
	if policy.MaxLookback > 0 && from.Before(now.Add(-policy.MaxLookback)) {
		return timeWindow{}, newTimeWindowError(
			"TIME_RANGE_OUT_OF_BOUNDS",
			"from is earlier than the maximum lookback of %d seconds",
			int64(policy.MaxLookback/time.Second),
		)
	}
	return timeWindow{From: from, To: to}, nil
}

func defaultWindowStart(policy timeWindowPolicy, end time.Time) time.Time {
	end = timebase.In(end)
	if policy.DefaultPreset == "today" {
		return timebase.StartOfDay(end)
	}
	return end.Add(-policy.DefaultSpan)
}

func (s *Server) parseTimeWindow(
	w http.ResponseWriter,
	r *http.Request,
	policy timeWindowPolicy,
	now time.Time,
) (timeWindow, bool) {
	window, err := parseTimeWindow(r, policy, now)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Code, err.Message, requestID(r.Context()))
		return timeWindow{}, false
	}
	return window, true
}

func writeTimeWindowPage(
	w http.ResponseWriter,
	status int,
	items any,
	total int64,
	limit, offset int,
	window timeWindow,
) {
	writeJSON(w, status, map[string]any{
		"items":  items,
		"total":  total,
		"limit":  limit,
		"offset": offset,
		"window": window.Response(),
	})
}

func (s *Server) handleQueryPolicies(w http.ResponseWriter, r *http.Request) {
	policies := make(map[string]timeWindowPolicyResponse, len(queryPolicies))
	for key, policy := range queryPolicies {
		policies[key] = timeWindowPolicyResponse{
			DefaultPreset:      policy.DefaultPreset,
			DefaultSpanSeconds: int64(policy.DefaultSpan / time.Second),
			MaxSpanSeconds:     int64(policy.MaxSpan / time.Second),
			MaxLookbackSeconds: int64(policy.MaxLookback / time.Second),
			Presets:            append([]string(nil), policy.Presets...),
		}
	}
	info := timebase.Info()
	writeJSON(w, http.StatusOK, map[string]any{
		"policies":           policies,
		"timezone":           info.Name,
		"utc_offset_seconds": info.OffsetSeconds,
		"server_now":         info.Now,
	})
}
