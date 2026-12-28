package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	flowmodel "github.com/sjlit/opencc/internal/flow"
)

// FlowRunStore is the persistence surface used by flow run queries.
type FlowRunStore interface {
	GetRun(ctx context.Context, id string) (*flowmodel.FlowRun, error)
	ListRuns(ctx context.Context, filter flowmodel.FlowRunFilter) ([]flowmodel.FlowRun, error)
	ListRunsPage(ctx context.Context, filter flowmodel.FlowRunFilter) ([]flowmodel.FlowRun, int64, error)
	ListSteps(ctx context.Context, runID string) ([]flowmodel.FlowRunStep, error)
	Stats(ctx context.Context, filter flowmodel.FlowRunStatFilter) ([]flowmodel.FlowRunStat, error)
}

func (s *Server) handleFlowRuns(w http.ResponseWriter, r *http.Request) {
	if s.flowRuns == nil {
		writeFlowUnavailable(w, r)
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	limit, offset, err := parsePageQuery(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	window, ok := s.parseTimeWindow(w, r, policyFlowRuns, time.Now())
	if !ok {
		return
	}
	runs, total, err := s.flowRuns.ListRunsPage(r.Context(), flowmodel.FlowRunFilter{
		Domain: domain,
		CallID: queryString(r, "call_id"),
		FlowID: queryString(r, "flow_id"),
		Status: flowmodel.RunStatus(queryString(r, "status")),
		From:   window.From,
		To:     window.To,
		Limit:  limit,
		Offset: offset,
	})
	if err != nil {
		s.writeFlowError(w, r, err)
		return
	}
	writeTimeWindowPage(w, http.StatusOK, runs, total, limit, offset, window)
}

func (s *Server) handleFlowRun(w http.ResponseWriter, r *http.Request) {
	if s.flowRuns == nil {
		writeFlowUnavailable(w, r)
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	runID := strings.TrimSpace(r.PathValue("run_id"))
	if runID == "" {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid run_id", requestID(r.Context()))
		return
	}
	run, err := s.flowRuns.GetRun(r.Context(), runID)
	if err != nil {
		if errors.Is(err, flowmodel.ErrRunNotFound) {
			writeError(w, http.StatusNotFound, "FLOW_RUN_NOT_FOUND", "flow run not found", requestID(r.Context()))
			return
		}
		s.writeFlowError(w, r, err)
		return
	}
	if run.Domain != domain {
		writeError(w, http.StatusNotFound, "FLOW_RUN_NOT_FOUND", "flow run not found", requestID(r.Context()))
		return
	}
	steps, err := s.flowRuns.ListSteps(r.Context(), runID)
	if err != nil {
		s.writeFlowError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"run": run, "steps": steps})
}

func (s *Server) handleFlowRunStats(w http.ResponseWriter, r *http.Request) {
	if s.flowRuns == nil {
		writeFlowUnavailable(w, r)
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	window, ok := s.parseTimeWindow(w, r, policyFlowRuns, time.Now())
	if !ok {
		return
	}
	stats, err := s.flowRuns.Stats(r.Context(), flowmodel.FlowRunStatFilter{
		Domain: domain,
		FlowID: strings.TrimSpace(r.URL.Query().Get("flow_id")),
		Status: flowmodel.RunStatus(strings.TrimSpace(r.URL.Query().Get("status"))),
		From:   window.From,
		To:     window.To,
	})
	if err != nil {
		s.writeFlowError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"stats":  stats,
		"window": window.Response(),
	})
}
