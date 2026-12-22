package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/sjlit/opencc/internal/ivr"
)

// FlowRunStore is the persistence surface used by flow run queries.
type FlowRunStore interface {
	GetRun(ctx context.Context, id string) (*ivr.FlowRun, error)
	ListRuns(ctx context.Context, filter ivr.FlowRunFilter) ([]ivr.FlowRun, error)
	ListRunsPage(ctx context.Context, filter ivr.FlowRunFilter) ([]ivr.FlowRun, int64, error)
	ListSteps(ctx context.Context, runID string) ([]ivr.FlowRunStep, error)
	Stats(ctx context.Context, filter ivr.FlowRunStatFilter) ([]ivr.FlowRunStat, error)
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
	runs, total, err := s.flowRuns.ListRunsPage(r.Context(), ivr.FlowRunFilter{
		Domain: domain,
		CallID: queryString(r, "call_id"),
		FlowID: queryString(r, "flow_id"),
		Status: ivr.RunStatus(queryString(r, "status")),
		Limit:  limit,
		Offset: offset,
	})
	if err != nil {
		s.writeFlowError(w, r, err)
		return
	}
	writePage(w, http.StatusOK, runs, total, limit, offset)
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
		if errors.Is(err, ivr.ErrRunNotFound) {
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
	parseTime := func(name string) (time.Time, bool) {
		raw := strings.TrimSpace(r.URL.Query().Get(name))
		if raw == "" {
			return time.Time{}, true
		}
		parsed, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid "+name, requestID(r.Context()))
			return time.Time{}, false
		}
		return parsed, true
	}
	from, ok := parseTime("from")
	if !ok {
		return
	}
	to, ok := parseTime("to")
	if !ok {
		return
	}
	if !from.IsZero() && !to.IsZero() && from.After(to) {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "from must not be after to", requestID(r.Context()))
		return
	}
	stats, err := s.flowRuns.Stats(r.Context(), ivr.FlowRunStatFilter{
		Domain: domain,
		FlowID: strings.TrimSpace(r.URL.Query().Get("flow_id")),
		Status: ivr.RunStatus(strings.TrimSpace(r.URL.Query().Get("status"))),
		From:   from,
		To:     to,
	})
	if err != nil {
		s.writeFlowError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"stats": stats})
}
