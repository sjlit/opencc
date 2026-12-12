package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/sjlit/opencc/internal/acd"
	"github.com/sjlit/opencc/internal/ivr"
	"github.com/sjlit/opencc/internal/store"
)

var flowIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

type flowBody struct {
	FlowID   string        `json:"flow_id"`
	Name     string        `json:"name"`
	Start    string        `json:"start"`
	Fallback string        `json:"fallback"`
	Nodes    []ivr.NodeDef `json:"nodes"`
}

type flowEnabledBody struct {
	Enabled *bool `json:"enabled"`
}

type flowResponse struct {
	Domain     string      `json:"domain"`
	FlowID     string      `json:"flow_id"`
	Name       string      `json:"name"`
	Version    int         `json:"version"`
	Enabled    bool        `json:"enabled"`
	Definition ivr.FlowDef `json:"definition"`
	Warnings   []ivr.Issue `json:"warnings,omitempty"`
	CreatedAt  time.Time   `json:"created_at"`
	UpdatedAt  time.Time   `json:"updated_at"`
}

type flowSummaryResponse struct {
	FlowID        string    `json:"flow_id"`
	Name          string    `json:"name"`
	LatestVersion int       `json:"latest_version"`
	ActiveVersion int       `json:"active_version"`
	LatestEnabled bool      `json:"latest_enabled"`
	UpdatedAt     time.Time `json:"updated_at"`
}

