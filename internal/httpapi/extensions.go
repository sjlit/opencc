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
	CallID    string `json:"call_id,omitempty"`
	Node      string `json:"node,omitempty"`
}

func (s *Server) handleExtension(w http.ResponseWriter, r *http.Request) {
	if s.extensions == nil {
		writeError(w, http.StatusServiceUnavailable, "EXTENSION_CONTROL_UNAVAILABLE", "extension control is not configured", requestID(r.Context()))
		return
	}
	info, err := s.extensions.Extension(r.Context(), r.PathValue("ext"))
	if err != nil {
		writeExtensionError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) handleExtensionAnswer(w http.ResponseWriter, r *http.Request) {
	s.handleExtensionAction(w, r, "answer_requested", func(ctx context.Context, extension string) (telephony.ExtensionResult, error) {
		return s.extensions.AnswerExtension(ctx, extension)
	})
}

func (s *Server) handleExtensionHangup(w http.ResponseWriter, r *http.Request) {
	cause := strings.TrimSpace(r.URL.Query().Get("cause"))
	s.handleExtensionAction(w, r, "hangup_requested", func(ctx context.Context, extension string) (telephony.ExtensionResult, error) {
		return s.extensions.HangupExtension(ctx, extension, cause)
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
	result, err := s.extensions.TransferExtension(r.Context(), r.PathValue("ext"), telephony.TransferRequest{
		Target:  req.Target,
		Context: req.Context,
	})
	if err != nil {
		writeExtensionError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, extensionActionResponse{
		Status:    "transfer_requested",
		Extension: result.Extension,
		CallID:    result.CallID,
		Node:      result.Node,
	})
}

func (s *Server) handleExtensionHold(w http.ResponseWriter, r *http.Request) {
	s.handleExtensionAction(w, r, "hold_requested", func(ctx context.Context, extension string) (telephony.ExtensionResult, error) {
		return s.extensions.HoldExtension(ctx, extension)
	})
}

func (s *Server) handleExtensionUnhold(w http.ResponseWriter, r *http.Request) {
	s.handleExtensionAction(w, r, "unhold_requested", func(ctx context.Context, extension string) (telephony.ExtensionResult, error) {
		return s.extensions.UnholdExtension(ctx, extension)
	})
}

func (s *Server) handleExtensionMute(w http.ResponseWriter, r *http.Request) {
	s.handleExtensionAction(w, r, "mute_requested", func(ctx context.Context, extension string) (telephony.ExtensionResult, error) {
		return s.extensions.MuteExtension(ctx, extension)
	})
}

func (s *Server) handleExtensionUnmute(w http.ResponseWriter, r *http.Request) {
	s.handleExtensionAction(w, r, "unmute_requested", func(ctx context.Context, extension string) (telephony.ExtensionResult, error) {
		return s.extensions.UnmuteExtension(ctx, extension)
	})
}

func (s *Server) handleExtensionAction(w http.ResponseWriter, r *http.Request, status string, action func(context.Context, string) (telephony.ExtensionResult, error)) {
	if s.extensions == nil {
		writeError(w, http.StatusServiceUnavailable, "EXTENSION_CONTROL_UNAVAILABLE", "extension control is not configured", requestID(r.Context()))
		return
	}
	result, err := action(r.Context(), r.PathValue("ext"))
	if err != nil {
		writeExtensionError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, extensionActionResponse{
		Status:    status,
		Extension: result.Extension,
		CallID:    result.CallID,
		Node:      result.Node,
	})
}

func writeExtensionError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, telephony.ErrInvalidArgument):
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
	case errors.Is(err, telephony.ErrNoActiveCall):
		writeError(w, http.StatusConflict, "EXTENSION_IDLE", err.Error(), requestID(r.Context()))
	case errors.Is(err, telephony.ErrExtensionBusy):
		writeError(w, http.StatusConflict, "EXTENSION_BUSY", err.Error(), requestID(r.Context()))
	case errors.Is(err, telephony.ErrCallNotActive):
		writeError(w, http.StatusConflict, "CALL_NOT_ACTIVE", err.Error(), requestID(r.Context()))
	case errors.Is(err, telephony.ErrCallNotFound):
		writeError(w, http.StatusNotFound, "CALL_NOT_FOUND", err.Error(), requestID(r.Context()))
	case errors.Is(err, telephony.ErrNodeUnavailable):
		writeError(w, http.StatusServiceUnavailable, "ESL_UNAVAILABLE", err.Error(), requestID(r.Context()))
	default:
		writeError(w, http.StatusBadGateway, "ESL_ERROR", err.Error(), requestID(r.Context()))
	}
}
