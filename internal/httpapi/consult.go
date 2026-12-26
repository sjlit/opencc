package httpapi

import (
	"context"
	"net/http"
	"time"

	"github.com/sjlit/opencc/internal/telephony"
)

type consultStartBody struct {
	Target         string `json:"target"`
	TargetDomain   string `json:"target_domain"`
	TimeoutSeconds int    `json:"timeout_seconds"`
}

func (s *Server) handleOwnDeviceConsultStart(w http.ResponseWriter, r *http.Request) {
	if s.deviceControl == nil {
		writeError(w, http.StatusServiceUnavailable, "DEVICE_CONTROL_UNAVAILABLE", "device control is not configured", requestID(r.Context()))
		return
	}
	var body consultStartBody
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	if body.TimeoutSeconds < 0 {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "timeout_seconds must be >= 0", requestID(r.Context()))
		return
	}
	domain, number, ok := s.ownDevice(w, r)
	if !ok {
		return
	}
	view, err := s.deviceControl.StartConsult(r.Context(), domain, number, telephony.ConsultRequest{
		Target:       body.Target,
		TargetDomain: body.TargetDomain,
		Timeout:      time.Duration(body.TimeoutSeconds) * time.Second,
	})
	if err != nil {
		s.writeDeviceControlError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": "consult_started", "consult": view})
}

func (s *Server) handleOwnDeviceConsultComplete(w http.ResponseWriter, r *http.Request) {
	s.handleOwnConsultAction(w, r, "consult_completing", func(ctx context.Context, domain, number string) (telephony.ConsultView, error) {
		return s.deviceControl.CompleteConsult(ctx, domain, number)
	})
}

func (s *Server) handleOwnDeviceConsultCancel(w http.ResponseWriter, r *http.Request) {
	s.handleOwnConsultAction(w, r, "consult_canceling", func(ctx context.Context, domain, number string) (telephony.ConsultView, error) {
		return s.deviceControl.CancelConsult(ctx, domain, number)
	})
}

func (s *Server) handleOwnConsultAction(w http.ResponseWriter, r *http.Request, result string, action func(context.Context, string, string) (telephony.ConsultView, error)) {
	if s.deviceControl == nil {
		writeError(w, http.StatusServiceUnavailable, "DEVICE_CONTROL_UNAVAILABLE", "device control is not configured", requestID(r.Context()))
		return
	}
	domain, number, ok := s.ownDevice(w, r)
	if !ok {
		return
	}
	view, err := action(r.Context(), domain, number)
	if err != nil {
		s.writeDeviceControlError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": result, "consult": view})
}

func (s *Server) handleOwnDeviceConsult(w http.ResponseWriter, r *http.Request) {
	if s.deviceControl == nil {
		writeError(w, http.StatusServiceUnavailable, "DEVICE_CONTROL_UNAVAILABLE", "device control is not configured", requestID(r.Context()))
		return
	}
	domain, number, ok := s.ownDevice(w, r)
	if !ok {
		return
	}
	view, err := s.deviceControl.GetConsult(r.Context(), domain, number)
	if err != nil {
		s.writeDeviceControlError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"consult": view})
}
