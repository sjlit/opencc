package httpapi

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"github.com/sjlit/opencc/internal/auth"
	"github.com/sjlit/opencc/internal/config"
	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/fsxml"
	"github.com/sjlit/opencc/internal/store"
	"github.com/sjlit/opencc/internal/telephony"
	"github.com/sjlit/opencc/internal/version"
)

type Server struct {
	cfg     *config.Config
	logger  *slog.Logger
	nodes   *esl.NodeManager
	calls   *telephony.Manager
	store   *store.Store
	handler http.Handler
	startAt time.Time
}

func New(cfg *config.Config, logger *slog.Logger, nodes *esl.NodeManager, calls *telephony.Manager, store *store.Store) *Server {
	if logger == nil {
		logger = slog.Default()
	}
	s := &Server{
		cfg:     cfg,
		logger:  logger,
		nodes:   nodes,
		calls:   calls,
		store:   store,
		startAt: time.Now(),
	}
	s.handler = s.routes()
	return s
}

func (s *Server) Handler() http.Handler {
	return s.handler
}

func (s *Server) routes() http.Handler {
	root := http.NewServeMux()
	root.HandleFunc("GET /healthz", s.handleHealth)
	root.HandleFunc("GET /readyz", s.handleReady)
	root.Handle("/fs/xml", fsxml.New(s.logger, nil, fsxml.Options{
		Enabled:      s.cfg.FSXML.Enabled,
		AllowedCIDRs: s.cfg.FSXML.AllowedCIDRs,
	}))

	api := http.NewServeMux()
	api.HandleFunc("GET /api/v1/version", s.handleVersion)
	api.HandleFunc("GET /api/v1/system/status", s.handleSystemStatus)
	if s.cfg.Debug.Enabled {
		api.HandleFunc("POST /api/v1/system/esl/api", s.handleESLAPI)
	}
	api.HandleFunc("GET /api/v1/calls", s.handleCalls)
	api.HandleFunc("GET /api/v1/calls/{id}", s.handleCall)
	root.Handle("/api/v1/", auth.APIKey(s.cfg.Auth.APIKey, api))

	return s.middleware(root)
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "ok",
		"version": version.String(),
	})
}

func (s *Server) handleReady(w http.ResponseWriter, r *http.Request) {
	if s.store != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := s.store.DB().PingContext(ctx); err != nil {
			writeError(w, http.StatusServiceUnavailable, "DB_UNAVAILABLE", err.Error(), requestID(r.Context()))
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
				writeError(w, http.StatusServiceUnavailable, "ESL_UNAVAILABLE", "no connected freeswitch node", requestID(r.Context()))
				return
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ready"})
}

func (s *Server) handleVersion(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"version": version.String(),
	})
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
		"version":      version.String(),
		"uptime":       time.Since(s.startAt).String(),
		"nodes":        nodes,
		"active_calls": activeCalls,
	})
}

func (s *Server) handleCalls(w http.ResponseWriter, _ *http.Request) {
	if s.calls == nil {
		writeJSON(w, http.StatusOK, []telephony.CallInfo{})
		return
	}
	writeJSON(w, http.StatusOK, s.calls.Snapshots())
}

func (s *Server) handleCall(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if s.calls == nil {
		writeError(w, http.StatusNotFound, "CALL_NOT_FOUND", "call not found", requestID(r.Context()))
		return
	}
	call, ok := s.calls.Get(id)
	if !ok {
		writeError(w, http.StatusNotFound, "CALL_NOT_FOUND", "call not found", requestID(r.Context()))
		return
	}
	writeJSON(w, http.StatusOK, call.Snapshot())
}

type eslAPIRequest struct {
	Node    string `json:"node"`
	Command string `json:"command"`
}

func (s *Server) handleESLAPI(w http.ResponseWriter, r *http.Request) {
	if s.nodes == nil {
		writeError(w, http.StatusServiceUnavailable, "ESL_UNAVAILABLE", "no esl nodes configured", requestID(r.Context()))
		return
	}
	var req eslAPIRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	if req.Command == "" {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "command is required", requestID(r.Context()))
		return
	}

	var node *esl.Client
	if req.Node != "" {
		if n, ok := s.nodes.Get(req.Node); ok {
			node = n
		}
	} else {
		for _, n := range s.nodes.Stats() {
			if n.Connected {
				if client, ok := s.nodes.Get(n.Name); ok {
					node = client
					break
				}
			}
		}
	}
	if node == nil {
		writeError(w, http.StatusNotFound, "NODE_NOT_FOUND", "esl node not found or not connected", requestID(r.Context()))
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	output, err := node.API(ctx, req.Command)
	if err != nil {
		writeError(w, http.StatusBadGateway, "ESL_ERROR", err.Error(), requestID(r.Context()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"node":   node.Name(),
		"output": output,
	})
}
