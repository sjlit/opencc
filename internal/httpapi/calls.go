package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/sjlit/opencc/internal/telephony"
)

type originateRequestBody struct {
	Node           string            `json:"node"`
	Endpoint       string            `json:"endpoint"`
	DeviceNumber   string            `json:"device_number"`
	UserID         uint64            `json:"user_id"`
	LegRole        string            `json:"leg_role"`
	CallerIDNumber string            `json:"caller_id_number"`
	TimeoutSeconds int               `json:"timeout_seconds"`
	Vars           map[string]string `json:"vars"`
}

type transferRequestBody struct {
	Target        string `json:"target"`
	TargetDomain  string `json:"target_domain"`
	Context       string `json:"context"`
	TransferMode  string `json:"transfer_mode"`
	LegPreference string `json:"leg_preference"`
}

const (
	defaultCallPageSize = 100
	maxCallPageSize     = 1000
)

func (s *Server) handleCalls(w http.ResponseWriter, r *http.Request) {
	if s.calls == nil {
		writeJSON(w, http.StatusOK, map[string]any{"items": []telephony.CallInfo{}, "total": 0, "limit": 0, "offset": 0})
		return
	}
	limit, offset, err := parsePagination(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	node := strings.TrimSpace(r.URL.Query().Get("node"))
	all := s.calls.Snapshots(domain, node)
	deviceFilter := strings.TrimSpace(r.URL.Query().Get("device_number"))
	userFilter := parseQueryUint64(r.URL.Query().Get("user_id"))
	if deviceFilter != "" || userFilter != 0 {
		filtered := all[:0]
		for _, call := range all {
			matched := false
			for _, leg := range call.Legs {
				if deviceFilter != "" && leg.DeviceNumber != deviceFilter {
					continue
				}
				if userFilter != 0 && leg.UserID != userFilter {
					continue
				}
				matched = true
				break
			}
			if matched {
				filtered = append(filtered, call)
			}
		}
		all = filtered
	}
	total := len(all)
	calls := all
	if offset >= len(calls) {
		calls = []telephony.CallInfo{}
	} else {
		calls = calls[offset:]
	}
	if len(calls) > limit {
		calls = calls[:limit]
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":  calls,
		"total":  total,
		"limit":  limit,
		"offset": offset,
	})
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

func (s *Server) handleOriginate(w http.ResponseWriter, r *http.Request) {
	if s.service == nil {
		writeControlError(w, r, telephony.ErrNodeUnavailable)
		return
	}
	var req originateRequestBody
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	principal, _ := s.requestPrincipal(w, r)
	if req.UserID != 0 && s.users != nil {
		user, err := s.users.GetUserByID(r.Context(), req.UserID)
		if err != nil || telephony.NormalizeDomain(user.Domain) != domain || !user.Enabled {
			writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "user_id is not an enabled user in the current domain", requestID(r.Context()))
			return
		}
	}
	for key := range req.Vars {
		if telephony.IsReservedVar(key) {
			writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "reserved var name: "+key, requestID(r.Context()))
			return
		}
	}
	deviceNumber := strings.TrimSpace(req.DeviceNumber)
	if deviceNumber == "" {
		deviceNumber = strings.TrimSpace(principal.PrimaryDeviceNumber)
	}
	result, err := s.service.Originate(r.Context(), telephony.OriginateRequest{
		Domain:         domain,
		Node:           req.Node,
		Endpoint:       req.Endpoint,
		DeviceNumber:   deviceNumber,
		UserID:         req.UserID,
		LegRole:        req.LegRole,
		CallerIDNumber: req.CallerIDNumber,
		Timeout:        req.TimeoutSeconds,
		Vars:           req.Vars,
	})
	if err != nil {
		writeControlError(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"result":  "originate_submitted",
		"domain":  result.Domain,
		"node":    result.Node,
		"call_id": result.CallID,
		"job_id":  result.JobID,
	})
}

func (s *Server) handleHangup(w http.ResponseWriter, r *http.Request) {
	if s.service == nil {
		writeControlError(w, r, telephony.ErrNodeUnavailable)
		return
	}
	key, ok := s.lookupCallKey(w, r)
	if !ok {
		return
	}
	cause := strings.TrimSpace(r.URL.Query().Get("cause"))
	if err := s.service.Hangup(r.Context(), key, cause); err != nil {
		writeControlError(w, r, err)
		return
	}
	writeControlResult(w, key, "hangup_requested")
}

func (s *Server) handleTransfer(w http.ResponseWriter, r *http.Request) {
	if s.service == nil {
		writeControlError(w, r, telephony.ErrNodeUnavailable)
		return
	}
	key, ok := s.lookupCallKey(w, r)
	if !ok {
		return
	}
	var req transferRequestBody
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	targetDomain, ok := s.targetDomain(w, r, req.TargetDomain)
	if !ok {
		return
	}
	if err := s.service.Transfer(r.Context(), key, telephony.TransferRequest{
		Target:       req.Target,
		TargetDomain: targetDomain,
		Context:      req.Context,
		TransferMode: req.TransferMode,
		Leg:          req.LegPreference,
	}); err != nil {
		writeControlError(w, r, err)
		return
	}
	writeControlResult(w, key, "transfer_requested")
}

