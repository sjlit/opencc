package httpapi

import (
	"context"
	"errors"
	cdrquery "github.com/sjlit/opencc/internal/cdr/query"
	dispositionmodel "github.com/sjlit/opencc/internal/disposition"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/sjlit/opencc/internal/auth"
	"github.com/sjlit/opencc/internal/configstate"
	tenantdomain "github.com/sjlit/opencc/internal/domain"
	"github.com/sjlit/opencc/internal/queue"
	"github.com/sjlit/opencc/internal/telephony"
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
	domain := telephony.NormalizeDomain(principal.Domain)
	if domain == "" {
		writeError(w, http.StatusForbidden, "FORBIDDEN", "login account has no domain", requestID(r.Context()))
		return
	}
	queueName := strings.TrimSpace(r.URL.Query().Get("queue_name"))
	if queueName == "" && s.calls != nil {
		if view, found := s.calls.Devices().AgentInfo(domain, principal.UserID); found {
			queueName = view.WrapUpQueueName
			if queueName == "" {
				queueName = view.LastQueueName
			}
		}
	}
	codes, err := s.dispositions.ListDispositionCodes(r.Context(), dispositionmodel.DispositionCodeFilter{
		Domain: domain, QueueName: queueName, EnabledOnly: true,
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
	code, err := s.dispositions.ListDispositionCodes(r.Context(), dispositionmodel.DispositionCodeFilter{Domain: domain})
	if err != nil {
		s.writeDispositionError(w, r, err)
		return
	}
	for _, item := range code {
		if item.ID == id {
			writeJSON(w, http.StatusOK, dispositionCodeResponseFrom(item))
			return
		}
	}
	s.writeDispositionError(w, r, dispositionmodel.ErrCodeNotFound)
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
	view, callID, node, queue, ok := s.ownWrapUpTarget(w, r, principal)
	if !ok {
		return
	}
	body.Code = strings.TrimSpace(body.Code)
	body.Note = strings.TrimSpace(body.Note)
	if len(body.Note) > 2000 {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "note must be at most 2000 bytes", requestID(r.Context()))
		return
	}
	label := ""
	if body.Code != "" || body.Note != "" {
		var ok bool
		if label, ok = s.validateDisposition(w, r, view.Domain, queue, body.Code, body.Note); !ok {
			return
		}
		if _, err := s.dispositions.UpsertCallDisposition(r.Context(), cdrquery.CallDisposition{
			Domain: view.Domain, Node: node, CallID: callID, UserID: principal.UserID,
			QueueName: queue, Code: body.Code, Label: label, Note: body.Note,
		}); err != nil {
			s.writeDispositionError(w, r, err)
			return
		}
	} else if s.queueRequiresDisposition(r.Context(), view.Domain, queue) {
		writeError(w, http.StatusBadRequest, "DISPOSITION_REQUIRED", "this queue requires a disposition code", requestID(r.Context()))
		return
	}
	finish := body.Finish == nil || *body.Finish
	if finish {
		s.finishOwnWrapUp(w, r, principal, view.Domain)
		return
	}
	s.writeOwnAgentView(w, principal, view.Domain, "wrap_up_recorded")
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
	view, callID, node, queue, ok := s.ownWrapUpTarget(w, r, principal)
	if !ok {
		return
	}
	if view.WrapUpCallID != "" && s.queueRequiresDisposition(r.Context(), view.Domain, queue) {
		_, err := s.dispositions.GetCallDisposition(r.Context(), view.Domain, node, callID)
		if errors.Is(err, dispositionmodel.ErrNotFound) {
			writeError(w, http.StatusBadRequest, "DISPOSITION_REQUIRED", "this queue requires a disposition code", requestID(r.Context()))
			return
		}
		if err != nil {
			s.writeDispositionError(w, r, err)
			return
		}
	}
	s.finishOwnWrapUp(w, r, principal, view.Domain)
}

// ownWrapUpTarget resolves the call a wrap-up submission belongs to: the call
// whose wrap-up is running, else the most recent call so the outcome can still
// be filed after the wrap-up timer expired.
func (s *Server) ownWrapUpTarget(
	w http.ResponseWriter, r *http.Request, principal auth.Principal,
) (view telephony.AgentView, callID, node, queue string, ok bool) {
	if s.calls == nil || s.deviceControl == nil {
		writeError(w, http.StatusServiceUnavailable, "DEVICE_CONTROL_UNAVAILABLE", "device control is not configured", requestID(r.Context()))
		return telephony.AgentView{}, "", "", "", false
	}
	domain := telephony.NormalizeDomain(principal.Domain)
	if domain == "" {
		writeError(w, http.StatusForbidden, "FORBIDDEN", "login account has no domain", requestID(r.Context()))
		return telephony.AgentView{}, "", "", "", false
	}
	current, found := s.calls.Devices().AgentInfo(domain, principal.UserID)
	if !found {
		writeError(w, http.StatusNotFound, "AGENT_NOT_FOUND", "agent state not found", requestID(r.Context()))
		return telephony.AgentView{}, "", "", "", false
	}
	if current.WrapUpCallID != "" {
		return current, current.WrapUpCallID, current.LastCallNode, current.WrapUpQueueName, true
	}
	if current.LastCallID == "" {
		writeError(w, http.StatusConflict, "WRAPUP_NOT_ACTIVE", "no recent call to file a disposition for", requestID(r.Context()))
		return telephony.AgentView{}, "", "", "", false
	}
	return current, current.LastCallID, current.LastCallNode, current.LastQueueName, true
}

// finishOwnWrapUp ends the wrap-up. It is idempotent: by the time a late
// disposition is filed the wrap-up timer may already have expired, and that is
// not an error for the agent.
func (s *Server) finishOwnWrapUp(
	w http.ResponseWriter, r *http.Request, principal auth.Principal, domain string,
) {
	if _, err := s.deviceControl.AgentFinishWrapUp(r.Context(), domain, principal.UserID); err != nil && !errors.Is(err, telephony.ErrAgentNotInWrapUp) {
		s.writeDeviceControlError(w, r, err)
		return
	}
	s.writeOwnAgentView(w, principal, domain, "wrap_up_finished")
}

func (s *Server) writeOwnAgentView(w http.ResponseWriter, principal auth.Principal, domain, result string) {
	if s.calls == nil {
		writeJSON(w, http.StatusOK, map[string]any{"result": result})
		return
	}
	view, _ := s.calls.Devices().AgentInfo(domain, principal.UserID)
	writeJSON(w, http.StatusOK, map[string]any{"result": result, "agent": view})
}

// validateDisposition checks a submitted code and note against the codes the
// queue offers. An empty code is allowed unless the queue requires one.
func (s *Server) validateDisposition(
	w http.ResponseWriter, r *http.Request, domain, queue, code, note string,
) (label string, ok bool) {
	if code == "" {
		if s.queueRequiresDisposition(r.Context(), domain, queue) {
			writeError(w, http.StatusBadRequest, "DISPOSITION_REQUIRED", "this queue requires a disposition code", requestID(r.Context()))
			return "", false
		}
		return "", true
	}
	codes, err := s.dispositions.ListDispositionCodes(r.Context(), dispositionmodel.DispositionCodeFilter{
		Domain: domain, QueueName: queue, EnabledOnly: true,
	})
	if err != nil {
		s.writeDispositionError(w, r, err)
		return "", false
	}
	for _, item := range codes {
		if item.Code != code {
			continue
		}
		if item.RequireNote && note == "" {
			writeError(w, http.StatusBadRequest, "DISPOSITION_NOTE_REQUIRED", "disposition code requires a note", requestID(r.Context()))
			return "", false
		}
		return item.Label, true
	}
	writeError(w, http.StatusBadRequest, "DISPOSITION_CODE_INVALID", "disposition code is not available for this queue", requestID(r.Context()))
	return "", false
}

func (s *Server) queueRequiresDisposition(ctx context.Context, domain, queue string) bool {
	if s.queues == nil || queue == "" {
		return false
	}
	def, err := s.queues.LoadQueue(ctx, domain, queue)
	if err != nil {
		return false
	}
	return def.DispositionRequired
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
