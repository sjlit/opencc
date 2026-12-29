package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	cdrquery "github.com/sjlit/opencc/internal/cdr/query"

	"github.com/sjlit/opencc/internal/config"
)

type fakeCDRStore struct {
	calls           []cdrquery.CDRCall
	total           int64
	detail          *cdrquery.CDRCallDetail
	attempts        []cdrquery.CDRQueueAttempt
	attemptsTotal   int64
	listErr         error
	getErr          error
	lastFilter      cdrquery.CDRCallFilter
	lastQueueFilter cdrquery.CDRQueueAttemptFilter
	lastDomain      string
	lastNode        string
	lastUUID        string
}

func (f *fakeCDRStore) ListCalls(_ context.Context, filter cdrquery.CDRCallFilter) ([]cdrquery.CDRCall, int64, error) {
	f.lastFilter = filter
	if f.listErr != nil {
		return nil, 0, f.listErr
	}
	return f.calls, f.total, nil
}

func (f *fakeCDRStore) GetCall(_ context.Context, domain, node, callUUID string) (*cdrquery.CDRCallDetail, error) {
	f.lastDomain = domain
	f.lastNode = node
	f.lastUUID = callUUID
	if f.getErr != nil {
		return nil, f.getErr
	}
	return f.detail, nil
}

func (f *fakeCDRStore) ListQueueAttempts(
	_ context.Context,
	filter cdrquery.CDRQueueAttemptFilter,
) ([]cdrquery.CDRQueueAttempt, int64, error) {
	f.lastQueueFilter = filter
	if f.listErr != nil {
		return nil, 0, f.listErr
	}
	return f.attempts, f.attemptsTotal, nil
}

func newCDRTestServer(cdr CDRStore) *Server {
	cfg := config.Default()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return New(Deps{Config: cfg, Logger: logger, CDR: cdr})
}

func cdrRequest(method, path string) *http.Request {
	req := httptest.NewRequest(method, path, nil)
	req = authorizeTestRequest(req, testDomainAlt)
	return req
}

func TestCDRListAPI(t *testing.T) {
	created := time.Date(2026, 12, 8, 12, 0, 0, 0, time.Local)
	storeFake := &fakeCDRStore{
		total: 3,
		calls: []cdrquery.CDRCall{{
			Node:               "fs1",
			CallID:             "call-1",
			Domain:             "test.local",
			Direction:          "inbound",
			Caller:             "15626585645",
			Callee:             "9999",
			CallerDeviceNumber: "15625229038",
			State:              "ended",
			StartedAt:          time.Unix(1700000000, 0),
			AnsweredAt:         time.Unix(1700000005, 0),
			HangupAt:           time.Unix(1700000030, 0),
			BillSeconds:        25,
			HangupCause:        "NORMAL_CLEARING",
			CreatedAt:          created,
			UpdatedAt:          created,
		}},
	}
	s := newCDRTestServer(storeFake)

	req := cdrRequest(http.MethodGet,
		"/api/v1/cdr/calls?caller=15626585645&node=fs1&state=ended&limit=10&offset=5&from=2026-12-01T00:00:00Z")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}

	var body struct {
		Items  []cdrCallResponse   `json:"items"`
		Total  int64               `json:"total"`
		Limit  int                 `json:"limit"`
		Offset int                 `json:"offset"`
		Window *timeWindowResponse `json:"window"`
	}
	if err := decodeAPIData(t, rec, &body); err != nil {
		t.Fatal(err)
	}
	if body.Total != 3 || body.Limit != 10 || body.Offset != 5 {
		t.Fatalf("unexpected page: %+v", body)
	}
	if body.Window == nil || body.Window.From == "" || body.Window.To == "" {
		t.Fatalf("missing window metadata: %+v", body)
	}
	if len(body.Items) != 1 || body.Items[0].CallID != "call-1" || body.Items[0].CallerDeviceNumber != "15625229038" {
		t.Fatalf("unexpected items: %+v", body.Items)
	}
	if body.Items[0].BillSeconds != 25 || body.Items[0].HangupAt == "" {
		t.Fatalf("unexpected call fields: %+v", body.Items[0])
	}
	filter := storeFake.lastFilter
	if filter.Domain != "test.local" || filter.Caller != "15626585645" ||
		filter.Node != "fs1" || filter.State != "ended" {
		t.Fatalf("unexpected filter: %+v", filter)
	}
	if filter.From.IsZero() || filter.Limit != 10 || filter.Offset != 5 {
		t.Fatalf("unexpected filter pagination: %+v", filter)
	}
}

