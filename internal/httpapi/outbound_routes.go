package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/sjlit/opencc/internal/configstate"
	tenantdomain "github.com/sjlit/opencc/internal/domain"
	"github.com/sjlit/opencc/internal/routing"
)

type outboundRouteBody struct {
	Name           string  `json:"name"`
	Priority       int     `json:"priority"`
	MatchPrefix    string  `json:"match_prefix"`
	StripDigits    int     `json:"strip_digits"`
	Prepend        string  `json:"prepend"`
	TrunkName      string  `json:"trunk_name"`
	CallerIDMode   string  `json:"caller_id_mode"`
	CallerIDNumber string  `json:"caller_id_number"`
	Enabled        *bool   `json:"enabled"`
	Revision       *uint64 `json:"revision"`
}

type outboundRouteResponse struct {
	Domain         string    `json:"domain"`
	Name           string    `json:"name"`
	Priority       int       `json:"priority"`
	MatchPrefix    string    `json:"match_prefix"`
	StripDigits    int       `json:"strip_digits"`
	Prepend        string    `json:"prepend,omitempty"`
	TrunkName      string    `json:"trunk_name"`
	CallerIDMode   string    `json:"caller_id_mode"`
	CallerIDNumber string    `json:"caller_id_number,omitempty"`
	Enabled        bool      `json:"enabled"`
	Revision       uint64    `json:"revision"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

func (s *Server) handleOutboundRoutes(w http.ResponseWriter, r *http.Request) {
	if s.outboundRoutes == nil {
		writeOutboundRouteUnavailable(w, r)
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
	routes, total, err := s.outboundRoutes.ListOutboundRoutesPage(r.Context(), routing.OutboundRouteListFilter{
		Domain: domain, Query: queryString(r, "q"), TrunkName: queryString(r, "trunk_name"),
		Enabled: enabled, Limit: limit, Offset: offset,
	})
	if err != nil {
		s.writeOutboundRouteError(w, r, err)
		return
	}
	result := make([]outboundRouteResponse, 0, len(routes))
	for _, route := range routes {
		result = append(result, outboundRouteResponseFrom(route))
	}
	writePage(w, http.StatusOK, result, total, limit, offset)
}

func (s *Server) handleOutboundRoute(w http.ResponseWriter, r *http.Request) {
	if s.outboundRoutes == nil {
		writeOutboundRouteUnavailable(w, r)
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	name, ok := outboundRouteName(w, r)
	if !ok {
		return
	}
	route, err := s.outboundRoutes.GetOutboundRoute(r.Context(), domain, name)
	if err != nil {
		s.writeOutboundRouteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, outboundRouteResponseFrom(*route))
}

func (s *Server) handleOutboundRouteCreate(w http.ResponseWriter, r *http.Request) {
	if s.outboundRoutes == nil {
		writeOutboundRouteUnavailable(w, r)
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	var body outboundRouteBody
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	route, err := outboundRouteFromBody(domain, body, nil)
	if err != nil {
		s.writeOutboundRouteError(w, r, err)
		return
	}
	if err := s.outboundRoutes.CreateOutboundRoute(r.Context(), route); err != nil {
		s.writeOutboundRouteError(w, r, err)
		return
	}
	s.notifyConfig(r.Context())
	created, err := s.outboundRoutes.GetOutboundRoute(r.Context(), route.Domain, route.Name)
	if err != nil {
		s.writeOutboundRouteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, outboundRouteResponseFrom(*created))
}

func (s *Server) handleOutboundRouteUpdate(w http.ResponseWriter, r *http.Request) {
	if s.outboundRoutes == nil {
		writeOutboundRouteUnavailable(w, r)
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	name, ok := outboundRouteName(w, r)
	if !ok {
		return
	}
	existing, err := s.outboundRoutes.GetOutboundRoute(r.Context(), domain, name)
	if err != nil {
		s.writeOutboundRouteError(w, r, err)
		return
	}
	var body outboundRouteBody
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	if body.Name != "" && strings.TrimSpace(body.Name) != name {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "name does not match path", requestID(r.Context()))
		return
	}
	if body.Revision == nil {
		writeError(w, http.StatusBadRequest, "REVISION_REQUIRED", "version is required", requestID(r.Context()))
		return
	}
	route, err := outboundRouteFromBody(domain, body, existing)
	if err != nil {
		s.writeOutboundRouteError(w, r, err)
		return
	}
	route.Name = name
	if err := s.outboundRoutes.UpdateOutboundRoute(r.Context(), route); err != nil {
		s.writeOutboundRouteError(w, r, err)
		return
	}
	s.notifyConfig(r.Context())
	updated, err := s.outboundRoutes.GetOutboundRoute(r.Context(), domain, name)
	if err != nil {
		s.writeOutboundRouteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, outboundRouteResponseFrom(*updated))
}

func (s *Server) handleOutboundRouteDelete(w http.ResponseWriter, r *http.Request) {
	if s.outboundRoutes == nil {
		writeOutboundRouteUnavailable(w, r)
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	name, ok := outboundRouteName(w, r)
	if !ok {
		return
	}
	if err := s.outboundRoutes.DeleteOutboundRoute(r.Context(), domain, name); err != nil {
		s.writeOutboundRouteError(w, r, err)
		return
	}
	s.notifyConfig(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"result": "outbound_route_deleted",
		"domain": domain,
		"name":   name,
	})
}

func outboundRouteName(w http.ResponseWriter, r *http.Request) (string, bool) {
	name := strings.TrimSpace(r.PathValue("name"))
	if !trunkResourceNamePattern.MatchString(name) {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid outbound route name", requestID(r.Context()))
		return "", false
	}
	return name, true
}

func outboundRouteFromBody(domain string, body outboundRouteBody, existing *routing.OutboundRoute) (routing.OutboundRoute, error) {
	route := routing.OutboundRoute{
		Domain:         domain,
		Name:           strings.TrimSpace(body.Name),
		Priority:       body.Priority,
		MatchPrefix:    body.MatchPrefix,
		StripDigits:    body.StripDigits,
		Prepend:        body.Prepend,
		TrunkName:      body.TrunkName,
		CallerIDMode:   body.CallerIDMode,
		CallerIDNumber: body.CallerIDNumber,
		Enabled:        true,
	}
	if body.Enabled != nil {
		route.Enabled = *body.Enabled
	} else if existing != nil {
		route.Enabled = existing.Enabled
	}
	if existing != nil {
		route.Name = existing.Name
		if body.Revision != nil {
			route.Revision = *body.Revision
		}
	}
	if err := routing.NormalizeOutboundRoute(&route); err != nil {
		return routing.OutboundRoute{}, err
	}
	return route, nil
}

func outboundRouteResponseFrom(route routing.OutboundRoute) outboundRouteResponse {
	return outboundRouteResponse{
		Domain:         route.Domain,
		Name:           route.Name,
		Priority:       route.Priority,
		MatchPrefix:    route.MatchPrefix,
		StripDigits:    route.StripDigits,
		Prepend:        route.Prepend,
		TrunkName:      route.TrunkName,
		CallerIDMode:   route.CallerIDMode,
		CallerIDNumber: route.CallerIDNumber,
		Enabled:        route.Enabled,
		Revision:       route.Revision,
		CreatedAt:      route.CreatedAt,
		UpdatedAt:      route.UpdatedAt,
	}
}

func writeOutboundRouteUnavailable(w http.ResponseWriter, r *http.Request) {
	writeError(w, http.StatusServiceUnavailable, "OUTBOUND_ROUTE_STORE_UNAVAILABLE",
		"outbound route store is not configured", requestID(r.Context()))
}

func (s *Server) writeOutboundRouteError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, routing.ErrOutboundRouteNotFound), errors.Is(err, routing.ErrTrunkNotFound):
		writeError(w, http.StatusNotFound, "OUTBOUND_ROUTE_NOT_FOUND", err.Error(), requestID(r.Context()))
	case errors.Is(err, routing.ErrOutboundRouteExists):
		writeError(w, http.StatusConflict, "OUTBOUND_ROUTE_EXISTS", err.Error(), requestID(r.Context()))
	case errors.Is(err, routing.ErrOutboundRouteInvalid), errors.Is(err, routing.ErrTrunkInvalid):
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
	case errors.Is(err, configstate.ErrRevisionConflict):
		writeError(w, http.StatusConflict, "CONFIG_REVISION_CONFLICT", "config version conflict", requestID(r.Context()))
	case errors.Is(err, tenantdomain.ErrNotFound):
		writeError(w, http.StatusNotFound, "DOMAIN_NOT_FOUND", err.Error(), requestID(r.Context()))
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		s.logger.Error("outbound route store timeout", "request_id", requestID(r.Context()), "error", err)
		writeError(w, http.StatusGatewayTimeout, "OUTBOUND_ROUTE_STORE_TIMEOUT", "outbound route store timed out", requestID(r.Context()))
	default:
		s.logger.Error("outbound route store error", "request_id", requestID(r.Context()), "error", err)
		writeError(w, http.StatusInternalServerError, "OUTBOUND_ROUTE_STORE_ERROR", "outbound route store error", requestID(r.Context()))
	}
}
