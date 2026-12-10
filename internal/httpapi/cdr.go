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
	Node               string    `json:"node"`
	CallUUID           string    `json:"call_uuid"`
	Domain             string    `json:"domain"`
	Direction          string    `json:"direction,omitempty"`
	Caller             string    `json:"caller,omitempty"`
	Callee             string    `json:"callee,omitempty"`
	Device             string    `json:"device,omitempty"`
	LastAgent          string    `json:"last_agent,omitempty"`
	LastQueue          string    `json:"last_queue,omitempty"`
	Status             string    `json:"status"`
	EndReason          string    `json:"end_reason,omitempty"`
	StartAt            string    `json:"started_at,omitempty"`
	AnswerAt           string    `json:"answered_at,omitempty"`
	FirstAgentAnswerAt string    `json:"first_agent_answered_at,omitempty"`
	HangupAt           string    `json:"hangup_at,omitempty"`
	BillSeconds        int64     `json:"bill_seconds"`
	AgentTalkSeconds   int64     `json:"agent_talk_seconds"`
	QueueWaitSeconds   int64     `json:"queue_wait_seconds"`
	TransferCount      int       `json:"transfer_count"`
	HangupCause        string    `json:"hangup_cause,omitempty"`
	Interrupted        bool      `json:"interrupted"`
	CreatedAt          time.Time `json:"created_at"`
	UpdatedAt          time.Time `json:"updated_at"`
}

type cdrLegResponse struct {
	Node           string    `json:"node"`
	LegUUID        string    `json:"leg_uuid"`
	Domain         string    `json:"domain,omitempty"`
	Device         string    `json:"device,omitempty"`
	Role           string    `json:"role,omitempty"`
	Trunk          string    `json:"trunk,omitempty"`
	Gateway        string    `json:"gateway,omitempty"`
	Direction      string    `json:"direction,omitempty"`
	Status         string    `json:"status"`
	QueueAttemptID string    `json:"queue_attempt_id,omitempty"`
	Queue          string    `json:"queue,omitempty"`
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
	ID                  string    `json:"id"`
	Domain              string    `json:"domain"`
	Node                string    `json:"node"`
	CallUUID            string    `json:"call_uuid"`
	Queue               string    `json:"queue"`
	EnqueueAt           string    `json:"enqueued_at,omitempty"`
	DequeueAt           string    `json:"dequeued_at,omitempty"`
	WaitSeconds         int64     `json:"wait_seconds"`
	MaxWaitSeconds      int64     `json:"max_wait_seconds"`
	ServiceLevelSeconds int64     `json:"service_level_seconds"`
	Result              string    `json:"result"`
	AnsweredLegUUID     string    `json:"answered_leg_uuid,omitempty"`
	Final               bool      `json:"final"`
	CreatedAt           time.Time `json:"created_at"`
	UpdatedAt           time.Time `json:"updated_at"`
}

