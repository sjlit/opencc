package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/sjlit/opencc/internal/ivr"
	"github.com/sjlit/opencc/internal/store"
)

var inboundDestinationPattern = regexp.MustCompile(`^[A-Za-z0-9_+*#.@\-]{1,64}$`)

type inboundRouteBody struct {
	Destination string  `json:"destination"`
	FlowID      string  `json:"flow_id"`
	FlowVersion int     `json:"flow_version"`
	Enabled     *bool   `json:"enabled"`
	Revision    *uint64 `json:"revision"`
}

type inboundRouteResponse struct {
	Domain      string    `json:"domain"`
	Destination string    `json:"destination"`
	FlowID      string    `json:"flow_id"`
	FlowVersion int       `json:"flow_version"`
	Enabled     bool      `json:"enabled"`
	Revision    uint64    `json:"revision"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

func (s *Server) handleInboundRoutes(w http.ResponseWriter, r *http.Request) {
	if s.inboundRoutes == nil {
		writeInboundRouteUnavailable(w, r)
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
	enabled, err := queryBool(r, "enabled")
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	routes, total, err := s.inboundRoutes.ListInboundRoutesPage(r.Context(), store.InboundRouteListFilter{
		Domain: domain, Query: queryString(r, "q"), FlowID: queryString(r, "flow_id"),
		Enabled: enabled, Limit: limit, Offset: offset,
	})
	if err != nil {
		s.writeInboundRouteError(w, r, err)
		return
	}
	result := make([]inboundRouteResponse, 0, len(routes))
	for _, route := range routes {
		result = append(result, inboundRouteResponseFrom(route))
	}
	writePage(w, http.StatusOK, result, total, limit, offset)
}

func (s *Server) handleInboundRoute(w http.ResponseWriter, r *http.Request) {
	if s.inboundRoutes == nil {
		writeInboundRouteUnavailable(w, r)
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	destination, ok := inboundRouteDestination(w, r)
	if !ok {
		return
	}
	route, err := s.inboundRoutes.GetInboundRoute(r.Context(), domain, destination)
	if err != nil {
		s.writeInboundRouteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, inboundRouteResponseFrom(*route))
}

func (s *Server) validateInboundRouteFlow(ctx context.Context, route store.InboundRoute) error {
	if s.flows == nil || !route.Enabled {
		return nil
	}
	load := func(domain string) error {
		_, err := s.flows.LoadFlowVersion(ctx, domain, route.FlowID, route.FlowVersion)
		return err
	}
	err := load(route.Domain)
	// The shared default flow lives in the default domain and other domains
	// fall back to it at runtime, so route validation must accept that too.
	if errors.Is(err, ivr.ErrFlowNotFound) && route.FlowID == "default" && route.Domain != "default" {
		err = load("default")
	}
	if err != nil {
		if errors.Is(err, ivr.ErrFlowNotFound) || errors.Is(err, store.ErrFlowVersionNotFound) {
			return fmt.Errorf("flow %s version %d not found", route.FlowID, route.FlowVersion)
		}
		return err
	}
	return nil
}

func (s *Server) handleInboundRouteCreate(w http.ResponseWriter, r *http.Request) {
	if s.inboundRoutes == nil {
		writeInboundRouteUnavailable(w, r)
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	var body inboundRouteBody
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	route, err := inboundRouteFromBody(domain, body, true, store.InboundRoute{})
	if err != nil {
		s.writeInboundRouteError(w, r, err)
		return
	}
	if err := s.validateInboundRouteFlow(r.Context(), route); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	if err := s.inboundRoutes.CreateInboundRoute(r.Context(), route); err != nil {
		s.writeInboundRouteError(w, r, err)
		return
	}
	if !s.reloadSnapshotOrPending(w, r) {
		return
	}
	created, err := s.inboundRoutes.GetInboundRoute(r.Context(), route.Domain, route.Destination)
	if err != nil {
		s.writeInboundRouteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, inboundRouteResponseFrom(*created))
}

func (s *Server) handleInboundRouteUpdate(w http.ResponseWriter, r *http.Request) {
	if s.inboundRoutes == nil {
		writeInboundRouteUnavailable(w, r)
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	destination, ok := inboundRouteDestination(w, r)
	if !ok {
		return
	}
	existing, err := s.inboundRoutes.GetInboundRoute(r.Context(), domain, destination)
	if err != nil {
		s.writeInboundRouteError(w, r, err)
		return
	}
	var body inboundRouteBody
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	if body.Destination != "" && strings.TrimSpace(body.Destination) != destination {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "destination does not match path", requestID(r.Context()))
		return
	}
	if body.Revision == nil {
		writeError(w, http.StatusBadRequest, "REVISION_REQUIRED", "revision is required", requestID(r.Context()))
		return
	}
	route, err := inboundRouteFromBody(domain, body, false, *existing)
	if err != nil {
		s.writeInboundRouteError(w, r, err)
		return
	}
	if err := s.validateInboundRouteFlow(r.Context(), route); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	route.Destination = destination
	if err := s.inboundRoutes.UpdateInboundRoute(r.Context(), route); err != nil {
		s.writeInboundRouteError(w, r, err)
		return
	}
	if !s.reloadSnapshotOrPending(w, r) {
		return
	}
	updated, err := s.inboundRoutes.GetInboundRoute(r.Context(), domain, destination)
	if err != nil {
		s.writeInboundRouteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, inboundRouteResponseFrom(*updated))
}

func (s *Server) handleInboundRouteDelete(w http.ResponseWriter, r *http.Request) {
	if s.inboundRoutes == nil {
		writeInboundRouteUnavailable(w, r)
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	destination, ok := inboundRouteDestination(w, r)
	if !ok {
		return
	}
	if err := s.inboundRoutes.DeleteInboundRoute(r.Context(), domain, destination); err != nil {
		s.writeInboundRouteError(w, r, err)
		return
	}
	if !s.reloadSnapshotOrPending(w, r) {
		return
	}
	writeJSON(w, http.StatusOK, nil)
}

func inboundRouteFromBody(domain string, body inboundRouteBody, creating bool, existing store.InboundRoute) (store.InboundRoute, error) {
	destination := strings.TrimSpace(body.Destination)
	if destination == "" && !creating {
		destination = existing.Destination
	}
	if !inboundDestinationPattern.MatchString(destination) {
		return store.InboundRoute{}, errInboundRouteInvalid("invalid destination")
	}
	flowID := strings.TrimSpace(body.FlowID)
	if flowID == "" {
		flowID = existing.FlowID
	}
	if !flowIDPattern.MatchString(flowID) {
		return store.InboundRoute{}, errInboundRouteInvalid("invalid flow_id")
	}
	version := body.FlowVersion
	if version == 0 && !creating && body.FlowVersion == 0 && existing.FlowVersion != 0 && body.FlowID == "" {
		// Preserve the existing version when the caller only changes enabled.
		version = existing.FlowVersion
	}
	if version < 0 {
		return store.InboundRoute{}, errInboundRouteInvalid("flow_version must be >= 0")
	}
	enabled := true
	if body.Enabled != nil {
		enabled = *body.Enabled
	} else if !creating {
		enabled = existing.Enabled
	}
	var routeVersion uint64
	if body.Revision != nil {
		routeVersion = *body.Revision
	}
	return store.InboundRoute{
		Domain:      domain,
		Destination: destination,
		FlowID:      flowID,
		FlowVersion: version,
		Enabled:     enabled,
		Revision:    routeVersion,
	}, nil
}

func inboundRouteDestination(w http.ResponseWriter, r *http.Request) (string, bool) {
	destination := strings.TrimSpace(r.PathValue("destination"))
	if !inboundDestinationPattern.MatchString(destination) {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid destination", requestID(r.Context()))
		return "", false
	}
	return destination, true
}

func inboundRouteResponseFrom(route store.InboundRoute) inboundRouteResponse {
	return inboundRouteResponse{
		Domain:      route.Domain,
		Destination: route.Destination,
		FlowID:      route.FlowID,
		FlowVersion: route.FlowVersion,
		Enabled:     route.Enabled,
		Revision:    route.Revision,
		CreatedAt:   route.CreatedAt,
		UpdatedAt:   route.UpdatedAt,
	}
}

func errInboundRouteInvalid(message string) error {
	return &inboundRouteError{message: message}
}

type inboundRouteError struct {
	message string
}

func (e *inboundRouteError) Error() string { return e.message }

func writeInboundRouteUnavailable(w http.ResponseWriter, r *http.Request) {
	writeError(w, http.StatusServiceUnavailable, "INBOUND_ROUTE_STORE_UNAVAILABLE", "inbound route store is not configured", requestID(r.Context()))
}

func (s *Server) writeInboundRouteError(w http.ResponseWriter, r *http.Request, err error) {
	var invalid *inboundRouteError
	switch {
	case errors.As(err, &invalid):
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", invalid.Error(), requestID(r.Context()))
	case errors.Is(err, store.ErrInboundRouteNotFound):
		writeError(w, http.StatusNotFound, "INBOUND_ROUTE_NOT_FOUND", err.Error(), requestID(r.Context()))
	case errors.Is(err, store.ErrInboundRouteExists):
		writeError(w, http.StatusConflict, "INBOUND_ROUTE_EXISTS", err.Error(), requestID(r.Context()))
	case errors.Is(err, store.ErrRevisionConflict):
		writeError(w, http.StatusConflict, "CONFIG_REVISION_CONFLICT", "config version conflict", requestID(r.Context()))
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		s.logger.Error("inbound route store timeout", "request_id", requestID(r.Context()), "error", err)
		writeError(w, http.StatusGatewayTimeout, "INBOUND_ROUTE_TIMEOUT", "inbound route store timed out", requestID(r.Context()))
	default:
		s.logger.Error("inbound route store error", "request_id", requestID(r.Context()), "error", err)
		writeError(w, http.StatusInternalServerError, "INBOUND_ROUTE_STORE_ERROR", "inbound route store error", requestID(r.Context()))
	}
}
