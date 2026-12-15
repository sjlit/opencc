package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/sjlit/opencc/internal/ivr"
)

// FlowRunStore is the persistence surface used by flow run queries.
type FlowRunStore interface {
	GetRun(ctx context.Context, id string) (*ivr.FlowRun, error)
	ListRuns(ctx context.Context, filter ivr.FlowRunFilter) ([]ivr.FlowRun, error)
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
	limit := 100
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 || parsed > 500 {
			writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid limit", requestID(r.Context()))
			return
		}
		limit = parsed
	}
	runs, err := s.flowRuns.ListRuns(r.Context(), ivr.FlowRunFilter{
		Domain: domain,
		CallID: strings.TrimSpace(r.URL.Query().Get("call_id")),
		FlowID: strings.TrimSpace(r.URL.Query().Get("flow_id")),
		Status: ivr.RunStatus(strings.TrimSpace(r.URL.Query().Get("status"))),
		Limit:  limit,
	})
	if err != nil {
		s.writeFlowError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": runs})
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
