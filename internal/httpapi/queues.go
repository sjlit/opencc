package httpapi

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/sjlit/opencc/internal/configstate"
	tenantdomain "github.com/sjlit/opencc/internal/domain"
	"github.com/sjlit/opencc/internal/queue"
)

type queueMemberBody struct {
	UserID  uint64 `json:"user_id"`
	Penalty int    `json:"penalty"`
	Enabled *bool  `json:"enabled"`
}

type queueBody struct {
	Name                      string            `json:"name"`
	Strategy                  string            `json:"strategy"`
	MaxWaitSeconds            int               `json:"max_wait_seconds"`
	RingTimeoutSeconds        int               `json:"ring_timeout_seconds"`
	RetryDelaySeconds         int               `json:"retry_delay_seconds"`
	WrapUpSeconds             int               `json:"wrap_up_seconds"`
	MaxWaitingCalls           int               `json:"max_waiting_calls"`
	ServiceLevelTargetSeconds int               `json:"service_level_target_seconds"`
	MOH                       string            `json:"moh"`
	TTSEngine                 string            `json:"tts_engine"`
	TTSVoice                  string            `json:"tts_voice"`
	AnnounceTemplate          string            `json:"announce_template"`
	AnnounceIntervalSeconds   int               `json:"announce_interval_seconds"`
	DispositionRequired       bool              `json:"disposition_required"`
	Enabled                   *bool             `json:"enabled"`
	Revision                  *uint64           `json:"revision"`
	Members                   []queueMemberBody `json:"members"`
}

type queueResponse struct {
	Domain                    string              `json:"domain"`
	Name                      string              `json:"name"`
	Strategy                  string              `json:"strategy"`
	MaxWaitSeconds            int                 `json:"max_wait_seconds"`
	RingTimeoutSeconds        int                 `json:"ring_timeout_seconds"`
	RetryDelaySeconds         int                 `json:"retry_delay_seconds"`
	WrapUpSeconds             int                 `json:"wrap_up_seconds"`
	MaxWaitingCalls           int                 `json:"max_waiting_calls"`
	ServiceLevelTargetSeconds int                 `json:"service_level_target_seconds"`
	MOH                       string              `json:"moh"`
	TTSEngine                 string              `json:"tts_engine"`
	TTSVoice                  string              `json:"tts_voice"`
	AnnounceTemplate          string              `json:"announce_template"`
	AnnounceIntervalSeconds   int                 `json:"announce_interval_seconds"`
	DispositionRequired       bool                `json:"disposition_required"`
	Enabled                   bool                `json:"enabled"`
	Revision                  uint64              `json:"revision"`
	Members                   []queue.QueueMember `json:"members"`
}

type membersBody struct {
	Members  []queueMemberBody `json:"members"`
	Revision *uint64           `json:"revision"`
}