func TestCDRQueueAttemptsAPI(t *testing.T) {
	storeFake := &fakeCDRStore{
		attemptsTotal: 1,
		attempts: []cdrquery.CDRQueueAttempt{{
			ID:          "attempt-1",
			Domain:      "test.local",
			Node:        "fs1",
			CallID:      "call-1",
			QueueName:   "support",
			EnqueuedAt:  time.Unix(1700000001, 0),
			DequeuedAt:  time.Unix(1700000011, 0),
			WaitSeconds: 10,
			Result:      "answered",
			Finished:    true,
		}},
	}
	s := newCDRTestServer(storeFake)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, cdrRequest(http.MethodGet,
		"/api/v1/cdr/queue-attempts?queue_name=support&result=answered&limit=10"))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Items []cdrQueueAttemptResponse `json:"items"`
		Total int64                     `json:"total"`
	}
	if err := decodeAPIData(t, rec, &body); err != nil {
		t.Fatal(err)
	}
	if body.Total != 1 || len(body.Items) != 1 || body.Items[0].WaitSeconds != 10 {
		t.Fatalf("unexpected body: %+v", body)
	}
	if storeFake.lastQueueFilter.Domain != "test.local" ||
		storeFake.lastQueueFilter.QueueName != "support" ||
		storeFake.lastQueueFilter.Result != "answered" {
		t.Fatalf("unexpected filter: %+v", storeFake.lastQueueFilter)
	}
}

func TestCDRListAPIRejectsInvalidInput(t *testing.T) {
	s := newCDRTestServer(&fakeCDRStore{})
	cases := []string{
		"/api/v1/cdr/calls?limit=0",
		"/api/v1/cdr/calls?offset=-1",
		"/api/v1/cdr/calls?from=not-a-time",
		"/api/v1/cdr/calls?from=2026-12-02T00:00:00Z&to=2026-12-01T00:00:00Z",
		"/api/v1/cdr/calls?from=2026-11-01T00:00:00Z&to=2026-12-22T00:00:00Z",
		"/api/v1/cdr/calls?from=2020-01-01T00:00:00Z&to=2020-01-02T00:00:00Z",
	}
	for _, path := range cases {
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, cdrRequest(http.MethodGet, path))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d body = %s", path, rec.Code, rec.Body.String())
		}
	}
}

