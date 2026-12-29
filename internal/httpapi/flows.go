package httpapi

import (
	"context"
	"errors"
	flowmodel "github.com/sjlit/opencc/internal/flow"
	"net/http"
	"strconv"
	"strings"
	"time"

	tenantdomain "github.com/sjlit/opencc/internal/domain"
)

type flowBody struct {
	FlowID    string                  `json:"flow_id"`
	Name      string                  `json:"name"`
	Start     string                  `json:"start"`
	Fallback  string                  `json:"fallback"`
	Variables []flowmodel.VariableDef `json:"variables,omitempty"`
	Exports   []flowmodel.ExportDef   `json:"exports,omitempty"`
	Nodes     []flowmodel.NodeDef     `json:"nodes"`
	Layout    *flowmodel.FlowLayout   `json:"layout,omitempty"`
}

type flowPublishBody struct {
	Version int `json:"version"`
}

type flowResponse struct {
	Domain     string            `json:"domain"`
	FlowID     string            `json:"flow_id"`
	Name       string            `json:"name"`
	Version    int               `json:"version"`
	Active     bool              `json:"active"`
	Definition flowmodel.FlowDef `json:"definition"`
	Warnings   []flowmodel.Issue `json:"warnings,omitempty"`
	CreatedAt  time.Time         `json:"created_at"`
	UpdatedAt  time.Time         `json:"updated_at"`
}

type flowSummaryResponse struct {
	FlowID        string    `json:"flow_id"`
	Name          string    `json:"name"`
	LatestVersion int       `json:"latest_version"`
	ActiveVersion int       `json:"active_version"`
	UpdatedAt     time.Time `json:"updated_at"`
}

