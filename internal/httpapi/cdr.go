package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/sjlit/opencc/internal/store"
)

const (
	defaultCDRPageSize = 50
	maxCDRPageSize     = 500
)

var cdrCallUUIDPattern = regexp.MustCompile(`^[A-Za-z0-9_.:@+-]{1,64}$`)

type cdrCallResponse struct {
	Node                  string    `json:"node"`
	CallID                string    `json:"call_id"`
	Domain                string    `json:"domain"`
	Direction             string    `json:"direction,omitempty"`
	Caller                string    `json:"caller,omitempty"`
	Callee                string    `json:"callee,omitempty"`
	CallerDeviceNumber    string    `json:"caller_device_number,omitempty"`
	LastAgentUserID       uint64    `json:"last_agent_user_id,omitempty"`
	LastAgentUsername     string    `json:"last_agent_username,omitempty"`
	LastAgentDeviceNumber string    `json:"last_agent_device_number,omitempty"`
	LastQueueName         string    `json:"last_queue_name,omitempty"`
	State                 string    `json:"state"`
	EndReason             string    `json:"end_reason,omitempty"`
	StartAt               string    `json:"started_at,omitempty"`
	AnswerAt              string    `json:"answered_at,omitempty"`
	FirstAgentAnswerAt    string    `json:"first_agent_answered_at,omitempty"`
	HangupAt              string    `json:"hangup_at,omitempty"`
	BillSeconds           int64     `json:"bill_seconds"`
	AgentTalkSeconds      int64     `json:"agent_talk_seconds"`
	QueueWaitSeconds      int64     `json:"queue_wait_seconds"`
	TransferCount         int       `json:"transfer_count"`
	HangupCause           string    `json:"hangup_cause,omitempty"`
	CreatedAt             time.Time `json:"created_at"`
	UpdatedAt             time.Time `json:"updated_at"`
}