type flowVersionResponse struct {
	Domain    string    `json:"domain"`
	FlowID    string    `json:"flow_id"`
	Name      string    `json:"name"`
	Version   int       `json:"version"`
	Enabled   bool      `json:"enabled"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (s *Server) handleFlows(w http.ResponseWriter, r *http.Request) {
	if s.flows == nil {
		writeFlowUnavailable(w, r)
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	flows, err := s.flows.ListFlows(r.Context(), domain)
	if err != nil {
		s.writeFlowError(w, r, err)
		return
	}
	result := make([]flowSummaryResponse, 0, len(flows))
	for _, item := range flows {
		result = append(result, flowSummaryResponse{
			FlowID:        item.FlowID,
			Name:          item.Name,
			LatestVersion: item.LatestVersion,
			ActiveVersion: item.ActiveVersion,
			LatestEnabled: item.LatestEnabled,
			UpdatedAt:     item.UpdatedAt,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"flows": result})
}

func (s *Server) handleFlow(w http.ResponseWriter, r *http.Request) {
	if s.flows == nil {
		writeFlowUnavailable(w, r)
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	flowID := r.PathValue("flow_id")
	if !flowIDPattern.MatchString(flowID) {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid flow_id", requestID(r.Context()))
		return
	}
	version, ok := flowVersionQuery(w, r)
	if !ok {
		return
	}
	item, err := s.flows.LoadFlowVersion(r.Context(), domain, flowID, version)
	if err != nil {
		s.writeFlowError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, flowResponseFrom(*item))
}

type queueRef struct {
	nodeID string
	name   string
}

// queueRefs lists the queue nodes whose queue can be checked. A missing or
// malformed name is already a compile error; a templated name is only known
// while the flow runs.
func queueRefs(def *ivr.FlowDef) []queueRef {
	var refs []queueRef
	for _, node := range def.Nodes {
		if node.Runnable != "queue" || len(node.Arguments) == 0 {
			continue
		}
		var args struct {
			QueueName string `json:"queue_name"`
		}
		if json.Unmarshal(node.Arguments, &args) != nil {
			continue
		}
		name := strings.TrimSpace(args.QueueName)
		// A templated or malformed name is a compile error or only known at
		// runtime; it cannot be looked up here.
		if name == "" || strings.Contains(name, "${") || !acd.ValidQueueName(name) {
			continue
		}
		refs = append(refs, queueRef{nodeID: node.ID, name: name})
	}
	return refs
}

// compileFlow compiles a definition, then adds the findings that need the
// store: every queue a flow names must exist in its domain.
func (s *Server) compileFlow(ctx context.Context, domain string, def *ivr.FlowDef) (ivr.LintResult, error) {
	_, lint := ivr.Compile(def)
	if s.queues == nil {
		return lint, nil
	}
	for _, ref := range queueRefs(def) {
		if _, err := s.queues.LoadQueue(ctx, domain, ref.name); err != nil {
			if errors.Is(err, acd.ErrQueueNotFound) {
				lint.Errors = append(lint.Errors, ivr.Issue{
					NodeID:  ref.nodeID,
					Code:    "QUEUE_NOT_FOUND",
					Message: fmt.Sprintf("queue %q not found", ref.name),
				})
				continue
			}
			return lint, err
		}
	}
	return lint, nil
}

func (s *Server) handleFlowCreate(w http.ResponseWriter, r *http.Request) {
	if s.flows == nil || s.flowCache == nil {
		writeFlowUnavailable(w, r)
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	var body flowBody
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	flowID := strings.TrimSpace(body.FlowID)
	if flowID == "" {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "flow_id is required", requestID(r.Context()))
		return
	}
	flow, lint, err := s.flowFromBody(r.Context(), domain, flowID, body, true)
	if err != nil {
		s.writeFlowError(w, r, err)
		return
	}
	item, err := s.flows.CreateFlow(r.Context(), domain, flow)
	if err != nil {
		s.writeFlowError(w, r, err)
		return
	}
	s.flowCache.InvalidateFlow(domain, flowID)
	writeJSON(w, http.StatusCreated, flowResponseWithWarnings(*item, lint.Warnings))
}

func (s *Server) handleFlowVersions(w http.ResponseWriter, r *http.Request) {
	if s.flows == nil {
		writeFlowUnavailable(w, r)
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	flowID := r.PathValue("flow_id")
	if !flowIDPattern.MatchString(flowID) {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid flow_id", requestID(r.Context()))
		return
	}
	items, err := s.flows.ListFlowVersions(r.Context(), domain, flowID)
	if err != nil {
		s.writeFlowError(w, r, err)
		return
	}
	result := make([]flowVersionResponse, 0, len(items))
	for _, item := range items {
		result = append(result, flowVersionResponse{
			Domain:    item.Domain,
			FlowID:    item.FlowID,
			Name:      item.Name,
			Version:   item.Version,
			Enabled:   item.Enabled,
			CreatedAt: item.CreatedAt,
			UpdatedAt: item.UpdatedAt,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"flow_id": flowID, "versions": result})
}

func (s *Server) handleFlowVersion(w http.ResponseWriter, r *http.Request) {
	if s.flows == nil {
		writeFlowUnavailable(w, r)
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	flowID := r.PathValue("flow_id")
	if !flowIDPattern.MatchString(flowID) {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid flow_id", requestID(r.Context()))
		return
	}
	version, ok := flowVersionPath(w, r)
	if !ok {
		return
	}
	item, err := s.flows.LoadFlowVersion(r.Context(), domain, flowID, version)
	if err != nil {
		s.writeFlowError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, flowResponseFrom(*item))
}

func (s *Server) handleFlowVersionCreate(w http.ResponseWriter, r *http.Request) {
	if s.flows == nil || s.flowCache == nil {
		writeFlowUnavailable(w, r)
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	flowID := r.PathValue("flow_id")
	if !flowIDPattern.MatchString(flowID) {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid flow_id", requestID(r.Context()))
		return
	}
	var body flowBody
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	if body.FlowID != "" && strings.TrimSpace(body.FlowID) != flowID {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "flow_id does not match path", requestID(r.Context()))
		return
	}
	flow, lint, err := s.flowFromBody(r.Context(), domain, flowID, body, false)
	if err != nil {
		s.writeFlowError(w, r, err)
		return
	}
	item, err := s.flows.CreateFlowVersion(r.Context(), domain, flowID, flow)
	if err != nil {
		s.writeFlowError(w, r, err)
		return
	}
	s.flowCache.InvalidateFlow(domain, flowID)
	writeJSON(w, http.StatusCreated, flowResponseWithWarnings(*item, lint.Warnings))
}

func (s *Server) handleFlowVersionEnabled(w http.ResponseWriter, r *http.Request) {
	if s.flows == nil || s.flowCache == nil {
		writeFlowUnavailable(w, r)
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	flowID := r.PathValue("flow_id")
	if !flowIDPattern.MatchString(flowID) {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid flow_id", requestID(r.Context()))
		return
	}
	version, ok := flowVersionPath(w, r)
	if !ok {
		return
	}
	var body flowEnabledBody
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	if body.Enabled == nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "enabled is required", requestID(r.Context()))
		return
	}
	if err := s.flows.SetFlowVersionEnabled(r.Context(), domain, flowID, version, *body.Enabled); err != nil {
		s.writeFlowError(w, r, err)
		return
	}
	s.flowCache.InvalidateFlow(domain, flowID)
	item, err := s.flows.LoadFlowVersion(r.Context(), domain, flowID, version)
	if err != nil {
		s.writeFlowError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, flowResponseFrom(*item))
}

func (s *Server) handleFlowVersionDelete(w http.ResponseWriter, r *http.Request) {
	if s.flows == nil || s.flowCache == nil {
		writeFlowUnavailable(w, r)
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	flowID := r.PathValue("flow_id")
	if !flowIDPattern.MatchString(flowID) {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid flow_id", requestID(r.Context()))
		return
	}
	version, ok := flowVersionPath(w, r)
	if !ok {
		return
	}
	if err := s.flows.SetFlowVersionEnabled(r.Context(), domain, flowID, version, false); err != nil {
		s.writeFlowError(w, r, err)
		return
	}
	s.flowCache.InvalidateFlow(domain, flowID)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleFlowReload(w http.ResponseWriter, r *http.Request) {
	if s.flows == nil || s.flowCache == nil {
		writeFlowUnavailable(w, r)
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	flowID := r.PathValue("flow_id")
	if !flowIDPattern.MatchString(flowID) {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid flow_id", requestID(r.Context()))
		return
	}
	if _, err := s.flows.LoadFlowVersion(r.Context(), domain, flowID, 0); err != nil {
		s.writeFlowError(w, r, err)
		return
	}
	s.flowCache.InvalidateFlow(domain, flowID)
	writeJSON(w, http.StatusOK, map[string]any{"result": "reloaded", "flow_id": flowID})
}

type flowValidateResponse struct {
	FlowID   string      `json:"flow_id"`
	Valid    bool        `json:"valid"`
	Errors   []ivr.Issue `json:"errors"`
	Warnings []ivr.Issue `json:"warnings"`
}

// handleFlowValidate is a dry-run for a new version. With a JSON body it
// validates the submitted definition; without a body it audits the stored
// version (?version=N or the latest enabled version).
func (s *Server) handleFlowValidate(w http.ResponseWriter, r *http.Request) {
	if s.flows == nil {
		writeFlowUnavailable(w, r)
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	flowID := r.PathValue("flow_id")
	if !flowIDPattern.MatchString(flowID) {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid flow_id", requestID(r.Context()))
		return
	}
	var def ivr.FlowDef
	if r.ContentLength == 0 {
		version, ok := flowVersionQuery(w, r)
		if !ok {
			return
		}
		item, err := s.flows.LoadFlowVersion(r.Context(), domain, flowID, version)
		if err != nil {
			s.writeFlowError(w, r, err)
			return
		}
		def = item.Definition
	} else {
		var body flowBody
		if err := decodeJSONBody(w, r, &body); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
			return
		}
		if body.FlowID != "" && strings.TrimSpace(body.FlowID) != flowID {
			writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "flow_id does not match path", requestID(r.Context()))
			return
		}
		def = ivr.FlowDef{
			ID:       flowID,
			Domain:   domain,
			Name:     strings.TrimSpace(body.Name),
			Start:    strings.TrimSpace(body.Start),
			Fallback: strings.TrimSpace(body.Fallback),
			Nodes:    body.Nodes,
		}
	}
	result, err := s.compileFlow(r.Context(), domain, &def)
	if err != nil {
		s.writeFlowError(w, r, err)
		return
	}
	if len(def.Name) > 128 {
		result.Errors = append(result.Errors, ivr.Issue{Code: "NAME_TOO_LONG", Message: "name is too long"})
	}
	if result.Errors == nil {
		result.Errors = []ivr.Issue{}
	}
	if result.Warnings == nil {
		result.Warnings = []ivr.Issue{}
	}
	writeJSON(w, http.StatusOK, flowValidateResponse{
		FlowID:   flowID,
		Valid:    result.Valid(),
		Errors:   result.Errors,
		Warnings: result.Warnings,
	})
}

func flowVersionQuery(w http.ResponseWriter, r *http.Request) (int, bool) {
	raw := strings.TrimSpace(r.URL.Query().Get("version"))
	if raw == "" {
		return 0, true
	}
	version, err := strconv.Atoi(raw)
	if err != nil || version <= 0 {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid version", requestID(r.Context()))
		return 0, false
	}
	return version, true
}

func flowVersionPath(w http.ResponseWriter, r *http.Request) (int, bool) {
	version, err := strconv.Atoi(strings.TrimSpace(r.PathValue("version")))
	if err != nil || version <= 0 {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid version", requestID(r.Context()))
		return 0, false
	}
	return version, true
}

func (s *Server) flowFromBody(ctx context.Context, domain, flowID string, body flowBody, requireName bool) (ivr.FlowDef, ivr.LintResult, error) {
	if !flowIDPattern.MatchString(flowID) {
		return ivr.FlowDef{}, ivr.LintResult{}, fmt.Errorf("%w: invalid flow_id", store.ErrFlowInvalid)
	}
	name := strings.TrimSpace(body.Name)
	if requireName && name == "" {
		return ivr.FlowDef{}, ivr.LintResult{}, fmt.Errorf("%w: name is required", store.ErrFlowInvalid)
	}
	if len(name) > 128 {
		return ivr.FlowDef{}, ivr.LintResult{}, fmt.Errorf("%w: name is too long", store.ErrFlowInvalid)
	}
	if len(body.Nodes) == 0 {
		return ivr.FlowDef{}, ivr.LintResult{}, fmt.Errorf("%w: nodes are required", store.ErrFlowInvalid)
	}
	if len(body.Nodes) > ivr.MaxFlowNodes {
		return ivr.FlowDef{}, ivr.LintResult{}, fmt.Errorf("%w: too many nodes", store.ErrFlowInvalid)
	}
	def := ivr.FlowDef{
		ID:       flowID,
		Domain:   domain,
		Name:     name,
		Start:    strings.TrimSpace(body.Start),
		Fallback: strings.TrimSpace(body.Fallback),
		Nodes:    body.Nodes,
	}
	lint, err := s.compileFlow(ctx, domain, &def)
	if err != nil {
		return def, lint, err
	}
	if !lint.Valid() {
		return def, lint, fmt.Errorf("%w: %v", store.ErrFlowInvalid, &ivr.ValidationError{Issues: lint.Errors})
	}
	return def, lint, nil
}

func flowResponseFrom(item store.FlowVersion) flowResponse {
	return flowResponse{
		Domain:     item.Domain,
		FlowID:     item.FlowID,
		Name:       item.Name,
		Version:    item.Version,
		Enabled:    item.Enabled,
		Definition: item.Definition,
		CreatedAt:  item.CreatedAt,
		UpdatedAt:  item.UpdatedAt,
	}
}

func flowResponseWithWarnings(item store.FlowVersion, warnings []ivr.Issue) flowResponse {
	response := flowResponseFrom(item)
	response.Warnings = warnings
	return response
}

func writeFlowUnavailable(w http.ResponseWriter, r *http.Request) {
	writeError(w, http.StatusServiceUnavailable, "FLOW_STORE_UNAVAILABLE", "flow store is not configured", requestID(r.Context()))
}

func (s *Server) writeFlowError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, ivr.ErrFlowNotFound):
		writeError(w, http.StatusNotFound, "FLOW_NOT_FOUND", err.Error(), requestID(r.Context()))
	case errors.Is(err, store.ErrFlowVersionNotFound):
		writeError(w, http.StatusNotFound, "FLOW_VERSION_NOT_FOUND", err.Error(), requestID(r.Context()))
	case errors.Is(err, store.ErrFlowExists):
		writeError(w, http.StatusConflict, "FLOW_EXISTS", err.Error(), requestID(r.Context()))
	case errors.Is(err, store.ErrFlowInvalid):
		writeError(w, http.StatusBadRequest, "FLOW_INVALID", err.Error(), requestID(r.Context()))
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		s.logger.Error("flow store timeout", "request_id", requestID(r.Context()), "error", err)
		writeError(w, http.StatusGatewayTimeout, "FLOW_STORE_TIMEOUT", "flow store timed out", requestID(r.Context()))
	default:
		s.logger.Error("flow store error", "request_id", requestID(r.Context()), "error", err)
		writeError(w, http.StatusInternalServerError, "FLOW_STORE_ERROR", "flow store error", requestID(r.Context()))
	}
}
