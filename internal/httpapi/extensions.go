package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/sjlit/opencc/internal/telephony"
)

type extensionActionResponse struct {
	Status    string `json:"status"`
	Extension string `json:"extension"`
	Domain    string `json:"domain,omitempty"`
	CallID    string `json:"call_id,omitempty"`
	Node      string `json:"node,omitempty"`
	ConnectID string `json:"connect_id,omitempty"`
}

func (s *Server) handleExtension(w http.ResponseWriter, r *http.Request) {
	if s.extensions == nil {
		writeError(w, http.StatusServiceUnavailable, "EXTENSION_CONTROL_UNAVAILABLE", "extension control is not configured", requestID(r.Context()))
		return
	}
	domain, extension, ok := s.extensionTarget(w, r)
	if !ok {
		return
	}
	info, err := s.extensions.Extension(r.Context(), domain, extension)
	if err != nil {
		writeExtensionError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) handleAgents(w http.ResponseWriter, r *http.Request) {
	if s.extensions == nil {
		writeError(w, http.StatusServiceUnavailable, "EXTENSION_CONTROL_UNAVAILABLE", "extension control is not configured", requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	agents, err := s.extensions.Agents(r.Context(), domain)
	if err != nil {
		writeExtensionError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"agents": agents})
}

func (s *Server) handleExtensionAgentLogin(w http.ResponseWriter, r *http.Request) {
	s.handleAgentAction(w, r, "agent_logged_in", func(ctx context.Context, domain, extension string) (telephony.AgentInfo, error) {
		return s.extensions.AgentLogin(ctx, domain, extension)
	})
}

func (s *Server) handleExtensionAgentLogout(w http.ResponseWriter, r *http.Request) {
	s.handleAgentAction(w, r, "agent_logged_out", func(ctx context.Context, domain, extension string) (telephony.AgentInfo, error) {
		return s.extensions.AgentLogout(ctx, domain, extension)
	})
}

func (s *Server) handleExtensionAgentPause(w http.ResponseWriter, r *http.Request) {
	reason := strings.TrimSpace(r.URL.Query().Get("reason"))
	s.handleAgentAction(w, r, "agent_paused", func(ctx context.Context, domain, extension string) (telephony.AgentInfo, error) {
		return s.extensions.AgentPause(ctx, domain, extension, reason)
	})
}

func (s *Server) handleExtensionAgentResume(w http.ResponseWriter, r *http.Request) {
	s.handleAgentAction(w, r, "agent_resumed", func(ctx context.Context, domain, extension string) (telephony.AgentInfo, error) {
		return s.extensions.AgentResume(ctx, domain, extension)
	})
}

func (s *Server) handleAgentAction(w http.ResponseWriter, r *http.Request, status string, action func(context.Context, string, string) (telephony.AgentInfo, error)) {
	if s.extensions == nil {
		writeError(w, http.StatusServiceUnavailable, "EXTENSION_CONTROL_UNAVAILABLE", "extension control is not configured", requestID(r.Context()))
		return
	}
	domain, extension, ok := s.extensionTarget(w, r)
	if !ok {
		return
	}
	info, err := action(r.Context(), domain, extension)
	if err != nil {
		writeExtensionError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status": status,
		"agent":  info,
	})
}

func (s *Server) handleExtensionAnswer(w http.ResponseWriter, r *http.Request) {
	s.handleExtensionAction(w, r, "answer_requested", func(ctx context.Context, domain, extension string) (telephony.ExtensionResult, error) {
		return s.extensions.AnswerExtension(ctx, domain, extension)
	})
}

func (s *Server) handleExtensionHangup(w http.ResponseWriter, r *http.Request) {
	cause := strings.TrimSpace(r.URL.Query().Get("cause"))
	s.handleExtensionAction(w, r, "hangup_requested", func(ctx context.Context, domain, extension string) (telephony.ExtensionResult, error) {
		return s.extensions.HangupExtension(ctx, domain, extension, cause)
	})
}

func (s *Server) handleExtensionTransfer(w http.ResponseWriter, r *http.Request) {
	if s.extensions == nil {
		writeError(w, http.StatusServiceUnavailable, "EXTENSION_CONTROL_UNAVAILABLE", "extension control is not configured", requestID(r.Context()))
		return
	}
	var req transferRequestBody
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	domain, extension, ok := s.extensionTarget(w, r)
	if !ok {
		return
	}
	targetDomain, ok := s.targetDomain(w, r, req.TargetDomain)
	if !ok {
		return
	}
	result, err := s.extensions.TransferExtension(r.Context(), domain, extension, telephony.TransferRequest{
		Target:       req.Target,
		TargetDomain: targetDomain,
		Context:      req.Context,
		Mode:         req.Mode,
	})
	if err != nil {
		writeExtensionError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, extensionActionResponse{
		Status:    "transfer_requested",
		Extension: result.Extension,
		Domain:    result.Domain,
		CallID:    result.CallID,
		Node:      result.Node,
		ConnectID: result.ConnectID,
	})
}

func (s *Server) handleExtensionHold(w http.ResponseWriter, r *http.Request) {
	s.handleExtensionAction(w, r, "hold_requested", func(ctx context.Context, domain, extension string) (telephony.ExtensionResult, error) {
		return s.extensions.HoldExtension(ctx, domain, extension)
	})
}

func (s *Server) handleExtensionUnhold(w http.ResponseWriter, r *http.Request) {
	s.handleExtensionAction(w, r, "unhold_requested", func(ctx context.Context, domain, extension string) (telephony.ExtensionResult, error) {
		return s.extensions.UnholdExtension(ctx, domain, extension)
	})
}

func (s *Server) handleExtensionMute(w http.ResponseWriter, r *http.Request) {
	s.handleExtensionAction(w, r, "mute_requested", func(ctx context.Context, domain, extension string) (telephony.ExtensionResult, error) {
		return s.extensions.MuteExtension(ctx, domain, extension)
	})
}

func (s *Server) handleExtensionUnmute(w http.ResponseWriter, r *http.Request) {
	s.handleExtensionAction(w, r, "unmute_requested", func(ctx context.Context, domain, extension string) (telephony.ExtensionResult, error) {
		return s.extensions.UnmuteExtension(ctx, domain, extension)
	})
}

func (s *Server) handleExtensionAction(w http.ResponseWriter, r *http.Request, status string, action func(context.Context, string, string) (telephony.ExtensionResult, error)) {
	if s.extensions == nil {
		writeError(w, http.StatusServiceUnavailable, "EXTENSION_CONTROL_UNAVAILABLE", "extension control is not configured", requestID(r.Context()))
		return
	}
	domain, extension, ok := s.extensionTarget(w, r)
	if !ok {
		return
	}
	result, err := action(r.Context(), domain, extension)
	if err != nil {
		writeExtensionError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, extensionActionResponse{
		Status:    status,
		Extension: result.Extension,
		Domain:    result.Domain,
		CallID:    result.CallID,
		Node:      result.Node,
	})
}

func (s *Server) extensionTarget(w http.ResponseWriter, r *http.Request) (string, string, bool) {
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return "", "", false
	}
	extension := strings.TrimSpace(r.PathValue("ext"))
	if extension == "" {
		extension, ok = s.requestExtension(w, r)
		if !ok {
			return "", "", false
		}
	}
	return domain, extension, true
}