func TestCDRDetailAPI(t *testing.T) {
	created := time.Now()
	storeFake := &fakeCDRStore{detail: &cdrquery.CDRCallDetail{
		Call: cdrquery.CDRCall{
			Node:      "fs1",
			CallID:    "call-1",
			Domain:    "test.local",
			State:     "ended",
			StartedAt: time.Unix(1700000000, 0),
			CreatedAt: created,
			UpdatedAt: created,
		},
		Legs: []cdrquery.CDRLeg{{
			Node:           "fs1",
			LegID:          "leg-1",
			DeviceNumber:   "1001",
			LegRole:        "agent",
			QueueAttemptID: "attempt-1",
			RecordingID:    "rec-1",
			State:          "ended",
			CreatedAt:      created,
			UpdatedAt:      created,
		}},
		QueueAttempts: []cdrquery.CDRQueueAttempt{{
			ID:          "attempt-1",
			Domain:      "test.local",
			Node:        "fs1",
			CallID:      "call-1",
			QueueName:   "support",
			EnqueuedAt:  time.Unix(1700000001, 0),
			DequeuedAt:  time.Unix(1700000011, 0),
			WaitSeconds: 10,
			Result:      "answered",
			Finished:    true,
			CreatedAt:   created,
			UpdatedAt:   created,
		}},
		Flows: []cdrquery.CDRFlow{{
			Node:        "fs1",
			RunID:       "run-1",
			FlowID:      "support",
			FlowVersion: 2,
			FlowNodeID:  "start",
			Title:       "start",
			Runnable:    "start",
			Arguments:   `{"seconds":5}`,
			Result:      "success",
		}},
	}}
	s := newCDRTestServer(storeFake)

	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, cdrRequest(http.MethodGet,
		"/api/v1/cdr/calls/call-1?node=fs1"))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Call struct {
			CallID string `json:"call_id"`
		} `json:"call"`
		Legs          []cdrLegResponse          `json:"legs"`
		QueueAttempts []cdrQueueAttemptResponse `json:"queue_attempts"`
		Flows         []cdrFlowResponse         `json:"flows"`
	}
	if err := decodeAPIData(t, rec, &body); err != nil {
		t.Fatal(err)
	}
	if body.Call.CallID != "call-1" || len(body.Legs) != 1 ||
		len(body.QueueAttempts) != 1 || len(body.Flows) != 1 {
		t.Fatalf("unexpected detail: %+v", body)
	}
	if body.Flows[0].RunID != "run-1" || body.Flows[0].FlowID != "support" || body.Flows[0].FlowVersion != 2 {
		t.Fatalf("unexpected flow metadata: %+v", body.Flows[0])
	}
	if body.QueueAttempts[0].Result != "answered" || body.QueueAttempts[0].WaitSeconds != 10 {
		t.Fatalf("unexpected queue attempt: %+v", body.QueueAttempts[0])
	}
	if body.Legs[0].RecordingID != "rec-1" || body.Legs[0].LegRole != "agent" {
		t.Fatalf("unexpected leg: %+v", body.Legs[0])
	}
	if storeFake.lastNode != "fs1" || storeFake.lastUUID != "call-1" {
		t.Fatalf("unexpected lookup: %+v", storeFake)
	}
	arguments, ok := body.Flows[0].Arguments.(map[string]any)
	if !ok || arguments["seconds"] != float64(5) {
		t.Fatalf("arguments not decoded as JSON: %#v", body.Flows[0].Arguments)
	}
}

func TestCDRDetailAPIErrors(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{"not found", cdrquery.ErrCDRNotFound, http.StatusNotFound, "CDR_NOT_FOUND"},
		{"ambiguous", cdrquery.ErrCDRAmbiguous, http.StatusConflict, "CDR_AMBIGUOUS"},
		{"timeout", context.DeadlineExceeded, http.StatusGatewayTimeout, "CDR_STORE_TIMEOUT"},
		{"store", errors.New("db down"), http.StatusInternalServerError, "CDR_STORE_ERROR"},
	}
	for _, tc := range cases {
		s := newCDRTestServer(&fakeCDRStore{getErr: tc.err})
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, cdrRequest(http.MethodGet,
			"/api/v1/cdr/calls/call-1"))
		if rec.Code != tc.status {
			t.Errorf("%s: status = %d body = %s", tc.name, rec.Code, rec.Body.String())
		}
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if body["code"] != tc.code {
			t.Errorf("%s: code = %v, want %s", tc.name, body["code"], tc.code)
		}
	}
}

func TestCDRAPIUnavailableAndInvalidUUID(t *testing.T) {
	s := newCDRTestServer(nil)

	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, cdrRequest(http.MethodGet,
		"/api/v1/cdr/calls"))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d", rec.Code)
	}

	s = newCDRTestServer(&fakeCDRStore{})
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, cdrRequest(http.MethodGet,
		"/api/v1/cdr/calls/not%20a%20uuid"))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
}

func timePtrT(t time.Time) *time.Time { return &t }