type cdrLegResponse struct {
	Node           string    `json:"node"`
	CallID         string    `json:"call_id"`
	LegID          string    `json:"leg_id"`
	Domain         string    `json:"domain,omitempty"`
	DeviceNumber   string    `json:"device_number,omitempty"`
	UserID         uint64    `json:"user_id,omitempty"`
	LegRole        string    `json:"leg_role,omitempty"`
	TrunkName      string    `json:"trunk_name,omitempty"`
	GatewayName    string    `json:"gateway_name,omitempty"`
	Direction      string    `json:"direction,omitempty"`
	State          string    `json:"state"`
	QueueAttemptID string    `json:"queue_attempt_id,omitempty"`
	QueueName      string    `json:"queue_name,omitempty"`
	RecordingID    string    `json:"recording_id,omitempty"`
	Primary        bool      `json:"primary,omitempty"`
	StartAt        string    `json:"started_at,omitempty"`
	AnswerAt       string    `json:"answered_at,omitempty"`
	BridgedAt      string    `json:"bridged_at,omitempty"`
	HangupAt       string    `json:"hangup_at,omitempty"`
	BillSeconds    int64     `json:"bill_seconds"`
	HangupCause    string    `json:"hangup_cause,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

type cdrQueueAttemptResponse struct {
	ID                        string    `json:"id"`
	Domain                    string    `json:"domain"`
	Node                      string    `json:"node"`
	CallID                    string    `json:"call_id"`
	QueueName                 string    `json:"queue_name"`
	EnqueuedAt                string    `json:"enqueued_at,omitempty"`
	DequeuedAt                string    `json:"dequeued_at,omitempty"`
	WaitSeconds               int64     `json:"wait_seconds"`
	MaxWaitSeconds            int64     `json:"max_wait_seconds"`
	ServiceLevelTargetSeconds int64     `json:"service_level_target_seconds"`
	Result                    string    `json:"result"`
	AnsweredLegID             string    `json:"answered_leg_id,omitempty"`
	AnsweredDeviceNumber      string    `json:"answered_device_number,omitempty"`
	AnsweredUserID            uint64    `json:"answered_user_id,omitempty"`
	Finished                  bool      `json:"finished"`
	CreatedAt                 time.Time `json:"created_at"`
	UpdatedAt                 time.Time `json:"updated_at"`
}

type cdrFlowResponse struct {
	Node        string `json:"node"`
	RunID       string `json:"run_id,omitempty"`
	FlowID      string `json:"flow_id,omitempty"`
	FlowVersion int    `json:"flow_version,omitempty"`
	FlowNodeID  string `json:"flow_node_id"`
	Title       string `json:"title,omitempty"`
	Runnable    string `json:"runnable,omitempty"`
	Arguments   any    `json:"arguments,omitempty"`
	Result      string `json:"result,omitempty"`
	Error       string `json:"error,omitempty"`
	StartedAt   string `json:"started_at,omitempty"`
	EndedAt     string `json:"ended_at,omitempty"`
}

func (s *Server) handleCDRCalls(w http.ResponseWriter, r *http.Request) {
	if s.cdr == nil {
		writeCDRUnavailable(w, r)
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	limit, offset, err := parseCDRPagination(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	from, err := parseCDREpoch(r.URL.Query().Get("from"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "from: "+err.Error(), requestID(r.Context()))
		return
	}
	to, err := parseCDREpoch(r.URL.Query().Get("to"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "to: "+err.Error(), requestID(r.Context()))
		return
	}
	if from > 0 && to > 0 && from > to {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "from must not be after to", requestID(r.Context()))
		return
	}

	calls, total, err := s.cdr.ListCalls(r.Context(), store.CDRCallFilter{
		Domain:                domain,
		Node:                  strings.TrimSpace(r.URL.Query().Get("node")),
		Caller:                strings.TrimSpace(r.URL.Query().Get("caller")),
		Callee:                strings.TrimSpace(r.URL.Query().Get("callee")),
		CallerDeviceNumber:    strings.TrimSpace(r.URL.Query().Get("caller_device_number")),
		LastAgentDeviceNumber: strings.TrimSpace(r.URL.Query().Get("last_agent_device_number")),
		LastAgentUserID:       parseQueryUint64(r.URL.Query().Get("last_agent_user_id")),
		State:                 strings.TrimSpace(r.URL.Query().Get("state")),
		EndReason:             strings.TrimSpace(r.URL.Query().Get("end_reason")),
		Direction:             strings.TrimSpace(r.URL.Query().Get("direction")),
		From:                  from,
		To:                    to,
		Limit:                 limit,
		Offset:                offset,
	})
	if err != nil {
		s.writeCDRError(w, r, err)
		return
	}
	items := make([]cdrCallResponse, 0, len(calls))
	for _, call := range calls {
		item := cdrCallResponseFrom(call)
		s.enrichCDRCall(r, &item)
		items = append(items, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":  items,
		"total":  total,
		"limit":  limit,
		"offset": offset,
	})
}

func (s *Server) handleCDRQueueAttempts(w http.ResponseWriter, r *http.Request) {
	if s.cdr == nil {
		writeCDRUnavailable(w, r)
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	limit, offset, err := parseCDRPagination(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	from, err := parseCDREpoch(r.URL.Query().Get("from"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "from: "+err.Error(), requestID(r.Context()))
		return
	}
	to, err := parseCDREpoch(r.URL.Query().Get("to"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "to: "+err.Error(), requestID(r.Context()))
		return
	}
	if from > 0 && to > 0 && from > to {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "from must not be after to", requestID(r.Context()))
		return
	}
	attempts, total, err := s.cdr.ListQueueAttempts(r.Context(), store.CDRQueueAttemptFilter{
		Domain:       domain,
		Node:         strings.TrimSpace(r.URL.Query().Get("node")),
		QueueName:    strings.TrimSpace(r.URL.Query().Get("queue_name")),
		UserID:       parseQueryUint64(r.URL.Query().Get("user_id")),
		DeviceNumber: strings.TrimSpace(r.URL.Query().Get("device_number")),
		Result:       strings.TrimSpace(r.URL.Query().Get("result")),
		From:         from,
		To:           to,
		Limit:        limit,
		Offset:       offset,
	})
	if err != nil {
		s.writeCDRError(w, r, err)
		return
	}
	items := make([]cdrQueueAttemptResponse, 0, len(attempts))
	for _, attempt := range attempts {
		items = append(items, cdrQueueAttemptResponseFrom(attempt))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":  items,
		"total":  total,
		"limit":  limit,
		"offset": offset,
	})
}

func (s *Server) handleCDRCall(w http.ResponseWriter, r *http.Request) {
	if s.cdr == nil {
		writeCDRUnavailable(w, r)
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	callID := strings.TrimSpace(r.PathValue("call_id"))
	if !cdrCallUUIDPattern.MatchString(callID) {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid call_id", requestID(r.Context()))
		return
	}
	detail, err := s.cdr.GetCall(r.Context(), domain, strings.TrimSpace(r.URL.Query().Get("node")), callID)
	if err != nil {
		s.writeCDRError(w, r, err)
		return
	}
	if detail == nil {
		s.writeCDRError(w, r, store.ErrCDRNotFound)
		return
	}
	legs := make([]cdrLegResponse, 0, len(detail.Legs))
	for _, leg := range detail.Legs {
		legs = append(legs, cdrLegResponseFrom(leg))
	}
	queueAttempts := make([]cdrQueueAttemptResponse, 0, len(detail.QueueAttempts))
	for _, attempt := range detail.QueueAttempts {
		queueAttempts = append(queueAttempts, cdrQueueAttemptResponseFrom(attempt))
	}
	flows := make([]cdrFlowResponse, 0, len(detail.Flows))
	for _, flow := range detail.Flows {
		flows = append(flows, cdrFlowResponseFrom(flow))
	}
	callResponse := cdrCallResponseFrom(detail.Call)
	s.enrichCDRCall(r, &callResponse)
	writeJSON(w, http.StatusOK, map[string]any{
		"call":           callResponse,
		"legs":           legs,
		"queue_attempts": queueAttempts,
		"flows":          flows,
	})
}

func cdrQueueName(primary, fallback string) string {
	if value := strings.TrimSpace(primary); value != "" {
		return value
	}
	return strings.TrimSpace(fallback)
}

func parseQueryUint64(raw string) uint64 {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	value, err := strconv.ParseUint(raw, 10, 64)
	if err != nil {
		return 0
	}
	return value
}

func parseCDRPagination(r *http.Request) (int, int, error) {
	limit := defaultCDRPageSize
	offset := 0
	query := r.URL.Query()
	if raw := strings.TrimSpace(query.Get("limit")); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value <= 0 {
			return 0, 0, fmt.Errorf("limit must be a positive integer")
		}
		if value > maxCDRPageSize {
			value = maxCDRPageSize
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

// parseCDREpoch accepts RFC3339 timestamps or unix seconds.
func parseCDREpoch(raw string) (int64, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, nil
	}
	if value, err := strconv.ParseInt(raw, 10, 64); err == nil {
		if value < 0 {
			return 0, fmt.Errorf("unix time must not be negative")
		}
		return value, nil
	}
	parsed, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return 0, fmt.Errorf("must be RFC3339 or unix seconds")
	}
	return parsed.Unix(), nil
}

func (s *Server) enrichCDRCall(r *http.Request, call *cdrCallResponse) {
	if call == nil || call.LastAgentUserID == 0 || call.LastAgentUsername != "" || s.users == nil {
		return
	}
	user, err := s.users.GetUserByID(r.Context(), call.LastAgentUserID)
	if err != nil {
		return
	}
	call.LastAgentUsername = user.Username
}

func cdrCallResponseFrom(call store.CDRCall) cdrCallResponse {
	return cdrCallResponse{
		Node:                  call.Node,
		CallID:                call.CallID,
		Domain:                call.Domain,
		Direction:             call.Direction,
		Caller:                call.Caller,
		Callee:                call.Callee,
		CallerDeviceNumber:    call.CallerDeviceNumber,
		LastAgentUserID:       call.LastAgentUserID,
		LastAgentUsername:     call.LastAgentUsername,
		LastAgentDeviceNumber: call.LastAgentDeviceNumber,
		LastQueueName:         call.LastQueueName,
		State:                 call.State,
		EndReason:             call.EndReason,
		StartAt:               cdrTime(call.StartedEpoch),
		AnswerAt:              cdrTime(call.AnsweredEpoch),
		FirstAgentAnswerAt:    cdrTime(call.FirstAgentAnsweredEpoch),
		HangupAt:              cdrTime(call.HangupEpoch),
		BillSeconds:           call.BillSeconds,
		AgentTalkSeconds:      call.AgentTalkSeconds,
		QueueWaitSeconds:      call.QueueWaitSeconds,
		TransferCount:         call.TransferCount,
		HangupCause:           call.HangupCause,
		CreatedAt:             call.CreatedAt,
		UpdatedAt:             call.UpdatedAt,
	}
}

func cdrLegResponseFrom(leg store.CDRLeg) cdrLegResponse {
	return cdrLegResponse{
		Node:           leg.Node,
		CallID:         leg.CallID,
		LegID:          leg.LegID,
		Domain:         leg.Domain,
		DeviceNumber:   leg.DeviceNumber,
		UserID:         leg.UserID,
		LegRole:        leg.LegRole,
		TrunkName:      leg.TrunkName,
		GatewayName:    leg.GatewayName,
		Direction:      leg.Direction,
		State:          leg.State,
		QueueAttemptID: leg.QueueAttemptID,
		QueueName:      leg.QueueName,
		RecordingID:    leg.RecordingID,
		Primary:        leg.Primary,
		StartAt:        cdrTime(leg.StartedEpoch),
		AnswerAt:       cdrTime(leg.AnsweredEpoch),
		BridgedAt:      cdrTime(leg.BridgedEpoch),
		HangupAt:       cdrTime(leg.HangupEpoch),
		BillSeconds:    leg.BillSeconds,
		HangupCause:    leg.HangupCause,
		CreatedAt:      leg.CreatedAt,
		UpdatedAt:      leg.UpdatedAt,
	}
}

func cdrQueueAttemptResponseFrom(attempt store.CDRQueueAttempt) cdrQueueAttemptResponse {
	return cdrQueueAttemptResponse{
		ID:                        attempt.ID,
		Domain:                    attempt.Domain,
		Node:                      attempt.Node,
		CallID:                    attempt.CallID,
		QueueName:                 attempt.QueueName,
		EnqueuedAt:                cdrTime(attempt.EnqueuedEpoch),
		DequeuedAt:                cdrTime(attempt.DequeuedEpoch),
		WaitSeconds:               attempt.WaitSeconds,
		MaxWaitSeconds:            attempt.MaxWaitSeconds,
		ServiceLevelTargetSeconds: attempt.ServiceLevelTargetSeconds,
		Result:                    attempt.Result,
		AnsweredLegID:             attempt.AnsweredLegID,
		AnsweredDeviceNumber:      attempt.AnsweredDeviceNumber,
		AnsweredUserID:            attempt.AnsweredUserID,
		Finished:                  attempt.Finished,
		CreatedAt:                 attempt.CreatedAt,
		UpdatedAt:                 attempt.UpdatedAt,
	}
}

func cdrFlowResponseFrom(flow store.CDRFlow) cdrFlowResponse {
	return cdrFlowResponse{
		Node:        flow.Node,
		RunID:       flow.RunID,
		FlowID:      flow.FlowID,
		FlowVersion: flow.FlowVersion,
		FlowNodeID:  flow.FlowNodeID,
		Title:       flow.Title,
		Runnable:    flow.Runnable,
		Arguments:   rawJSONOrString(flow.Arguments),
		Result:      flow.Result,
		Error:       flow.Error,
		StartedAt:   cdrTime(flow.StartedEpoch),
		EndedAt:     cdrTime(flow.EndedEpoch),
	}
}

func cdrTime(epoch int64) string {
	if epoch <= 0 {
		return ""
	}
	return time.Unix(epoch, 0).Format(time.RFC3339)
}

func rawJSONOrString(raw string) any {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	if json.Valid([]byte(raw)) {
		return json.RawMessage(raw)
	}
	return raw
}

func writeCDRUnavailable(w http.ResponseWriter, r *http.Request) {
	writeError(w, http.StatusServiceUnavailable, "CDR_STORE_UNAVAILABLE",
		"cdr store is not configured", requestID(r.Context()))
}

func (s *Server) writeCDRError(w http.ResponseWriter, r *http.Request, err error) {
	s.logger.Error("cdr query failed",
		"request_id", requestID(r.Context()),
		"error", err,
	)
	switch {
	case errors.Is(err, store.ErrCDRNotFound):
		writeError(w, http.StatusNotFound, "CDR_NOT_FOUND", "cdr call not found", requestID(r.Context()))
	case errors.Is(err, store.ErrCDRAmbiguous):
		writeError(w, http.StatusConflict, "CDR_AMBIGUOUS",
			"call uuid exists on multiple nodes; specify the node query parameter", requestID(r.Context()))
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		writeError(w, http.StatusGatewayTimeout, "CDR_STORE_TIMEOUT", "cdr query timed out", requestID(r.Context()))
	default:
		writeError(w, http.StatusInternalServerError, "CDR_STORE_ERROR", "cdr query failed", requestID(r.Context()))
	}
}
