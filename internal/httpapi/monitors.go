package httpapi

import (
	"errors"
	"net/http"
	"strings"
	"time"

	telapi "github.com/sjlit/opencc/internal/telephony/api"
	teldomain "github.com/sjlit/opencc/internal/telephony/domain"
	teltypes "github.com/sjlit/opencc/internal/telephony/types"

	"github.com/sjlit/opencc/internal/monitorservice"
	"github.com/sjlit/opencc/internal/routing"
)

const (
	defaultMonitorTimeout = 30
	maxMonitorTimeout     = 120
)

type monitorCreateBody struct {
	SupervisorDeviceNumber string `json:"supervisor_device_number"`
	TargetCallID           string `json:"target_call_id"`
	TargetDeviceNumber     string `json:"target_device_number"`
	Node                   string `json:"node"`
	Mode                   string `json:"mode"`
	WhisperSide            string `json:"whisper_side"`
	DTMFControl            *bool  `json:"dtmf_control"`
	TimeoutSeconds         int    `json:"timeout_seconds"`
}

type monitorModeBody struct {
	Mode        string `json:"mode"`
	WhisperSide string `json:"whisper_side"`
}

func (s *Server) handleMonitors(w http.ResponseWriter, r *http.Request) {
	if s.monitors == nil {
		writeError(w, http.StatusServiceUnavailable, "MONITOR_UNAVAILABLE", "monitor control is not configured", requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	stateParam := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("state")))
	all := false
	switch stateParam {
	case "", "active":
	case "all":
		all = true
	default:
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "state must be active or all", requestID(r.Context()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"monitors": s.monitors.List(r.Context(), domain, all)})
}

func (s *Server) handleMonitorCreate(w http.ResponseWriter, r *http.Request) {
	s.createMonitor(w, r, "")
}

func (s *Server) monitorCreateHandler(mode telapi.MonitorMode) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.createMonitor(w, r, mode)
	}
}