func (s *Server) handleHold(w http.ResponseWriter, r *http.Request) {
	s.handleSimpleControl(w, r, "hold_requested", func(ctx context.Context, key telephony.CallKey) error {
		return s.service.Hold(ctx, key)
	})
}

func (s *Server) handleUnhold(w http.ResponseWriter, r *http.Request) {
	s.handleSimpleControl(w, r, "unhold_requested", func(ctx context.Context, key telephony.CallKey) error {
		return s.service.Unhold(ctx, key)
	})
}

func (s *Server) handleMute(w http.ResponseWriter, r *http.Request) {
	s.handleSimpleControl(w, r, "mute_requested", func(ctx context.Context, key telephony.CallKey) error {
		return s.service.Mute(ctx, key)
	})
}

func (s *Server) handleUnmute(w http.ResponseWriter, r *http.Request) {
	s.handleSimpleControl(w, r, "unmute_requested", func(ctx context.Context, key telephony.CallKey) error {
		return s.service.Unmute(ctx, key)
	})
}

func (s *Server) handleSimpleControl(w http.ResponseWriter, r *http.Request, status string, action func(context.Context, telephony.CallKey) error) {
	if s.service == nil {
		writeControlError(w, r, telephony.ErrNodeUnavailable)
		return
	}
	key, ok := s.lookupCallKey(w, r)
	if !ok {
		return
	}
	if err := action(r.Context(), key); err != nil {
		writeControlError(w, r, err)
		return
	}
	writeControlResult(w, key, status)
}

func writeControlResult(w http.ResponseWriter, key telephony.CallKey, status string) {
	writeJSON(w, http.StatusOK, map[string]any{
		"result":  status,
		"call_id": key.ID,
		"node":    key.Node,
	})
}

func writeControlError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, telephony.ErrInvalidArgument):
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
	case errors.Is(err, telephony.ErrCallNotFound):
		writeError(w, http.StatusNotFound, "CALL_NOT_FOUND", err.Error(), requestID(r.Context()))
	case errors.Is(err, telephony.ErrCallNotActive):
		writeError(w, http.StatusConflict, "CALL_NOT_ACTIVE", err.Error(), requestID(r.Context()))
	case errors.Is(err, telephony.ErrDeviceBusy):
		writeError(w, http.StatusConflict, "DEVICE_BUSY", err.Error(), requestID(r.Context()))
	case errors.Is(err, telephony.ErrNodeUnavailable):
		writeError(w, http.StatusServiceUnavailable, "ESL_UNAVAILABLE", err.Error(), requestID(r.Context()))
	case errors.Is(err, telephony.ErrNodeAmbiguous):
		writeError(w, http.StatusConflict, "NODE_AMBIGUOUS", err.Error(), requestID(r.Context()))
	case errors.Is(err, telephony.ErrConnectBusy):
		writeError(w, http.StatusConflict, "CONNECT_BUSY", err.Error(), requestID(r.Context()))
	case errors.Is(err, telephony.ErrConnectUnavailable):
		writeError(w, http.StatusServiceUnavailable, "CONNECT_UNAVAILABLE", err.Error(), requestID(r.Context()))
	case errors.Is(err, telephony.ErrDomainNotConfigured):
		writeError(w, http.StatusBadRequest, "DOMAIN_NOT_CONFIGURED", err.Error(), requestID(r.Context()))
	case errors.Is(err, telephony.ErrCrossNodeTransfer):
		writeError(w, http.StatusConflict, "CROSS_NODE_TRANSFER_UNSUPPORTED", err.Error(), requestID(r.Context()))
	default:
		writeError(w, http.StatusBadGateway, "ESL_ERROR", err.Error(), requestID(r.Context()))
	}
}

func (s *Server) lookupCallKey(w http.ResponseWriter, r *http.Request) (telephony.CallKey, bool) {
	if s.calls == nil {
		writeError(w, http.StatusNotFound, "CALL_NOT_FOUND", "call not found", requestID(r.Context()))
		return telephony.CallKey{}, false
	}
	id := r.PathValue("call_id")
	if id == "" {
		id = r.PathValue("id")
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return telephony.CallKey{}, false
	}
	node := strings.TrimSpace(r.URL.Query().Get("node"))
	if node != "" {
		key := telephony.CallKey{Node: node, ID: id}
		if call, ok := s.calls.Get(key); !ok {
			writeError(w, http.StatusNotFound, "CALL_NOT_FOUND", "call not found", requestID(r.Context()))
			return telephony.CallKey{}, false
		} else if info := call.Snapshot(); info.Domain != domain {
			writeError(w, http.StatusNotFound, "CALL_NOT_FOUND", "call not found", requestID(r.Context()))
			return telephony.CallKey{}, false
		}
		return key, true
	}

	calls := s.calls.FindByID(domain, id)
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
