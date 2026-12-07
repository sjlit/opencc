package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/sjlit/opencc/internal/esl"
)

const maxDebugBodyBytes = 1 << 20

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
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxDebugBodyBytes))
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