type cdrFlowResponse struct {
	Node      string `json:"node"`
	NodeID    string `json:"node_id"`
	Name      string `json:"name,omitempty"`
	Type      string `json:"type,omitempty"`
	Arguments any    `json:"arguments,omitempty"`
	Result    string `json:"result,omitempty"`
	Error     string `json:"error,omitempty"`
	StartAt   string `json:"started_at,omitempty"`
	EndAt     string `json:"ended_at,omitempty"`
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
		Domain:    domain,
		Node:      strings.TrimSpace(r.URL.Query().Get("node")),
		Caller:    strings.TrimSpace(r.URL.Query().Get("caller")),
		Callee:    strings.TrimSpace(r.URL.Query().Get("callee")),
		Device:    strings.TrimSpace(r.URL.Query().Get("device")),
		Status:    strings.TrimSpace(r.URL.Query().Get("status")),
		Direction: strings.TrimSpace(r.URL.Query().Get("direction")),
		From:      from,
		To:        to,
		Limit:     limit,
		Offset:    offset,
	})
	if err != nil {
		s.writeCDRError(w, r, err)
		return
	}
	items := make([]cdrCallResponse, 0, len(calls))
	for _, call := range calls {
		items = append(items, cdrCallResponseFrom(call))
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
		Domain: domain,
		Node:   strings.TrimSpace(r.URL.Query().Get("node")),
		Queue:  strings.TrimSpace(r.URL.Query().Get("queue")),
		Result: strings.TrimSpace(r.URL.Query().Get("result")),
		From:   from,
		To:     to,
		Limit:  limit,
		Offset: offset,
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
	callUUID := strings.TrimSpace(r.PathValue("call_uuid"))
	if !cdrCallUUIDPattern.MatchString(callUUID) {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid call_uuid", requestID(r.Context()))
		return
	}
	detail, err := s.cdr.GetCall(r.Context(), domain, strings.TrimSpace(r.URL.Query().Get("node")), callUUID)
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
	writeJSON(w, http.StatusOK, map[string]any{
		"call":           cdrCallResponseFrom(detail.Call),
		"legs":           legs,
		"queue_attempts": queueAttempts,
		"flows":          flows,
	})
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

func cdrCallResponseFrom(call store.CDRCall) cdrCallResponse {
	return cdrCallResponse{
		Node:               call.Node,
		CallUUID:           call.CallUUID,
		Domain:             call.Domain,
		Direction:          call.Direction,
		Caller:             call.Caller,
		Callee:             call.Callee,
		Device:             call.Device,
		LastAgent:          call.LastAgent,
		LastQueue:          call.LastQueue,
		Status:             call.Status,
		EndReason:          call.EndReason,
		StartAt:            cdrTime(call.StartEpoch),
		AnswerAt:           cdrTime(call.AnswerEpoch),
		FirstAgentAnswerAt: cdrTime(call.FirstAgentAnswerEpoch),
		HangupAt:           cdrTime(call.HangupEpoch),
		BillSeconds:        call.BillSeconds,
		AgentTalkSeconds:   call.AgentTalkSeconds,
		QueueWaitSeconds:   call.QueueWaitSeconds,
		TransferCount:      call.TransferCount,
		HangupCause:        call.HangupCause,
		Interrupted:        call.Interrupted,
		CreatedAt:          call.CreatedAt,
		UpdatedAt:          call.UpdatedAt,
	}
}

func cdrLegResponseFrom(leg store.CDRLeg) cdrLegResponse {
	return cdrLegResponse{
		Node:           leg.Node,
		LegUUID:        leg.LegUUID,
		Domain:         leg.Domain,
		Device:         leg.Device,
		Role:           leg.Role,
		Trunk:          leg.Trunk,
		Gateway:        leg.Gateway,
		Direction:      leg.Direction,
		Status:         leg.Status,
		QueueAttemptID: leg.QueueAttemptID,
		Queue:          leg.Queue,
		RecordingID:    leg.RecordingID,
		Primary:        leg.Primary,
		StartAt:        cdrTime(leg.StartEpoch),
		AnswerAt:       cdrTime(leg.AnswerEpoch),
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
		ID:                  attempt.ID,
		Domain:              attempt.Domain,
		Node:                attempt.Node,
		CallUUID:            attempt.CallUUID,
		Queue:               attempt.Queue,
		EnqueueAt:           cdrTime(attempt.EnqueueEpoch),
		DequeueAt:           cdrTime(attempt.DequeueEpoch),
		WaitSeconds:         attempt.WaitSeconds,
		MaxWaitSeconds:      attempt.MaxWaitSeconds,
		ServiceLevelSeconds: attempt.ServiceLevelSeconds,
		Result:              attempt.Result,
		AnsweredLegUUID:     attempt.AnsweredLegUUID,
		Final:               attempt.Final,
		CreatedAt:           attempt.CreatedAt,
		UpdatedAt:           attempt.UpdatedAt,
	}
}

func cdrFlowResponseFrom(flow store.CDRFlow) cdrFlowResponse {
	return cdrFlowResponse{
		Node:      flow.FSNode,
		NodeID:    flow.NodeID,
		Name:      flow.Name,
		Type:      flow.Type,
		Arguments: rawJSONOrString(flow.Arguments),
		Result:    flow.Result,
		Error:     flow.Error,
		StartAt:   cdrTime(flow.StartEpoch),
		EndAt:     cdrTime(flow.EndEpoch),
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
