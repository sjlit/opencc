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
	"github.com/sjlit/opencc/internal/ivr"
)

type fakeFlowRunStore struct {
	runs       []ivr.FlowRun
	steps      map[string][]ivr.FlowRunStep
	lastFilter ivr.FlowRunFilter
}

func (f *fakeFlowRunStore) GetRun(_ context.Context, id string) (*ivr.FlowRun, error) {
	for i := range f.runs {
		if f.runs[i].ID == id {
			run := f.runs[i]
			return &run, nil
		}
	}
	return nil, ivr.ErrRunNotFound
}

func (f *fakeFlowRunStore) ListRuns(_ context.Context, filter ivr.FlowRunFilter) ([]ivr.FlowRun, error) {
	f.lastFilter = filter
	result := make([]ivr.FlowRun, 0)
	for _, run := range f.runs {
		if filter.Domain != "" && run.Domain != filter.Domain {
			continue
		}
		if filter.CallID != "" && run.CallID != filter.CallID {
			continue
		}
		if filter.FlowID != "" && run.FlowID != filter.FlowID {
			continue
		}
		if filter.Status != "" && run.Status != filter.Status {
			continue
		}
		if !filter.From.IsZero() && run.StartedAt.Before(filter.From) {
			continue
		}
		if !filter.To.IsZero() && !run.StartedAt.Before(filter.To) {
			continue
		}
		result = append(result, run)
	}
	return result, nil
}

func (f *fakeFlowRunStore) ListSteps(_ context.Context, runID string) ([]ivr.FlowRunStep, error) {
	return f.steps[runID], nil
}

func (f *fakeFlowRunStore) Stats(_ context.Context, filter ivr.FlowRunStatFilter) ([]ivr.FlowRunStat, error) {
	return []ivr.FlowRunStat{{FlowID: filter.FlowID, FlowVersion: 1, Status: ivr.RunCompleted, Count: 2}}, nil
}

func newFlowRunTestServer(store FlowRunStore) *Server {
	cfg := config.Default()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return New(Deps{Config: cfg, Logger: logger, FlowRuns: store})
}

func flowRunRequest(t *testing.T, s *Server, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	req = authorizeTestRequest(req, testDomain)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return rec
}

func TestFlowRunAPIQueriesAndDomainIsolation(t *testing.T) {
	started := time.Now().Add(-time.Hour)
	store := &fakeFlowRunStore{
		runs: []ivr.FlowRun{
			{ID: "run-a", Domain: testDomain, CallID: "call-a", FlowID: "support", Status: ivr.RunCompleted, StartedAt: started},
			{ID: "run-b", Domain: testDomain, CallID: "call-b", FlowID: "other", Status: ivr.RunHandedOff, StartedAt: started},
			{ID: "run-c", Domain: testDomainAlt, CallID: "call-c", FlowID: "support", Status: ivr.RunCompleted, StartedAt: started},
		},
		steps: map[string][]ivr.FlowRunStep{
			"run-a": {{RunID: "run-a", Seq: 1, NodeID: "menu", Runnable: "input", Result: "1"}},
		},
	}
	s := newFlowRunTestServer(store)

	rec := flowRunRequest(t, s, http.MethodGet, "/api/v1/flow-runs?flow_id=support&status=completed")
	if rec.Code != http.StatusOK {
		t.Fatalf("list status %d: %s", rec.Code, rec.Body.String())
	}
	var listed struct {
		Runs   []ivr.FlowRun       `json:"items"`
		Window *timeWindowResponse `json:"window"`
	}
	if err := decodeAPIData(t, rec, &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Runs) != 1 || listed.Runs[0].ID != "run-a" {
		t.Fatalf("runs = %+v", listed.Runs)
	}
	if listed.Window == nil || listed.Window.From == "" || listed.Window.To == "" {
		t.Fatalf("missing window metadata: %+v", listed)
	}
	if store.lastFilter.From.IsZero() || store.lastFilter.To.IsZero() ||
		!store.lastFilter.From.Before(store.lastFilter.To) {
		t.Fatalf("time window not forwarded to store: %+v", store.lastFilter)
	}

	rec = flowRunRequest(t, s, http.MethodGet, "/api/v1/flow-runs/run-a")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"node_id":"menu"`) {
		t.Fatalf("get status %d: %s", rec.Code, rec.Body.String())
	}

	rec = flowRunRequest(t, s, http.MethodGet, "/api/v1/flow-runs/run-c")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("cross-domain get status %d: %s", rec.Code, rec.Body.String())
	}
	rec = flowRunRequest(t, s, http.MethodGet, "/api/v1/flow-runs/missing")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing get status %d: %s", rec.Code, rec.Body.String())
	}
	rec = flowRunRequest(t, s, http.MethodGet, "/api/v1/flow-runs?limit=0")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad limit status %d: %s", rec.Code, rec.Body.String())
	}
	rec = flowRunRequest(t, s, http.MethodGet, "/api/v1/flow-runs/stats?flow_id=support")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"stats"`) {
		t.Fatalf("stats status %d: %s", rec.Code, rec.Body.String())
	}
	rec = flowRunRequest(t, s, http.MethodGet, "/api/v1/flow-runs/stats?from=bad")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad from status %d: %s", rec.Code, rec.Body.String())
	}
}

func (f *fakeFlowRunStore) ListRunsPage(_ context.Context, filter ivr.FlowRunFilter) ([]ivr.FlowRun, int64, error) {
	runs, err := f.ListRuns(context.Background(), filter)
	if err != nil {
		return nil, 0, err
	}
	items, total := fakePage(runs, filter.Limit, filter.Offset)
	return items, total, nil
}