func (s *Server) handleOwnExtension(w http.ResponseWriter, r *http.Request) {
	s.handleExtension(w, r)
}

func (s *Server) handleOwnExtensionAnswer(w http.ResponseWriter, r *http.Request) {
	s.handleExtensionAnswer(w, r)
}

func (s *Server) handleOwnExtensionHangup(w http.ResponseWriter, r *http.Request) {
	s.handleExtensionHangup(w, r)
}

func (s *Server) handleOwnExtensionTransfer(w http.ResponseWriter, r *http.Request) {
	s.handleExtensionTransfer(w, r)
}

func (s *Server) handleOwnExtensionHold(w http.ResponseWriter, r *http.Request) {
	s.handleExtensionHold(w, r)
}

func (s *Server) handleOwnExtensionUnhold(w http.ResponseWriter, r *http.Request) {
	s.handleExtensionUnhold(w, r)
}

func (s *Server) handleOwnExtensionMute(w http.ResponseWriter, r *http.Request) {
	s.handleExtensionMute(w, r)
}

func (s *Server) handleOwnExtensionUnmute(w http.ResponseWriter, r *http.Request) {
	s.handleExtensionUnmute(w, r)
}

func (s *Server) handleOwnAgentLogin(w http.ResponseWriter, r *http.Request) {
	s.handleExtensionAgentLogin(w, r)
}

func (s *Server) handleOwnAgentLogout(w http.ResponseWriter, r *http.Request) {
	s.handleExtensionAgentLogout(w, r)
}

func (s *Server) handleOwnAgentPause(w http.ResponseWriter, r *http.Request) {
	s.handleExtensionAgentPause(w, r)
}

func (s *Server) handleOwnAgentResume(w http.ResponseWriter, r *http.Request) {
	s.handleExtensionAgentResume(w, r)
}

func writeExtensionError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, telephony.ErrInvalidArgument):
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
	case errors.Is(err, telephony.ErrNoActiveCall):
		writeError(w, http.StatusConflict, "EXTENSION_IDLE", err.Error(), requestID(r.Context()))
	case errors.Is(err, telephony.ErrExtensionBusy):
		writeError(w, http.StatusConflict, "EXTENSION_BUSY", err.Error(), requestID(r.Context()))
	case errors.Is(err, telephony.ErrAgentBusy):
		writeError(w, http.StatusConflict, "AGENT_BUSY", err.Error(), requestID(r.Context()))
	case errors.Is(err, telephony.ErrAgentNotLoggedIn):
		writeError(w, http.StatusConflict, "AGENT_NOT_LOGGED_IN", err.Error(), requestID(r.Context()))
	case errors.Is(err, telephony.ErrAgentNotFound):
		writeError(w, http.StatusNotFound, "AGENT_NOT_FOUND", err.Error(), requestID(r.Context()))
	case errors.Is(err, telephony.ErrAgentPaused):
		writeError(w, http.StatusConflict, "AGENT_PAUSED", err.Error(), requestID(r.Context()))
	case errors.Is(err, telephony.ErrAgentCooldown), errors.Is(err, telephony.ErrAgentWrapUp):
		writeError(w, http.StatusConflict, "AGENT_NOT_AVAILABLE", err.Error(), requestID(r.Context()))
	case errors.Is(err, telephony.ErrCallNotActive):
		writeError(w, http.StatusConflict, "CALL_NOT_ACTIVE", err.Error(), requestID(r.Context()))
	case errors.Is(err, telephony.ErrCallNotFound):
		writeError(w, http.StatusNotFound, "CALL_NOT_FOUND", err.Error(), requestID(r.Context()))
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
