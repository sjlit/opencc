package httpapi

import (
	"context"
	"net/http"
	"time"
)

func (s *Server) handleConfigReload(w http.ResponseWriter, r *http.Request) {
	if s.configController == nil {
		writeError(w, http.StatusServiceUnavailable, "CONFIG_UNAVAILABLE",
			"config controller is not configured", requestID(r.Context()))
		return
	}
	s.configController.Notify()
	writeJSON(w, http.StatusAccepted, map[string]any{
		"result": "reconcile_requested",
	})
}

func (s *Server) handleConfigStatus(w http.ResponseWriter, r *http.Request) {
	if s.configController == nil {
		writeError(w, http.StatusServiceUnavailable, "CONFIG_UNAVAILABLE",
			"config controller is not configured", requestID(r.Context()))
		return
	}
	status := s.configController.Status()
	writeJSON(w, http.StatusOK, map[string]any{
		"generation":                  status.Generation,
		"routing_generation":          status.RoutingGeneration,
		"queues_applied_generation":   status.QueuesAppliedGeneration,
		"gateways_applied_generation": status.GatewaysAppliedGeneration,
		"pending":                     status.Pending,
		"loaded_at":                   status.LoadedAt,
		"last_attempt_at":             status.LastAttemptAt,
		"last_success_at":             status.LastSuccessAt,
		"last_error":                  status.LastError,
		"consecutive_failures":        status.ConsecutiveFailures,
		"device_count":                status.Devices,
		"inbound_route_count":         status.InboundRoutes,
		"trunk_count":                 status.Trunks,
		"outbound_route_count":        status.OutboundRoutes,
		"queue_count":                 status.Queues,
	})
}

func (s *Server) notifyConfig(ctx context.Context) {
	if s.configController == nil {
		return
	}
	if waiter, ok := s.configController.(interface {
		NotifyAndWaitRouting(context.Context)
	}); ok {
		waitCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		waiter.NotifyAndWaitRouting(waitCtx)
		cancel()
		return
	}
	s.configController.Notify()
}
