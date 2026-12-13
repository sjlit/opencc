package httpapi

import (
	"context"
	"net/http"
	"regexp"
	"strings"
)

var profilePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

type configReloadBody struct {
	Scope   string `json:"scope"`
	Profile string `json:"profile"`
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
	if err := s.reloadSnapshot(r.Context()); err != nil {
		s.writeConfigReloadPending(w, r, err)
		return
	}
	if err := s.reloadQueues(r.Context()); err != nil {
		s.writeConfigReloadPending(w, r, err)
		return
	}
	s.gatewayReloader.RequestGateway(profile)
	writeJSON(w, http.StatusAccepted, map[string]any{
		"result":  "reload_requested",
		"profile": profile,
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
		"generation":               status.Generation,
		"loaded_at":                status.LoadedAt,
		"device_count":             status.Devices,
		"inbound_route_count":      status.InboundRoutes,
		"trunk_count":              status.Trunks,
		"outbound_route_count":     status.OutboundRoutes,
		"queue_count":              status.Queues,
		"last_attempt_at":          status.LastAttemptAt,
		"last_error":               status.LastError,
		"consecutive_failures":     status.ConsecutiveFailures,
		"stale":                    status.Stale,
		"recovery_pending":         status.RecoveryPending,
		"recovery_base_generation": status.RecoveryBaseGeneration,
		"last_recovery_at":         status.LastRecoveryAt,
		"last_recovery_error":      status.LastRecoveryError,
	})
}

// reloadQueues pushes the config snapshot's complete queue set to ACD. The
// snapshot is the database's full view, so queues deleted since the last push
// are removed from ACD memory as well.
func (s *Server) reloadQueues(ctx context.Context) error {
	if s.acd == nil || s.configSnapshot == nil {
		return nil
	}
	snap := s.configSnapshot.Current()
	if snap == nil {
		return nil
	}
	return s.acd.ReloadAll(ctx, snap.QueueDefinitions(), snap.Generation)
}

// reloadSnapshot refreshes the in-memory config snapshot after a successful
// write. The database write already committed, so callers must surface a
// reload failure instead of reporting success: /fs/xml still serves the old
// snapshot until RetryLoop succeeds.
func (s *Server) reloadSnapshot(ctx context.Context) error {
	if s.configSnapshot == nil {
		return nil
	}
	return s.configSnapshot.Reload(ctx)
}

// reloadSnapshotOrPending reports a committed write whose snapshot reload is
// still pending. Callers must return without writing a success response when
// this returns false.
func (s *Server) reloadSnapshotOrPending(w http.ResponseWriter, r *http.Request) bool {
	if err := s.reloadSnapshot(r.Context()); err != nil {
		s.writeConfigReloadPending(w, r, err)
		return false
	}
	return true
}

// writeConfigReloadPending reports a committed write whose derived reload is
// still pending. The raw error is logged but not returned to the client to
// avoid leaking database details.
func (s *Server) writeConfigReloadPending(w http.ResponseWriter, r *http.Request, err error) {
	s.logger.Error("config write applied but reload failed",
		"error", err,
		"request_id", requestID(r.Context()),
	)
	writeJSON(w, http.StatusServiceUnavailable, map[string]any{
		"code":       "CONFIG_APPLIED_RELOAD_PENDING",
		"message":    "configuration was saved but the in-memory reload failed; it will be retried automatically",
		"applied":    true,
		"request_id": requestID(r.Context()),
	})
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
