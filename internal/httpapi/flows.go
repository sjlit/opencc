package httpapi

import (
	"context"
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
	"github.com/sjlit/opencc/internal/telephony"
)

var flowIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

const maxFlowNodes = 500

type flowBody struct {
	FlowID string     `json:"flow_id"`
	Name   string     `json:"name"`
	Start  string     `json:"start"`
	Nodes  []ivr.Node `json:"nodes"`
}

type flowEnabledBody struct {
	Enabled *bool `json:"enabled"`
}

type flowResponse struct {
	Domain     string    `json:"domain"`
	FlowID     string    `json:"flow_id"`
	Name       string    `json:"name"`
	Version    int       `json:"version"`
	Enabled    bool      `json:"enabled"`
	Definition ivr.Flow  `json:"definition"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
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
	domain, ok := flowDomain(w, r)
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
	domain, ok := flowDomain(w, r)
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

func (s *Server) validateFlowQueues(ctx context.Context, domain string, flow ivr.Flow) error {
	if s.queues == nil {
		return nil
	}
	for _, node := range flow.Nodes {
		if node.Runable != "queue" {
			continue
		}
		name := strings.TrimSpace(fmt.Sprint(node.Args["queue"]))
		if _, err := s.queues.LoadQueue(ctx, domain, name); err != nil {
			if errors.Is(err, acd.ErrQueueNotFound) {
				return fmt.Errorf("%w: queue %q not found", store.ErrFlowInvalid, name)
			}
			return err
		}
	}
	return nil
}

func (s *Server) handleFlowCreate(w http.ResponseWriter, r *http.Request) {
	if s.flows == nil || s.flowCache == nil {
		writeFlowUnavailable(w, r)
		return
	}
	domain, ok := flowDomain(w, r)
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
	flow, err := flowFromBody(domain, flowID, body, true)
	if err != nil {
		s.writeFlowError(w, r, err)
		return
	}
	if err := s.validateFlowQueues(r.Context(), domain, flow); err != nil {
		s.writeFlowError(w, r, err)
		return
	}
	item, err := s.flows.CreateFlow(r.Context(), domain, flow)
	if err != nil {
		s.writeFlowError(w, r, err)
		return
	}
	s.flowCache.InvalidateFlow(domain, flowID)
	writeJSON(w, http.StatusCreated, flowResponseFrom(*item))
}

func (s *Server) handleFlowVersions(w http.ResponseWriter, r *http.Request) {
	if s.flows == nil {
		writeFlowUnavailable(w, r)
		return
	}
	domain, ok := flowDomain(w, r)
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
	domain, ok := flowDomain(w, r)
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
	domain, ok := flowDomain(w, r)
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
	flow, err := flowFromBody(domain, flowID, body, false)
	if err != nil {
		s.writeFlowError(w, r, err)
		return
	}
	if err := s.validateFlowQueues(r.Context(), domain, flow); err != nil {
		s.writeFlowError(w, r, err)
		return
	}
	item, err := s.flows.CreateFlowVersion(r.Context(), domain, flowID, flow)
	if err != nil {
		s.writeFlowError(w, r, err)
		return
	}
	s.flowCache.InvalidateFlow(domain, flowID)
	writeJSON(w, http.StatusCreated, flowResponseFrom(*item))
}

func (s *Server) handleFlowVersionEnabled(w http.ResponseWriter, r *http.Request) {
	if s.flows == nil || s.flowCache == nil {
		writeFlowUnavailable(w, r)
		return
	}
	domain, ok := flowDomain(w, r)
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
	domain, ok := flowDomain(w, r)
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
	domain, ok := flowDomain(w, r)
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
	writeJSON(w, http.StatusOK, map[string]any{"status": "reloaded", "flow_id": flowID})
}

func flowDomain(w http.ResponseWriter, r *http.Request) (string, bool) {
	domain := telephony.NormalizeDomain(r.PathValue("domain"))
	if domain == "" {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "domain is required", requestID(r.Context()))
		return "", false
	}
	return domain, true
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

func flowFromBody(domain, flowID string, body flowBody, requireName bool) (ivr.Flow, error) {
	if !flowIDPattern.MatchString(flowID) {
		return ivr.Flow{}, fmt.Errorf("%w: invalid flow_id", store.ErrFlowInvalid)
	}
	name := strings.TrimSpace(body.Name)
	if requireName && name == "" {
		return ivr.Flow{}, fmt.Errorf("%w: name is required", store.ErrFlowInvalid)
	}
	if len(name) > 128 {
		return ivr.Flow{}, fmt.Errorf("%w: name is too long", store.ErrFlowInvalid)
	}
	if len(body.Nodes) == 0 {
		return ivr.Flow{}, fmt.Errorf("%w: nodes are required", store.ErrFlowInvalid)
	}
	if len(body.Nodes) > maxFlowNodes {
		return ivr.Flow{}, fmt.Errorf("%w: too many nodes", store.ErrFlowInvalid)
	}
	flow := ivr.Flow{
		ID:     flowID,
		Domain: domain,
		Name:   name,
		Start:  strings.TrimSpace(body.Start),
		Nodes:  body.Nodes,
	}
	if err := flow.Validate(); err != nil {
		return ivr.Flow{}, fmt.Errorf("%w: %v", store.ErrFlowInvalid, err)
	}
	return flow, nil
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
