package httpapi

import (
	"context"
	"net/http"
	"regexp"
	"strings"
)

var profilePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

type configReloadBody struct {
	Nodes   []string `json:"nodes"`
	Scope   string   `json:"scope"`
	Profile string   `json:"profile"`
}

func (s *Server) handleConfigReload(w http.ResponseWriter, r *http.Request) {
	if s.gatewayReloader == nil {
		writeError(w, http.StatusServiceUnavailable, "ESL_UNAVAILABLE", "gateway reloader is not configured", requestID(r.Context()))
		return
	}
	var body configReloadBody
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	scope := strings.ToLower(strings.TrimSpace(body.Scope))
	if scope == "" {
		scope = "all"
	}
	switch scope {
	case "all", "gateway":
	default:
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "scope must be gateway/all", requestID(r.Context()))
		return
	}
	profile := strings.TrimSpace(body.Profile)
	if profile == "" {
		profile = "default"
	}
	if !profilePattern.MatchString(profile) {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid profile", requestID(r.Context()))
		return
	}
	s.reloadSnapshot(r.Context())
	s.gatewayReloader.RequestGateway(profile)
	writeJSON(w, http.StatusAccepted, map[string]any{
		"status":  "reload_requested",
		"profile": profile,
		"nodes":   body.Nodes,
	})
}

func (s *Server) handleConfigStatus(w http.ResponseWriter, r *http.Request) {
	if s.configSnapshot == nil {
		writeError(w, http.StatusServiceUnavailable, "CONFIG_SNAPSHOT_UNAVAILABLE",
			"config snapshot is not configured", requestID(r.Context()))
		return
	}
	status := s.configSnapshot.Status()
	writeJSON(w, http.StatusOK, map[string]any{
		"generation":      status.Generation,
		"loaded_at":       status.LoadedAt,
		"devices":         status.Devices,
		"inbound_routes":  status.InboundRoutes,
		"trunks":          status.Trunks,
		"outbound_routes": status.OutboundRoutes,
	})
}

// reloadSnapshot refreshes the in-memory config snapshot after a successful
// write. The write already committed, so a reload failure is logged and the
// old snapshot stays active until the next successful reload.
func (s *Server) reloadSnapshot(ctx context.Context) {
	if s.configSnapshot == nil {
		return
	}
	if err := s.configSnapshot.Reload(ctx); err != nil {
		s.logger.Error("config snapshot reload failed", "error", err)
	}
}

func (s *Server) requestGatewayReload(profile string) {
	if s.gatewayReloader != nil {
		s.gatewayReloader.RequestGateway(profile)
	}
}

func (s *Server) requestKillGateway(profile, gateway string) {
	if s.gatewayReloader != nil && gateway != "" {
		s.gatewayReloader.RequestKillGateway(profile, gateway)
	}
}