type flowVersionResponse struct {
	Domain    string    `json:"domain"`
	FlowID    string    `json:"flow_id"`
	Name      string    `json:"name"`
	Version   int       `json:"version"`
	Active    bool      `json:"active"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// handleFlowKinds exposes the registered node kinds, their outcomes and
// argument fields. It is static registry data and needs no store.
func (s *Server) handleFlowKinds(w http.ResponseWriter, r *http.Request) {
	if s.flowCatalog != nil {
		writeJSON(w, http.StatusOK, s.flowCatalog())
		return
	}
	if s.flows == nil {
		writeFlowUnavailable(w, r)
		return
	}
	writeJSON(w, http.StatusOK, s.flows.Catalog())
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
	limit, offset, err := parsePageQuery(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	flows, total, err := s.flows.ListFlowsPage(r.Context(), flowmodel.FlowListFilter{
		Domain: domain, Query: queryString(r, "q"), Limit: limit, Offset: offset,
	})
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
			UpdatedAt:     item.UpdatedAt,
		})
	}
	writePage(w, http.StatusOK, result, total, limit, offset)
}

func (s *Server) handleFlowOptions(w http.ResponseWriter, r *http.Request) {
	if s.flows == nil {
		writeFlowUnavailable(w, r)
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	limit, offset, err := parseOptionPage(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	flows, total, err := s.flows.ListFlowsPage(r.Context(), flowmodel.FlowListFilter{
		Domain: domain, Query: queryString(r, "q"), Limit: limit, Offset: offset,
	})
	if err != nil {
		s.writeFlowError(w, r, err)
		return
	}
	items := make([]flowOptionItem, 0, len(flows))
	for _, item := range flows {
		label := item.Name
		if label == "" {
			label = item.FlowID
		}
		items = append(items, flowOptionItem{
			Value: item.FlowID, Label: label + " (" + item.FlowID + ")", Enabled: true,
			FlowID: item.FlowID, Name: item.Name,
		})
	}
	writeOptions(w, r, limit, offset, items, total)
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
	if !flowmodel.ValidID(flowID) {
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

func (s *Server) handleFlowCreate(w http.ResponseWriter, r *http.Request) {
	if s.flows == nil {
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
	item, lint, err := s.flows.CreateFlow(r.Context(), domain, flowID, flowDefinitionFromBody(body))
	if err != nil {
		s.writeFlowError(w, r, err)
		return
	}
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
	if !flowmodel.ValidID(flowID) {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid flow_id", requestID(r.Context()))
		return
	}
	limit, offset, err := parsePageQuery(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	items, total, err := s.flows.ListFlowVersionsPage(r.Context(), domain, flowID, limit, offset)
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
			Active:    item.Active,
			CreatedAt: item.CreatedAt,
			UpdatedAt: item.UpdatedAt,
		})
	}
	writePage(w, http.StatusOK, result, total, limit, offset)
}

func (s *Server) handleFlowVersionOptions(w http.ResponseWriter, r *http.Request) {
	if s.flows == nil {
		writeFlowUnavailable(w, r)
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	flowID := r.PathValue("flow_id")
	if !flowmodel.ValidID(flowID) {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid flow_id", requestID(r.Context()))
		return
	}
	limit, offset, err := parseOptionPage(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	items, total, err := s.flows.ListFlowVersionsPage(r.Context(), domain, flowID, limit, offset)
	if err != nil {
		s.writeFlowError(w, r, err)
		return
	}
	options := make([]flowVersionOptionItem, 0, len(items))
	for _, item := range items {
		label := "v" + strconv.Itoa(item.Version)
		if item.Active {
			label += "（当前发布）"
		}
		options = append(options, flowVersionOptionItem{
			Value: item.Version, Label: label, Enabled: true,
			Version: item.Version, Active: item.Active,
		})
	}
	writeOptions(w, r, limit, offset, options, total)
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
	if !flowmodel.ValidID(flowID) {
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
	if s.flows == nil {
		writeFlowUnavailable(w, r)
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	flowID := r.PathValue("flow_id")
	if !flowmodel.ValidID(flowID) {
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
	item, lint, err := s.flows.CreateFlowVersion(r.Context(), domain, flowID, flowDefinitionFromBody(body))
	if err != nil {
		s.writeFlowError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, flowResponseWithWarnings(*item, lint.Warnings))
}

func (s *Server) handleFlowPublish(w http.ResponseWriter, r *http.Request) {
	s.handleFlowRelease(w, r, false)
}

func (s *Server) handleFlowRollback(w http.ResponseWriter, r *http.Request) {
	s.handleFlowRelease(w, r, true)
}

func (s *Server) handleFlowRelease(w http.ResponseWriter, r *http.Request, rollback bool) {
	if s.flows == nil {
		writeFlowUnavailable(w, r)
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	flowID := r.PathValue("flow_id")
	if !flowmodel.ValidID(flowID) {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid flow_id", requestID(r.Context()))
		return
	}
	var body flowPublishBody
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	if body.Version <= 0 {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "version is required", requestID(r.Context()))
		return
	}
	item, err := s.flows.Publish(r.Context(), domain, flowID, body.Version, rollback)
	if err != nil {
		s.writeFlowError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, flowResponseFrom(*item))
}

type flowValidateResponse struct {
	FlowID   string            `json:"flow_id"`
	Valid    bool              `json:"valid"`
	Errors   []flowmodel.Issue `json:"errors"`
	Warnings []flowmodel.Issue `json:"warnings"`
}

// handleFlowValidate is a dry-run for a new version. With a JSON body it
// validates the submitted definition; without a body it audits the stored
// version (?version=N or the active release version).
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
	if !flowmodel.ValidID(flowID) {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid flow_id", requestID(r.Context()))
		return
	}
	var (
		result flowmodel.LintResult
		err    error
	)
	if r.ContentLength == 0 {
		version, ok := flowVersionQuery(w, r)
		if !ok {
			return
		}
		result, err = s.flows.ValidateVersion(r.Context(), domain, flowID, version)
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
		result, err = s.flows.ValidateDefinition(r.Context(), domain, flowID, flowDefinitionFromBody(body))
	}
	if err != nil {
		s.writeFlowError(w, r, err)
		return
	}
	if result.Errors == nil {
		result.Errors = []flowmodel.Issue{}
	}
	if result.Warnings == nil {
		result.Warnings = []flowmodel.Issue{}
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

func flowDefinitionFromBody(body flowBody) flowmodel.FlowDef {
	return flowmodel.FlowDef{
		ID:        strings.TrimSpace(body.FlowID),
		Name:      strings.TrimSpace(body.Name),
		Start:     strings.TrimSpace(body.Start),
		Fallback:  strings.TrimSpace(body.Fallback),
		Variables: body.Variables,
		Exports:   body.Exports,
		Nodes:     body.Nodes,
		Layout:    body.Layout,
	}
}

func flowResponseFrom(item flowmodel.FlowVersion) flowResponse {
	return flowResponse{
		Domain:     item.Domain,
		FlowID:     item.FlowID,
		Name:       item.Name,
		Version:    item.Version,
		Active:     item.Active,
		Definition: item.Definition,
		CreatedAt:  item.CreatedAt,
		UpdatedAt:  item.UpdatedAt,
	}
}

func flowResponseWithWarnings(item flowmodel.FlowVersion, warnings []flowmodel.Issue) flowResponse {
	response := flowResponseFrom(item)
	response.Warnings = warnings
	return response
}

func writeFlowUnavailable(w http.ResponseWriter, r *http.Request) {
	writeError(w, http.StatusServiceUnavailable, "FLOW_STORE_UNAVAILABLE", "flow store is not configured", requestID(r.Context()))
}

func (s *Server) writeFlowError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, flowmodel.ErrFlowNotFound):
		writeError(w, http.StatusNotFound, "FLOW_NOT_FOUND", err.Error(), requestID(r.Context()))
	case errors.Is(err, flowmodel.ErrFlowVersionNotFound):
		writeError(w, http.StatusNotFound, "FLOW_VERSION_NOT_FOUND", err.Error(), requestID(r.Context()))
	case errors.Is(err, flowmodel.ErrFlowVersionActionMismatch):
		writeError(w, http.StatusConflict, "FLOW_VERSION_ACTION_MISMATCH", err.Error(), requestID(r.Context()))
	case errors.Is(err, flowmodel.ErrFlowExists):
		writeError(w, http.StatusConflict, "FLOW_EXISTS", err.Error(), requestID(r.Context()))
	case errors.Is(err, tenantdomain.ErrNotFound):
		writeError(w, http.StatusNotFound, "DOMAIN_NOT_FOUND", err.Error(), requestID(r.Context()))
	case errors.Is(err, flowmodel.ErrFlowInvalid):
		writeError(w, http.StatusBadRequest, "FLOW_INVALID", err.Error(), requestID(r.Context()))
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		s.logger.Error("flow store timeout", "request_id", requestID(r.Context()), "error", err)
		writeError(w, http.StatusGatewayTimeout, "FLOW_STORE_TIMEOUT", "flow store timed out", requestID(r.Context()))
	default:
		s.logger.Error("flow store error", "request_id", requestID(r.Context()), "error", err)
		writeError(w, http.StatusInternalServerError, "FLOW_STORE_ERROR", "flow store error", requestID(r.Context()))
	}
}
