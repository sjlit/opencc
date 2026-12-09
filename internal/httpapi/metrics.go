package httpapi

import (
	"net"
	"net/http"
	"strings"

	metricspkg "github.com/sjlit/opencc/internal/metrics"
)

// metricsHandler serves Prometheus text output when metrics are enabled. The
// endpoint has no JWT because scrapers normally do not authenticate; access is
// restricted by CIDR instead, matching the /fs/xml model.
func (s *Server) metricsHandler() http.Handler {
	if s.cfg == nil || !s.cfg.Metrics.Enabled {
		return http.NotFoundHandler()
	}
	allowAll := s.cfg.Metrics.AllowAll
	allowed := make([]*net.IPNet, 0, len(s.cfg.Metrics.AllowedCIDRs))
	for _, raw := range s.cfg.Metrics.AllowedCIDRs {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		_, network, err := net.ParseCIDR(raw)
		if err != nil {
			continue
		}
		allowed = append(allowed, network)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !allowAll {
			ip := net.ParseIP(s.clientIP(r))
			if ip == nil || len(allowed) == 0 {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			permitted := false
			for _, network := range allowed {
				if network.Contains(ip) {
					permitted = true
					break
				}
			}
			if !permitted {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
		}
		metricspkg.Handler().ServeHTTP(w, r)
	})
}
