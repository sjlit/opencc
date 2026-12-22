package httpapi

import (
	"context"
	"net/http"
	"sort"
	"time"

	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/version"
)

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeRawJSON(w, http.StatusOK, map[string]any{
		"status":  "ok",
		"version": version.String(),
	})
}

func (s *Server) handleReady(w http.ResponseWriter, r *http.Request) {
	if s.store != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := s.store.DB().PingContext(ctx); err != nil {
			writeRawJSON(w, http.StatusServiceUnavailable, map[string]any{"code": "DB_UNAVAILABLE", "message": err.Error()})
			return
		}
	}

	if s.nodes != nil {
		stats := s.nodes.Stats()
		if len(stats) > 0 {
			connected := false
			for _, node := range stats {
				if node.Connected {
					connected = true
					break
				}
			}
			if !connected {
				writeRawJSON(w, http.StatusServiceUnavailable, map[string]any{"code": "ESL_UNAVAILABLE", "message": "no connected freeswitch node"})
				return
			}
		}
	}
	if s.nodeReady != nil && !s.nodeReady() {
		writeRawJSON(w, http.StatusServiceUnavailable, map[string]any{"code": "NODE_RECOVERING", "message": "freeswitch node recovery is in progress"})
		return
	}
	writeRawJSON(w, http.StatusOK, map[string]any{"status": "ready"})
}

func (s *Server) handleVersion(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"version": version.String(),
	})
}

func (s *Server) handleSystemNodes(w http.ResponseWriter, _ *http.Request) {
	type nodeSummary struct {
		Name      string `json:"name"`
		Connected bool   `json:"connected"`
		State     string `json:"state,omitempty"`
	}
	summaries := []nodeSummary{}
	if s.nodes != nil {
		stats := s.nodes.Stats()
		sort.Slice(stats, func(i, j int) bool { return stats[i].Name < stats[j].Name })
		for _, stat := range stats {
			summary := nodeSummary{Name: stat.Name, Connected: stat.Connected}
			if s.nodeState != nil {
				summary.State = s.nodeState(stat.Name)
			}
			summaries = append(summaries, summary)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"nodes": summaries})
}

func (s *Server) handleSystemStatus(w http.ResponseWriter, _ *http.Request) {
	nodes := []esl.Stats{}
	if s.nodes != nil {
		nodes = s.nodes.Stats()
	}
	activeCalls := 0
	if s.calls != nil {
		activeCalls = s.calls.Count()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"version":           version.String(),
		"uptime_seconds":    int64(time.Since(s.startAt) / time.Second),
		"nodes":             nodes,
		"active_call_count": activeCalls,
	})
}
