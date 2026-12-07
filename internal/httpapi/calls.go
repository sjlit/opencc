package httpapi

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/sjlit/opencc/internal/telephony"
)

const (
	defaultCallPageSize = 100
	maxCallPageSize     = 1000
)

func (s *Server) handleCalls(w http.ResponseWriter, r *http.Request) {
	if s.calls == nil {
		writeJSON(w, http.StatusOK, []telephony.CallInfo{})
		return
	}
	limit, offset, err := parsePagination(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	node := strings.TrimSpace(r.URL.Query().Get("node"))
	calls := s.calls.Snapshots(node)
	if offset >= len(calls) {
		calls = []telephony.CallInfo{}
	} else {
		calls = calls[offset:]
	}
	if len(calls) > limit {
		calls = calls[:limit]
	}
	writeJSON(w, http.StatusOK, calls)
}

func (s *Server) handleCall(w http.ResponseWriter, r *http.Request) {
	key, ok := s.lookupCallKey(w, r)
	if !ok {
		return
	}
	call, ok := s.calls.Get(key)
	if !ok {
		writeError(w, http.StatusNotFound, "CALL_NOT_FOUND", "call not found", requestID(r.Context()))
		return
	}
	writeJSON(w, http.StatusOK, call.Snapshot())
}

func (s *Server) handleHangup(w http.ResponseWriter, r *http.Request) {
	if s.service == nil {
		writeError(w, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "call control is not configured", requestID(r.Context()))
		return
	}
	key, ok := s.lookupCallKey(w, r)
	if !ok {
		return
	}
	cause := strings.TrimSpace(r.URL.Query().Get("cause"))
	if err := s.service.Hangup(r.Context(), key, cause); err != nil {
		switch {
		case errors.Is(err, telephony.ErrCallNotFound):
			writeError(w, http.StatusNotFound, "CALL_NOT_FOUND", err.Error(), requestID(r.Context()))
		case errors.Is(err, telephony.ErrCallNotActive):
			writeError(w, http.StatusConflict, "CALL_NOT_ACTIVE", err.Error(), requestID(r.Context()))
		case errors.Is(err, telephony.ErrNodeUnavailable):
			writeError(w, http.StatusServiceUnavailable, "ESL_UNAVAILABLE", err.Error(), requestID(r.Context()))
		default:
			writeError(w, http.StatusBadGateway, "ESL_ERROR", err.Error(), requestID(r.Context()))
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "hangup_requested",
		"call_id": key.ID,
		"node":    key.Node,
	})
}

func (s *Server) lookupCallKey(w http.ResponseWriter, r *http.Request) (telephony.CallKey, bool) {
	if s.calls == nil {
		writeError(w, http.StatusNotFound, "CALL_NOT_FOUND", "call not found", requestID(r.Context()))
		return telephony.CallKey{}, false
	}
	id := r.PathValue("id")
	node := strings.TrimSpace(r.URL.Query().Get("node"))
	if node != "" {
		key := telephony.CallKey{Node: node, ID: id}
		if _, ok := s.calls.Get(key); !ok {
			writeError(w, http.StatusNotFound, "CALL_NOT_FOUND", "call not found", requestID(r.Context()))
			return telephony.CallKey{}, false
		}
		return key, true
	}

	calls := s.calls.FindByID(id)
	switch len(calls) {
	case 0:
		writeError(w, http.StatusNotFound, "CALL_NOT_FOUND", "call not found", requestID(r.Context()))
		return telephony.CallKey{}, false
	case 1:
		return calls[0].Key(), true
	default:
		writeError(w, http.StatusConflict, "CALL_AMBIGUOUS",
			"call id exists on multiple nodes; specify the node query parameter", requestID(r.Context()))
		return telephony.CallKey{}, false
	}
}

func parsePagination(r *http.Request) (int, int, error) {
	limit := defaultCallPageSize
	offset := 0
	query := r.URL.Query()

	if raw := strings.TrimSpace(query.Get("limit")); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value <= 0 {
			return 0, 0, fmt.Errorf("limit must be a positive integer")
		}
		if value > maxCallPageSize {
			value = maxCallPageSize
		}
		limit = value
	}
	if raw := strings.TrimSpace(query.Get("offset")); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 0 {
			return 0, 0, fmt.Errorf("offset must be a non-negative integer")
		}
		offset = value
	}
	return limit, offset, nil
}