func (s *Server) handleQueues(w http.ResponseWriter, r *http.Request) {
	if s.queues == nil {
		writeError(w, http.StatusServiceUnavailable, "QUEUE_STORE_UNAVAILABLE", "queue store is not configured", requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	limit, offset, err := parsePageQuery(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	enabled, err := queryBool(r, "enabled")
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	queues, total, err := s.queues.ListQueuesPage(r.Context(), queue.QueueListFilter{
		Domain: domain, Query: queryString(r, "q"), Enabled: enabled, Limit: limit, Offset: offset,
	})
	if err != nil {
		s.writeQueueError(w, r, err)
		return
	}
	result := make([]queueResponse, 0, len(queues))
	for _, def := range queues {
		result = append(result, queueResponseFrom(def))
	}
	writePage(w, http.StatusOK, result, total, limit, offset)
}

func (s *Server) handleQueueOptions(w http.ResponseWriter, r *http.Request) {
	if s.queues == nil {
		writeError(w, http.StatusServiceUnavailable, "QUEUE_STORE_UNAVAILABLE", "queue store is not configured", requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	limit, offset, err := parseOptionPage(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	enabled, err := queryBool(r, "enabled")
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	queues, total, err := s.queues.ListQueuesPage(r.Context(), queue.QueueListFilter{
		Domain: domain, Query: queryString(r, "q"), Enabled: enabled, Limit: limit, Offset: offset,
	})
	if err != nil {
		s.writeQueueError(w, r, err)
		return
	}
	items := make([]queueOptionItem, 0, len(queues))
	for _, def := range queues {
		items = append(items, queueOptionItem{
			Value: def.Name, Label: def.Name, Enabled: def.Enabled,
			Name: def.Name, Strategy: string(def.Strategy), Members: def.Members,
		})
	}
	writeOptions(w, r, limit, offset, items, total)
}

func (s *Server) handleQueue(w http.ResponseWriter, r *http.Request) {
	if s.queues == nil {
		writeError(w, http.StatusServiceUnavailable, "QUEUE_STORE_UNAVAILABLE", "queue store is not configured", requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	def, err := s.loadQueue(r, domain)
	if err != nil {
		s.writeQueueError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, queueResponseFrom(*def))
}

func (s *Server) handleQueueState(w http.ResponseWriter, r *http.Request) {
	if s.queueStates == nil {
		writeError(w, http.StatusServiceUnavailable, "QUEUE_UNAVAILABLE", "queue state is not configured", requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	name := strings.TrimSpace(r.PathValue("name"))
	state, err := s.queueStates.QueueState(r.Context(), domain, name)
	if err != nil {
		s.writeQueueError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, state)
}

type queueWaitingResponse struct {
	CallID         string    `json:"call_id"`
	Node           string    `json:"node,omitempty"`
	QueueAttemptID string    `json:"queue_attempt_id,omitempty"`
	QueueName      string    `json:"queue_name"`
	Caller         string    `json:"caller,omitempty"`
	Callee         string    `json:"callee,omitempty"`
	Direction      string    `json:"direction,omitempty"`
	EnqueuedAt     time.Time `json:"enqueued_at"`
	MaxWaitSeconds int64     `json:"max_wait_seconds"`
}

// handleQueueWaiting returns the current queued callers of the caller's
// domain. It mirrors the queue.waiting.changed event items so the console can
// fall back to REST polling when the WebSocket stream is unavailable.
func (s *Server) handleQueueWaiting(w http.ResponseWriter, r *http.Request) {
	if s.queueWaiting == nil {
		writeError(w, http.StatusServiceUnavailable, "QUEUE_UNAVAILABLE", "queue waiting state is not configured", requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	filter := strings.TrimSpace(r.URL.Query().Get("queue_name"))
	waiting, err := s.queueWaiting.WaitingCalls(r.Context(), domain)
	if err != nil {
		s.writeQueueError(w, r, err)
		return
	}
	result := make([]queueWaitingResponse, 0, len(waiting))
	for _, item := range waiting {
		if filter != "" && item.QueueName != filter {
			continue
		}
		result = append(result, queueWaitingResponse{
			CallID:         item.CallID,
			Node:           item.Node,
			QueueAttemptID: item.QueueAttemptID,
			QueueName:      item.QueueName,
			Caller:         item.Caller,
			Callee:         item.Callee,
			Direction:      item.Direction,
			EnqueuedAt:     item.EnqueuedAt,
			MaxWaitSeconds: int64(item.MaxWait / time.Second),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"waiting": result})
}

func (s *Server) handleQueueCreate(w http.ResponseWriter, r *http.Request) {
	if s.queues == nil {
		writeError(w, http.StatusServiceUnavailable, "QUEUE_STORE_UNAVAILABLE", "queue service is not configured", requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	var body queueBody
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	created, err := s.queues.CreateQueue(r.Context(), queueDefinitionFromBody(domain, body))
	if err != nil {
		s.writeQueueError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, queueResponseFrom(*created))
}

func (s *Server) handleQueueUpdate(w http.ResponseWriter, r *http.Request) {
	if s.queues == nil {
		writeError(w, http.StatusServiceUnavailable, "QUEUE_STORE_UNAVAILABLE", "queue service is not configured", requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	var body queueBody
	if err := decodeJSONBody(w, r, &body); err != nil {
		if _, loadErr := s.loadQueue(r, domain); loadErr != nil {
			s.writeQueueError(w, r, loadErr)
			return
		}
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	updated, err := s.queues.UpdateQueue(r.Context(), domain, strings.TrimSpace(r.PathValue("name")), queueDefinitionFromBody(domain, body))
	if err != nil {
		s.writeQueueError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, queueResponseFrom(*updated))
}

func (s *Server) handleQueueDelete(w http.ResponseWriter, r *http.Request) {
	if s.queues == nil {
		writeError(w, http.StatusServiceUnavailable, "QUEUE_STORE_UNAVAILABLE", "queue service is not configured", requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	def, err := s.queues.DeleteQueue(r.Context(), domain, strings.TrimSpace(r.PathValue("name")))
	if err != nil {
		s.writeQueueError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": "queue_deleted", "domain": def.Domain, "name": def.Name})
}

func (s *Server) handleQueueMembers(w http.ResponseWriter, r *http.Request) {
	if s.queues == nil {
		writeError(w, http.StatusServiceUnavailable, "QUEUE_STORE_UNAVAILABLE", "queue service is not configured", requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	var body membersBody
	if err := decodeJSONBody(w, r, &body); err != nil {
		if _, loadErr := s.loadQueue(r, domain); loadErr != nil {
			s.writeQueueError(w, r, loadErr)
			return
		}
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	revision := uint64(0)
	if body.Revision != nil {
		revision = *body.Revision
	}
	updated, err := s.queues.ReplaceQueueMembers(
		r.Context(), domain, strings.TrimSpace(r.PathValue("name")), queueMembersFromBody(body.Members), revision,
	)
	if err != nil {
		s.writeQueueError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, queueResponseFrom(*updated))
}

func (s *Server) loadQueue(r *http.Request, domain string) (*queue.QueueDefinition, error) {
	name := strings.TrimSpace(r.PathValue("name"))
	if name == "" {
		return nil, errors.New("queue name is required")
	}
	return s.queues.LoadQueue(r.Context(), domain, name)
}

// queueDefinitionFromBody implements full-replacement PUT semantics: fields
// omitted from the body are reset to their defaults, and an omitted members
// array clears the queue membership. Use PUT /members for a members-only
// update.
func queueDefinitionFromBody(domain string, body queueBody) queue.QueueDefinition {
	enabled := true
	if body.Enabled != nil {
		enabled = *body.Enabled
	}
	def := queue.QueueDefinition{
		Domain:              domain,
		Name:                strings.TrimSpace(body.Name),
		Strategy:            queue.Strategy(strings.TrimSpace(body.Strategy)),
		MaxWait:             time.Duration(body.MaxWaitSeconds) * time.Second,
		RingTimeout:         time.Duration(body.RingTimeoutSeconds) * time.Second,
		RetryDelay:          time.Duration(body.RetryDelaySeconds) * time.Second,
		WrapUp:              time.Duration(body.WrapUpSeconds) * time.Second,
		MaxWaitingCalls:     body.MaxWaitingCalls,
		ServiceLevelTarget:  time.Duration(body.ServiceLevelTargetSeconds) * time.Second,
		MOH:                 body.MOH,
		TTSEngine:           body.TTSEngine,
		TTSVoice:            body.TTSVoice,
		AnnounceTemplate:    body.AnnounceTemplate,
		AnnounceInterval:    time.Duration(body.AnnounceIntervalSeconds) * time.Second,
		DispositionRequired: body.DispositionRequired,
		Enabled:             enabled,
	}
	if body.Revision != nil {
		def.Revision = *body.Revision
	}
	if body.Members != nil {
		def.Members = queueMembersFromBody(body.Members)
	}
	return def
}

func queueMembersFromBody(items []queueMemberBody) []queue.QueueMember {
	members := make([]queue.QueueMember, 0, len(items))
	for _, item := range items {
		enabled := true
		if item.Enabled != nil {
			enabled = *item.Enabled
		}
		members = append(members, queue.QueueMember{
			UserID:  item.UserID,
			Penalty: item.Penalty,
			Enabled: enabled,
		})
	}
	return members
}

func queueResponseFrom(def queue.QueueDefinition) queueResponse {
	members := def.Members
	if members == nil {
		members = []queue.QueueMember{}
	}
	return queueResponse{
		Domain:                    def.Domain,
		Name:                      def.Name,
		Strategy:                  string(def.Strategy),
		MaxWaitSeconds:            int(def.MaxWait / time.Second),
		RingTimeoutSeconds:        int(def.RingTimeout / time.Second),
		RetryDelaySeconds:         int(def.RetryDelay / time.Second),
		WrapUpSeconds:             int(def.WrapUp / time.Second),
		MaxWaitingCalls:           def.MaxWaitingCalls,
		ServiceLevelTargetSeconds: int(def.ServiceLevelTarget / time.Second),
		MOH:                       def.MOH,
		TTSEngine:                 def.TTSEngine,
		TTSVoice:                  def.TTSVoice,
		AnnounceTemplate:          def.AnnounceTemplate,
		AnnounceIntervalSeconds:   int(def.AnnounceInterval / time.Second),
		DispositionRequired:       def.DispositionRequired,
		Enabled:                   def.Enabled,
		Revision:                  def.Revision,
		Members:                   members,
	}
}

func (s *Server) writeQueueError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, queue.ErrQueueNotFound):
		writeError(w, http.StatusNotFound, "QUEUE_NOT_FOUND", err.Error(), requestID(r.Context()))
	case errors.Is(err, queue.ErrQueueExists):
		writeError(w, http.StatusConflict, "QUEUE_EXISTS", err.Error(), requestID(r.Context()))
	case errors.Is(err, queue.ErrQueueUnavailable):
		writeError(w, http.StatusServiceUnavailable, "QUEUE_UNAVAILABLE", err.Error(), requestID(r.Context()))
	case errors.Is(err, configstate.ErrRevisionConflict):
		writeError(w, http.StatusConflict, "CONFIG_REVISION_CONFLICT", "config revision conflict", requestID(r.Context()))
	case errors.Is(err, configstate.ErrRevisionRequired):
		writeError(w, http.StatusBadRequest, "VERSION_REQUIRED", "version is required", requestID(r.Context()))
	case errors.Is(err, tenantdomain.ErrNotFound):
		writeError(w, http.StatusNotFound, "DOMAIN_NOT_FOUND", err.Error(), requestID(r.Context()))
	case errors.Is(err, queue.ErrQueueMemberInvalid):
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
	case errors.Is(err, queue.ErrInvalidArgument):
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
	default:
		s.logger.Error("queue store error", "request_id", requestID(r.Context()), "error", err)
		writeError(w, http.StatusInternalServerError, "QUEUE_ERROR", "queue store error", requestID(r.Context()))
	}
}
