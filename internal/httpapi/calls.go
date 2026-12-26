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
	Target       string `json:"target"`
	TargetDomain string `json:"target_domain"`
	Context      string `json:"context"`
	TransferMode string `json:"transfer_mode"`
	SourceLegID  string `json:"source_leg_id"`
}

// dtmfRequestBody is shared by the call, device and self-service DTMF routes.
// target says who hears the digits: "peer" of the addressed leg (default) or
// the leg itself ("self").
type dtmfRequestBody struct {
	Digits     string `json:"digits"`
	DurationMS int    `json:"duration_ms"`
	Target     string `json:"target"`
}

func (b dtmfRequestBody) request() telephony.DTMFRequest {
	return telephony.DTMFRequest{Digits: b.Digits, DurationMS: b.DurationMS, Target: b.Target}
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
	result, err := s.service.Transfer(r.Context(), key, telephony.TransferRequest{
		Target:       req.Target,
		TargetDomain: targetDomain,
		Context:      req.Context,
		TransferMode: req.TransferMode,
		SourceLegID:  req.SourceLegID,
	})
	if err != nil {
		writeControlError(w, r, err)
		return
	}
	payload := map[string]any{
		"result":  "transfer_requested",
		"call_id": key.ID,
		"node":    key.Node,
	}
	if result.SourceLegID != "" {
		payload["source_leg_id"] = result.SourceLegID
	}
	if result.AnchorLegID != "" {
		payload["anchor_leg_id"] = result.AnchorLegID
	}
	if result.ReplaceLegID != "" {
		payload["replace_leg_id"] = result.ReplaceLegID
	}
	if result.TargetLegID != "" {
		payload["target_leg_id"] = result.TargetLegID
	}
	if result.ConnectID != "" {
		payload["connect_id"] = result.ConnectID
	}
	writeJSON(w, http.StatusOK, payload)
}

func (s *Server) handleLegHold(w http.ResponseWriter, r *http.Request) {
	s.handleLegControl(w, r, "hold_requested", s.service != nil, func(ctx context.Context, key telephony.CallKey, legID string) error {
		return s.service.HoldLeg(ctx, key, legID)
	})
}

func (s *Server) handleLegUnhold(w http.ResponseWriter, r *http.Request) {
	s.handleLegControl(w, r, "unhold_requested", s.service != nil, func(ctx context.Context, key telephony.CallKey, legID string) error {
		return s.service.UnholdLeg(ctx, key, legID)
	})
}

func (s *Server) handleLegMute(w http.ResponseWriter, r *http.Request) {
	s.handleLegControl(w, r, "mute_requested", s.service != nil, func(ctx context.Context, key telephony.CallKey, legID string) error {
		return s.service.MuteLeg(ctx, key, legID)
	})
}

func (s *Server) handleLegUnmute(w http.ResponseWriter, r *http.Request) {
	s.handleLegControl(w, r, "unmute_requested", s.service != nil, func(ctx context.Context, key telephony.CallKey, legID string) error {
		return s.service.UnmuteLeg(ctx, key, legID)
	})
}

func (s *Server) handleLegDTMF(w http.ResponseWriter, r *http.Request) {
	var body dtmfRequestBody
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	req := body.request()
	s.handleLegControl(w, r, "dtmf_sent", s.service != nil, func(ctx context.Context, key telephony.CallKey, legID string) error {
		return s.service.SendDTMFLeg(ctx, key, legID, req)
	})
}

func (s *Server) handleLegControl(
	w http.ResponseWriter,
	r *http.Request,
	status string,
	available bool,
	action func(context.Context, telephony.CallKey, string) error,
) {
	if !available {
		writeControlError(w, r, telephony.ErrNodeUnavailable)
		return
	}
	key, ok := s.lookupCallKey(w, r)
	if !ok {
		return
	}
	legID := strings.TrimSpace(r.PathValue("leg_id"))
	if err := action(r.Context(), key, legID); err != nil {
		writeControlError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"result":  status,
		"call_id": key.ID,
		"node":    key.Node,
		"leg_id":  legID,
	})
}

func writeControlResult(w http.ResponseWriter, key telephony.CallKey, status string) {
	writeJSON(w, http.StatusOK, map[string]any{
		"result":  status,
		"call_id": key.ID,
		"node":    key.Node,
	})
}

func writeCommonControlError(w http.ResponseWriter, r *http.Request, err error) bool {
	switch {
	case errors.Is(err, telephony.ErrInvalidArgument):
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
	case errors.Is(err, telephony.ErrCallNotFound):
		writeError(w, http.StatusNotFound, "CALL_NOT_FOUND", err.Error(), requestID(r.Context()))
	case errors.Is(err, telephony.ErrLegNotFound):
		writeError(w, http.StatusNotFound, "LEG_NOT_FOUND", err.Error(), requestID(r.Context()))
	case errors.Is(err, telephony.ErrLegNotActive):
		writeError(w, http.StatusConflict, "LEG_NOT_ACTIVE", err.Error(), requestID(r.Context()))
	case errors.Is(err, telephony.ErrCallNotActive):
		writeError(w, http.StatusConflict, "CALL_NOT_ACTIVE", err.Error(), requestID(r.Context()))
	case errors.Is(err, telephony.ErrCallNotBridged):
		writeError(w, http.StatusConflict, "CALL_NOT_BRIDGED", err.Error(), requestID(r.Context()))
	case errors.Is(err, telephony.ErrDeviceStateChanged):
		writeError(w, http.StatusConflict, "DEVICE_STATE_CHANGED", err.Error(), requestID(r.Context()))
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
	case errors.Is(err, telephony.ErrCrossDomainTransfer):
		writeError(w, http.StatusForbidden, "CROSS_DOMAIN_FORBIDDEN", err.Error(), requestID(r.Context()))
	case errors.Is(err, telephony.ErrCrossNodeTransfer):
		writeError(w, http.StatusConflict, "CROSS_NODE_TRANSFER_UNSUPPORTED", err.Error(), requestID(r.Context()))
	case errors.Is(err, telephony.ErrDomainNotConfigured):
		writeError(w, http.StatusBadRequest, "DOMAIN_NOT_CONFIGURED", err.Error(), requestID(r.Context()))
	default:
		return false
	}
	return true
}

func writeControlError(w http.ResponseWriter, r *http.Request, err error) {
	if writeCommonControlError(w, r, err) {
		return
	}
	writeError(w, http.StatusBadGateway, "ESL_ERROR", err.Error(), requestID(r.Context()))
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