func (s *Server) createMonitor(w http.ResponseWriter, r *http.Request, forcedMode telapi.MonitorMode) {
	if s.monitors == nil {
		writeError(w, http.StatusServiceUnavailable, "MONITOR_UNAVAILABLE", "monitor control is not configured", requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	var body monitorCreateBody
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	principal, _ := s.requestPrincipal(w, r)
	if forcedMode != "" {
		body.Mode = string(forcedMode)
		if forcedMode != telapi.MonitorWhisper {
			body.WhisperSide = ""
		}
	}
	req, err := monitorRequestFromBody(domain, principal.PrimaryDeviceNumber, body)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	state, err := s.monitors.Start(r.Context(), req)
	if err != nil {
		s.writeMonitorError(w, r, err)
		return
	}
	s.logger.Info("monitor requested via api",
		"request_id", requestID(r.Context()),
		"monitor_id", state.ID,
		"domain", state.Domain,
		"node", state.Node,
		"supervisor", state.SupervisorDeviceNumber,
		"target_call_id", state.TargetCallID,
		"target_leg", state.TargetLegID,
		"mode", state.Mode,
		"remote_addr", r.RemoteAddr,
	)
	writeJSON(w, http.StatusAccepted, map[string]any{
		"result":  "monitor_requested",
		"monitor": state,
	})
}

func (s *Server) handleMonitor(w http.ResponseWriter, r *http.Request) {
	if s.monitors == nil {
		writeError(w, http.StatusServiceUnavailable, "MONITOR_UNAVAILABLE", "monitor control is not configured", requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	state, err := s.monitors.Get(r.Context(), domain, r.PathValue("id"))
	if err != nil {
		s.writeMonitorError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, state)
}

func (s *Server) handleMonitorStop(w http.ResponseWriter, r *http.Request) {
	if s.monitors == nil {
		writeError(w, http.StatusServiceUnavailable, "MONITOR_UNAVAILABLE", "monitor control is not configured", requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if err := s.monitors.Stop(r.Context(), domain, id); err != nil {
		s.writeMonitorError(w, r, err)
		return
	}
	s.logger.Info("monitor stopped via api",
		"request_id", requestID(r.Context()),
		"monitor_id", id,
		"domain", domain,
		"remote_addr", r.RemoteAddr,
	)
	writeJSON(w, http.StatusOK, map[string]any{
		"result":     "monitor_stopped",
		"monitor_id": id,
	})
}

func (s *Server) handleMonitorMode(w http.ResponseWriter, r *http.Request) {
	s.changeMonitorMode(w, r, "")
}

func (s *Server) monitorModeHandler(mode telapi.MonitorMode) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.changeMonitorMode(w, r, mode)
	}
}

func (s *Server) changeMonitorMode(w http.ResponseWriter, r *http.Request, forcedMode telapi.MonitorMode) {
	if s.monitors == nil {
		writeError(w, http.StatusServiceUnavailable, "MONITOR_UNAVAILABLE", "monitor control is not configured", requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	var body monitorModeBody
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	if forcedMode != "" {
		body.Mode = string(forcedMode)
		if forcedMode != telapi.MonitorWhisper {
			body.WhisperSide = ""
		}
	}
	if strings.TrimSpace(body.Mode) == "" {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "mode is required", requestID(r.Context()))
		return
	}
	mode, whisperTo, err := parseMonitorMode(body.Mode, body.WhisperSide)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	state, err := s.monitors.SetMode(r.Context(), domain, strings.TrimSpace(r.PathValue("id")), mode, whisperTo)
	if err != nil {
		s.writeMonitorError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"result":       "mode_changed",
		"monitor_id":   state.ID,
		"mode":         state.Mode,
		"whisper_side": state.WhisperTo,
		"monitor":      state,
	})
}

func monitorRequestFromBody(domain, defaultSupervisor string, body monitorCreateBody) (telapi.MonitorRequest, error) {
	supervisor := strings.TrimSpace(body.SupervisorDeviceNumber)
	if supervisor == "" {
		supervisor = strings.TrimSpace(defaultSupervisor)
	}
	req := telapi.MonitorRequest{
		Domain:                 domain,
		SupervisorDeviceNumber: supervisor,
		TargetCallID:           strings.TrimSpace(body.TargetCallID),
		TargetDeviceNumber:     strings.TrimSpace(body.TargetDeviceNumber),
		Node:                   strings.TrimSpace(body.Node),
		DTMFControl:            true,
	}
	if req.SupervisorDeviceNumber == "" {
		return req, errors.New("supervisor_device_number is required")
	}
	if strings.ContainsAny(req.SupervisorDeviceNumber, " \t\r\n") {
		return req, errors.New("invalid supervisor_device_number")
	}
	if (req.TargetCallID == "") == (req.TargetDeviceNumber == "") {
		return req, errors.New("exactly one of target_call_id or target_device_number is required")
	}
	if req.Node != "" && req.TargetDeviceNumber != "" {
		return req, errors.New("node is only valid with target_call_id")
	}
	if body.DTMFControl != nil {
		req.DTMFControl = *body.DTMFControl
	}
	timeout := body.TimeoutSeconds
	if timeout == 0 {
		timeout = defaultMonitorTimeout
	}
	if timeout < 5 || timeout > maxMonitorTimeout {
		return req, errors.New("timeout_seconds must be between 5 and 120 seconds")
	}
	req.Timeout = time.Duration(timeout) * time.Second
	mode, whisperTo, err := parseMonitorMode(body.Mode, body.WhisperSide)
	if err != nil {
		return req, err
	}
	req.Mode = mode
	req.WhisperTo = whisperTo
	return req, nil
}

func parseMonitorMode(rawMode, rawWhisper string) (telapi.MonitorMode, telapi.WhisperTarget, error) {
	mode := telapi.MonitorMode(strings.ToLower(strings.TrimSpace(rawMode)))
	switch mode {
	case "":
		mode = telapi.MonitorListen
	case telapi.MonitorListen, telapi.MonitorWhisper, telapi.MonitorBarge:
	default:
		return "", "", errors.New("mode must be listen, whisper or barge")
	}
	whisperTo := telapi.WhisperTarget(strings.ToLower(strings.TrimSpace(rawWhisper)))
	if mode == telapi.MonitorWhisper {
		if whisperTo == "" {
			whisperTo = telapi.WhisperTargetTarget
		}
		switch whisperTo {
		case telapi.WhisperTargetTarget, telapi.WhisperTargetPeer:
		default:
			return "", "", errors.New("whisper_side must be target or peer")
		}
		return mode, whisperTo, nil
	}
	if whisperTo != "" && whisperTo != telapi.WhisperTargetTarget {
		return "", "", errors.New("whisper_side requires whisper mode")
	}
	return mode, "", nil
}

func (s *Server) writeMonitorError(w http.ResponseWriter, r *http.Request, err error) {
	var deviceErr *monitorservice.DeviceLookupError
	if errors.As(err, &deviceErr) {
		s.writeDeviceError(w, r, deviceErr.Err)
		return
	}
	switch {
	case errors.Is(err, monitorservice.ErrDevicesUnavailable):
		writeError(w, http.StatusServiceUnavailable, "MONITOR_UNAVAILABLE", err.Error(), requestID(r.Context()))
	case errors.Is(err, routing.ErrDeviceNotFound):
		writeError(w, http.StatusNotFound, "SUPERVISOR_NOT_FOUND", "supervisor device not found", requestID(r.Context()))
	case errors.Is(err, monitorservice.ErrSupervisorDisabled):
		writeError(w, http.StatusConflict, "SUPERVISOR_DISABLED", err.Error(), requestID(r.Context()))
	case errors.Is(err, teltypes.ErrInvalidArgument):
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
	case errors.Is(err, telapi.ErrMonitorNotFound):
		writeError(w, http.StatusNotFound, "MONITOR_NOT_FOUND", err.Error(), requestID(r.Context()))
	case errors.Is(err, telapi.ErrMonitorTargetNotFound):
		writeError(w, http.StatusNotFound, "TARGET_NOT_FOUND", err.Error(), requestID(r.Context()))
	case errors.Is(err, telapi.ErrMonitorTargetAmbiguous):
		writeError(w, http.StatusConflict, "TARGET_AMBIGUOUS", err.Error(), requestID(r.Context()))
	case errors.Is(err, telapi.ErrMonitorTargetNotActive):
		writeError(w, http.StatusConflict, "TARGET_NOT_ACTIVE", err.Error(), requestID(r.Context()))
	case errors.Is(err, telapi.ErrMonitorTargetNotBridged):
		writeError(w, http.StatusConflict, "CALL_NOT_MONITORABLE", err.Error(), requestID(r.Context()))
	case errors.Is(err, telapi.ErrMonitorTargetHeld):
		writeError(w, http.StatusConflict, "CALL_NOT_MONITORABLE", err.Error(), requestID(r.Context()))
	case errors.Is(err, telapi.ErrMonitorSupervisorBusy):
		writeError(w, http.StatusConflict, "SUPERVISOR_BUSY", err.Error(), requestID(r.Context()))
	case errors.Is(err, telapi.ErrMonitorSupervisorTarget):
		writeError(w, http.StatusConflict, "SUPERVISOR_IS_TARGET", err.Error(), requestID(r.Context()))
	case errors.Is(err, telapi.ErrMonitorCrossNode):
		writeError(w, http.StatusConflict, "CROSS_NODE_MONITOR_UNSUPPORTED", err.Error(), requestID(r.Context()))
	case errors.Is(err, telapi.ErrMonitorAlreadyActive):
		writeError(w, http.StatusConflict, "MONITOR_ALREADY_ACTIVE", err.Error(), requestID(r.Context()))
	case errors.Is(err, telapi.ErrMonitorNotActive):
		writeError(w, http.StatusConflict, "MONITOR_NOT_ACTIVE", err.Error(), requestID(r.Context()))
	case errors.Is(err, telapi.ErrMonitorDTMFDisabled):
		writeError(w, http.StatusConflict, "MONITOR_DTMF_DISABLED", err.Error(), requestID(r.Context()))
	case errors.Is(err, teldomain.ErrDomainNotConfigured):
		writeError(w, http.StatusBadRequest, "DOMAIN_NOT_CONFIGURED", err.Error(), requestID(r.Context()))
	case errors.Is(err, teltypes.ErrNodeUnavailable), errors.Is(err, telapi.ErrMonitorUnavailable):
		writeError(w, http.StatusServiceUnavailable, "MONITOR_UNAVAILABLE", err.Error(), requestID(r.Context()))
	default:
		writeError(w, http.StatusBadGateway, "ESL_ERROR", err.Error(), requestID(r.Context()))
	}
}
