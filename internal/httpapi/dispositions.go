package httpapi

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/sjlit/opencc/internal/configstate"
	dispositionmodel "github.com/sjlit/opencc/internal/disposition"
	tenantdomain "github.com/sjlit/opencc/internal/domain"
	"github.com/sjlit/opencc/internal/queue"
	"github.com/sjlit/opencc/internal/timebase"
)

type dispositionCodeBody struct {
	QueueName   string `json:"queue_name"`
	Code        string `json:"code"`
	Label       string `json:"label"`
	RequireNote bool   `json:"require_note"`
	Enabled     *bool  `json:"enabled"`
	Sort        int    `json:"sort"`
	Revision    uint64 `json:"revision"`
}

type dispositionCodeResponse struct {
	ID          uint64    `json:"id"`
	Domain      string    `json:"domain"`
	QueueName   string    `json:"queue_name,omitempty"`
	Code        string    `json:"code"`
	Label       string    `json:"label"`
	RequireNote bool      `json:"require_note"`
	Enabled     bool      `json:"enabled"`
	Sort        int       `json:"sort"`
	Revision    uint64    `json:"revision"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

func dispositionCodeResponseFrom(code dispositionmodel.DispositionCode) dispositionCodeResponse {
	return dispositionCodeResponse{
		ID: code.ID, Domain: code.Domain, QueueName: code.QueueName, Code: code.Code, Label: code.Label,
		RequireNote: code.RequireNote, Enabled: code.Enabled, Sort: code.Sort, Revision: code.Revision,
		CreatedAt: timebase.In(code.CreatedAt), UpdatedAt: timebase.In(code.UpdatedAt),
	}
}

// wrapUpBody files the outcome of the agent's most recent call. Finish ends
// the wrap-up afterwards unless it is explicitly false.
type wrapUpBody struct {
	Code   string `json:"code"`
	Note   string `json:"note"`
	Finish *bool  `json:"finish"`
}

func (s *Server) handleDispositionCodes(w http.ResponseWriter, r *http.Request) {
	if !s.dispositionsReady(w, r) {
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	enabledOnly, err := queryBool(r, "enabled")
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	codes, err := s.dispositions.ListDispositionCodes(r.Context(), dispositionmodel.DispositionCodeFilter{
		Domain: domain, QueueName: strings.TrimSpace(r.URL.Query().Get("queue_name")), EnabledOnly: enabledOnly != nil && *enabledOnly,
	})
	if err != nil {
		s.writeDispositionError(w, r, err)
		return
	}
	items := make([]dispositionCodeResponse, 0, len(codes))
	for _, code := range codes {
		items = append(items, dispositionCodeResponseFrom(code))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

// handleOwnDispositionCodes lists the enabled codes an agent may pick for the
// wrap-up of a queue: the queue's own plus the domain-wide ones. Without an
// explicit queue_name the queue of the agent's current wrap-up (else latest
// call) is used.
func (s *Server) handleOwnDispositionCodes(w http.ResponseWriter, r *http.Request) {
	if !s.dispositionsReady(w, r) {
		return
	}
	principal, ok := s.requestPrincipal(w, r)
	if !ok {
		return
	}
	domain := tenantdomain.Normalize(principal.Domain)
	if domain == "" {
		writeError(w, http.StatusForbidden, "FORBIDDEN", "login account has no domain", requestID(r.Context()))
		return
	}
	queueName := strings.TrimSpace(r.URL.Query().Get("queue_name"))
	codes, err := s.dispositions.OwnDispositionCodes(r.Context(), domain, principal.UserID, queueName)
	if err != nil {
		s.writeDispositionError(w, r, err)
		return
	}
	items := make([]dispositionCodeResponse, 0, len(codes))
	for _, code := range codes {
		items = append(items, dispositionCodeResponseFrom(code))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

func (s *Server) handleDispositionCodeCreate(w http.ResponseWriter, r *http.Request) {
	if !s.dispositionsReady(w, r) {
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	var body dispositionCodeBody
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	enabled := true
	if body.Enabled != nil {
		enabled = *body.Enabled
	}
	code, err := s.dispositions.CreateDispositionCode(r.Context(), dispositionmodel.DispositionCode{
		Domain: domain, QueueName: strings.TrimSpace(body.QueueName), Code: body.Code, Label: body.Label,
		RequireNote: body.RequireNote, Enabled: enabled, Sort: body.Sort,
	})
	if err != nil {
		s.writeDispositionError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, dispositionCodeResponseFrom(*code))
}

func (s *Server) handleDispositionCodeUpdate(w http.ResponseWriter, r *http.Request) {
	if !s.dispositionsReady(w, r) {
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	var body dispositionCodeBody
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	if body.Revision == 0 {
		writeError(w, http.StatusBadRequest, "VERSION_REQUIRED", "revision is required", requestID(r.Context()))
		return
	}
	id, err := strconv.ParseUint(strings.TrimSpace(r.PathValue("id")), 10, 64)
	if err != nil || id == 0 {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid disposition code id", requestID(r.Context()))
		return
	}
	enabled := true
	if body.Enabled != nil {
		enabled = *body.Enabled
	}
	if err := s.dispositions.UpdateDispositionCode(r.Context(), dispositionmodel.DispositionCode{
		ID: id, Domain: domain, QueueName: strings.TrimSpace(body.QueueName), Code: body.Code, Label: body.Label,
		RequireNote: body.RequireNote, Enabled: enabled, Sort: body.Sort, Revision: body.Revision,
	}); err != nil {
		s.writeDispositionError(w, r, err)
		return
	}
	s.writeDispositionCode(w, r, domain, id)
}

func (s *Server) handleDispositionCodeDelete(w http.ResponseWriter, r *http.Request) {
	if !s.dispositionsReady(w, r) {
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	id, err := strconv.ParseUint(strings.TrimSpace(r.PathValue("id")), 10, 64)
	if err != nil || id == 0 {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid disposition code id", requestID(r.Context()))
		return
	}
	if err := s.dispositions.DeleteDispositionCode(r.Context(), domain, id); err != nil {
		s.writeDispositionError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, nil)
}

func (s *Server) writeDispositionCode(w http.ResponseWriter, r *http.Request, domain string, id uint64) {
	code, err := s.dispositions.GetDispositionCode(r.Context(), domain, id)
	if err != nil {
		s.writeDispositionError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, dispositionCodeResponseFrom(*code))
}

// handleOwnAgentWrapUp files a disposition for the agent's latest call and by
// default ends the wrap-up right away.
func (s *Server) handleOwnAgentWrapUp(w http.ResponseWriter, r *http.Request) {
	if !s.dispositionsReady(w, r) {
		return
	}
	principal, ok := s.requestPrincipal(w, r)
	if !ok {
		return
	}
	var body wrapUpBody
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	domain := tenantdomain.Normalize(principal.Domain)
	if domain == "" {
		writeError(w, http.StatusForbidden, "FORBIDDEN", "login account has no domain", requestID(r.Context()))
		return
	}
	finish := body.Finish == nil || *body.Finish
	result, agent, err := s.dispositions.SubmitWrapUp(r.Context(), domain, principal.UserID, body.Code, body.Note, finish)
	if err != nil {
		s.writeWrapUpError(w, r, err)
		return
	}
	s.writeWrapUpResult(w, result, agent)
}

// handleOwnAgentWrapUpDone ends the wrap-up without recording anything new.
func (s *Server) handleOwnAgentWrapUpDone(w http.ResponseWriter, r *http.Request) {
	if !s.dispositionsReady(w, r) {
		return
	}
	principal, ok := s.requestPrincipal(w, r)
	if !ok {
		return
	}
	domain := tenantdomain.Normalize(principal.Domain)
	if domain == "" {
		writeError(w, http.StatusForbidden, "FORBIDDEN", "login account has no domain", requestID(r.Context()))
		return
	}
	result, agent, err := s.dispositions.SubmitWrapUpDone(r.Context(), domain, principal.UserID)
	if err != nil {
		s.writeWrapUpError(w, r, err)
		return
	}
	s.writeWrapUpResult(w, result, agent)
}

func (s *Server) writeWrapUpResult(w http.ResponseWriter, result string, agent any) {
	payload := map[string]any{"result": result}
	if agent != nil {
		payload["agent"] = agent
	}
	writeJSON(w, http.StatusOK, payload)
}

func (s *Server) writeWrapUpError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, dispositionmodel.ErrAgentControlUnavailable):
		writeError(w, http.StatusServiceUnavailable, "DEVICE_CONTROL_UNAVAILABLE", err.Error(), requestID(r.Context()))
	case errors.Is(err, dispositionmodel.ErrAgentNotFound):
		writeError(w, http.StatusNotFound, "AGENT_NOT_FOUND", err.Error(), requestID(r.Context()))
	case errors.Is(err, dispositionmodel.ErrWrapUpNotActive):
		writeError(w, http.StatusConflict, "WRAPUP_NOT_ACTIVE", err.Error(), requestID(r.Context()))
	case errors.Is(err, dispositionmodel.ErrDispositionRequired):
		writeError(w, http.StatusBadRequest, "DISPOSITION_REQUIRED", err.Error(), requestID(r.Context()))
	case errors.Is(err, dispositionmodel.ErrDispositionNoteRequired):
		writeError(w, http.StatusBadRequest, "DISPOSITION_NOTE_REQUIRED", err.Error(), requestID(r.Context()))
	case errors.Is(err, dispositionmodel.ErrDispositionCodeInvalid):
		writeError(w, http.StatusBadRequest, "DISPOSITION_CODE_INVALID", err.Error(), requestID(r.Context()))
	case errors.Is(err, dispositionmodel.ErrNoteTooLong):
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
	default:
		s.writeDispositionError(w, r, err)
	}
}

func (s *Server) dispositionsReady(w http.ResponseWriter, r *http.Request) bool {
	if s.dispositions == nil {
		writeError(w, http.StatusServiceUnavailable, "DISPOSITION_STORE_UNAVAILABLE", "disposition store is not configured", requestID(r.Context()))
		return false
	}
	return true
}

func (s *Server) writeDispositionError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, dispositionmodel.ErrCodeNotFound), errors.Is(err, dispositionmodel.ErrNotFound):
		writeError(w, http.StatusNotFound, "DISPOSITION_CODE_NOT_FOUND", err.Error(), requestID(r.Context()))
	case errors.Is(err, dispositionmodel.ErrCodeExists):
		writeError(w, http.StatusConflict, "DISPOSITION_CODE_EXISTS", "disposition code already exists", requestID(r.Context()))
	case errors.Is(err, dispositionmodel.ErrCodeInvalid), errors.Is(err, dispositionmodel.ErrInvalid):
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
	case errors.Is(err, queue.ErrQueueNotFound):
		writeError(w, http.StatusBadRequest, "QUEUE_NOT_FOUND", "queue does not exist in this domain", requestID(r.Context()))
	case errors.Is(err, configstate.ErrRevisionConflict):
		writeError(w, http.StatusConflict, "CONFIG_REVISION_CONFLICT", "disposition code was modified by another request", requestID(r.Context()))
	case errors.Is(err, tenantdomain.ErrNotFound):
		writeError(w, http.StatusNotFound, "DOMAIN_NOT_FOUND", err.Error(), requestID(r.Context()))
	default:
		s.logger.Error("disposition operation failed", "error", err, "request_id", requestID(r.Context()))
		writeError(w, http.StatusInternalServerError, "DISPOSITION_STORE_ERROR", "disposition operation failed", requestID(r.Context()))
	}
}
