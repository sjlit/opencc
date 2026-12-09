package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/sjlit/opencc/internal/acd"
	"github.com/sjlit/opencc/internal/store"
	"github.com/sjlit/opencc/internal/telephony"
)

type queueMemberBody struct {
	Extension string `json:"extension"`
	Penalty   int    `json:"penalty"`
	Enabled   *bool  `json:"enabled"`
}

type queueBody struct {
	Name             string            `json:"name"`
	Strategy         string            `json:"strategy"`
	MaxWait          int               `json:"max_wait"`
	RingTimeout      int               `json:"ring_timeout"`
	RetryDelay       int               `json:"retry_delay"`
	WrapUp           int               `json:"wrap_up"`
	MaxWaiting       int               `json:"max_waiting"`
	ServiceLevel     int               `json:"service_level"`
	MOH              string            `json:"moh"`
	TTSEngine        string            `json:"tts_engine"`
	TTSVoice         string            `json:"tts_voice"`
	AnnounceTemplate string            `json:"announce_template"`
	AnnounceInterval int               `json:"announce_interval"`
	Enabled          *bool             `json:"enabled"`
	Version          *uint64           `json:"version"`
	Members          []queueMemberBody `json:"members"`
}

type queueResponse struct {
	Domain           string            `json:"domain"`
	Name             string            `json:"name"`
	Strategy         string            `json:"strategy"`
	MaxWait          int               `json:"max_wait"`
	RingTimeout      int               `json:"ring_timeout"`
	RetryDelay       int               `json:"retry_delay"`
	WrapUp           int               `json:"wrap_up"`
	MaxWaiting       int               `json:"max_waiting"`
	ServiceLevel     int               `json:"service_level"`
	MOH              string            `json:"moh"`
	TTSEngine        string            `json:"tts_engine"`
	TTSVoice         string            `json:"tts_voice"`
	AnnounceTemplate string            `json:"announce_template"`
	AnnounceInterval int               `json:"announce_interval"`
	Enabled          bool              `json:"enabled"`
	Version          uint64            `json:"version"`
	Members          []acd.QueueMember `json:"members"`
}

type membersBody struct {
	Members []queueMemberBody `json:"members"`
	Version *uint64           `json:"version"`
}

func (s *Server) handleQueues(w http.ResponseWriter, r *http.Request) {
	if s.queues == nil {
		writeError(w, http.StatusServiceUnavailable, "QUEUE_STORE_UNAVAILABLE", "queue store is not configured", requestID(r.Context()))
		return
	}
	domain := telephony.NormalizeDomain(r.PathValue("domain"))
	if domain == "" {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "domain is required", requestID(r.Context()))
		return
	}
	queues, err := s.queues.ListQueues(r.Context(), domain)
	if err != nil {
		s.writeQueueError(w, r, err)
		return
	}
	result := make([]queueResponse, 0, len(queues))
	for _, def := range queues {
		result = append(result, queueResponseFrom(def))
	}
	writeJSON(w, http.StatusOK, map[string]any{"queues": result})
}

func (s *Server) handleQueue(w http.ResponseWriter, r *http.Request) {
	if s.queues == nil {
		writeError(w, http.StatusServiceUnavailable, "QUEUE_STORE_UNAVAILABLE", "queue store is not configured", requestID(r.Context()))
		return
	}
	def, err := s.loadQueue(r)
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
	domain := telephony.NormalizeDomain(r.PathValue("domain"))
	name := strings.TrimSpace(r.PathValue("name"))
	if domain == "" || name == "" {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "domain and queue name are required", requestID(r.Context()))
		return
	}
	state, err := s.queueStates.QueueState(r.Context(), domain, name)
	if err != nil {
		s.writeQueueError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, state)
}

func (s *Server) validateQueueMembers(ctx context.Context, domain string, members []acd.QueueMember) error {
	if s.devices == nil {
		return nil
	}
	for _, member := range members {
		if !member.Enabled {
			continue
		}
		if _, err := s.devices.GetDevice(ctx, domain, member.Extension); err != nil {
			if errors.Is(err, store.ErrDeviceNotFound) {
				return fmt.Errorf("queue member %s not found", member.Extension)
			}
			return err
		}
	}
	return nil
}

func (s *Server) handleQueueCreate(w http.ResponseWriter, r *http.Request) {
	if s.queues == nil || s.acd == nil {
		writeError(w, http.StatusServiceUnavailable, "QUEUE_STORE_UNAVAILABLE", "queue service is not configured", requestID(r.Context()))
		return
	}
	domain := telephony.NormalizeDomain(r.PathValue("domain"))
	if domain == "" {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "domain is required", requestID(r.Context()))
		return
	}
	var body queueBody
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	def, err := queueDefinitionFromBody(domain, body)
	if err != nil {
		s.writeQueueError(w, r, err)
		return
	}
	if err := s.validateQueueMembers(r.Context(), domain, def.Members); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	if err := s.queues.CreateQueue(r.Context(), def); err != nil {
		s.writeQueueError(w, r, err)
		return
	}
	if err := s.acd.ReloadQueue(r.Context(), def.Domain, def.Name); err != nil {
		s.writeQueueError(w, r, err)
		return
	}
	created, err := s.queues.LoadQueue(r.Context(), def.Domain, def.Name)
	if err != nil {
		s.writeQueueError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, queueResponseFrom(*created))
}

func (s *Server) handleQueueUpdate(w http.ResponseWriter, r *http.Request) {
	if s.queues == nil || s.acd == nil {
		writeError(w, http.StatusServiceUnavailable, "QUEUE_STORE_UNAVAILABLE", "queue service is not configured", requestID(r.Context()))
		return
	}
	existing, err := s.loadQueue(r)
	if err != nil {
		s.writeQueueError(w, r, err)
		return
	}
	var body queueBody
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	if body.Version == nil {
		writeError(w, http.StatusBadRequest, "VERSION_REQUIRED", "version is required", requestID(r.Context()))
		return
	}
	body.Name = existing.Name
	def, err := queueDefinitionFromBody(existing.Domain, body)
	if err != nil {
		s.writeQueueError(w, r, err)
		return
	}
	if err := s.validateQueueMembers(r.Context(), def.Domain, def.Members); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	def.Name = existing.Name
	if err := s.queues.UpdateQueue(r.Context(), def); err != nil {
		s.writeQueueError(w, r, err)
		return
	}
	if err := s.acd.ReloadQueue(r.Context(), def.Domain, def.Name); err != nil {
		s.writeQueueError(w, r, err)
		return
	}
	updated, err := s.queues.LoadQueue(r.Context(), def.Domain, def.Name)
	if err != nil {
		s.writeQueueError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, queueResponseFrom(*updated))
}

func (s *Server) handleQueueDelete(w http.ResponseWriter, r *http.Request) {
	if s.queues == nil || s.acd == nil {
		writeError(w, http.StatusServiceUnavailable, "QUEUE_STORE_UNAVAILABLE", "queue service is not configured", requestID(r.Context()))
		return
	}
	def, err := s.loadQueue(r)
	if err != nil {
		s.writeQueueError(w, r, err)
		return
	}
	if err := s.queues.DeleteQueue(r.Context(), def.Domain, def.Name); err != nil {
		s.writeQueueError(w, r, err)
		return
	}
	if err := s.acd.ReloadQueue(r.Context(), def.Domain, def.Name); err != nil {
		s.writeQueueError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "queue_deleted", "domain": def.Domain, "name": def.Name})
}

func (s *Server) handleQueueMembers(w http.ResponseWriter, r *http.Request) {
	if s.queues == nil || s.acd == nil {
		writeError(w, http.StatusServiceUnavailable, "QUEUE_STORE_UNAVAILABLE", "queue service is not configured", requestID(r.Context()))
		return
	}
	def, err := s.loadQueue(r)
	if err != nil {
		s.writeQueueError(w, r, err)
		return
	}
	var body membersBody
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	members, err := queueMembersFromBody(body.Members)
	if err != nil {
		s.writeQueueError(w, r, err)
		return
	}
	if err := s.validateQueueMembers(r.Context(), def.Domain, members); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	if body.Version == nil {
		writeError(w, http.StatusBadRequest, "VERSION_REQUIRED", "version is required", requestID(r.Context()))
		return
	}
	if err := s.queues.ReplaceMembers(r.Context(), def.Domain, def.Name, members, *body.Version); err != nil {
		s.writeQueueError(w, r, err)
		return
	}
	if err := s.acd.ReloadQueue(r.Context(), def.Domain, def.Name); err != nil {
		s.writeQueueError(w, r, err)
		return
	}
	updated, err := s.queues.LoadQueue(r.Context(), def.Domain, def.Name)
	if err != nil {
		s.writeQueueError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, queueResponseFrom(*updated))
}

func (s *Server) loadQueue(r *http.Request) (*acd.QueueDefinition, error) {
	domain := telephony.NormalizeDomain(r.PathValue("domain"))
	name := strings.TrimSpace(r.PathValue("name"))
	if domain == "" || name == "" {
		return nil, errors.New("domain and queue name are required")
	}
	return s.queues.LoadQueue(r.Context(), domain, name)
}

// queueDefinitionFromBody implements full-replacement PUT semantics: fields
// omitted from the body are reset to their defaults, and an omitted members
// array clears the queue membership. Use PUT /members for a members-only
// update.
func queueDefinitionFromBody(domain string, body queueBody) (acd.QueueDefinition, error) {
	enabled := true
	if body.Enabled != nil {
		enabled = *body.Enabled
	}
	def := acd.QueueDefinition{
		Domain:           domain,
		Name:             strings.TrimSpace(body.Name),
		Strategy:         acd.Strategy(strings.TrimSpace(body.Strategy)),
		MaxWait:          time.Duration(body.MaxWait) * time.Second,
		RingTimeout:      time.Duration(body.RingTimeout) * time.Second,
		RetryDelay:       time.Duration(body.RetryDelay) * time.Second,
		WrapUp:           time.Duration(body.WrapUp) * time.Second,
		MaxWaiting:       body.MaxWaiting,
		ServiceLevel:     time.Duration(body.ServiceLevel) * time.Second,
		MOH:              body.MOH,
		TTSEngine:        body.TTSEngine,
		TTSVoice:         body.TTSVoice,
		AnnounceTemplate: body.AnnounceTemplate,
		AnnounceInterval: time.Duration(body.AnnounceInterval) * time.Second,
		Enabled:          enabled,
	}
	if body.Version != nil {
		def.Version = *body.Version
	}
	if body.Members != nil {
		members, err := queueMembersFromBody(body.Members)
		if err != nil {
			return acd.QueueDefinition{}, err
		}
		def.Members = members
	}
	if err := acd.NormalizeQueueDefinition(&def); err != nil {
		return acd.QueueDefinition{}, err
	}
	return def, nil
}

func queueMembersFromBody(items []queueMemberBody) ([]acd.QueueMember, error) {
	members := make([]acd.QueueMember, 0, len(items))
	for _, item := range items {
		enabled := true
		if item.Enabled != nil {
			enabled = *item.Enabled
		}
		members = append(members, acd.QueueMember{
			Extension: item.Extension,
			Penalty:   item.Penalty,
			Enabled:   enabled,
		})
	}
	def := acd.QueueDefinition{Domain: "placeholder", Name: "placeholder", Members: members, Enabled: true}
	if err := acd.NormalizeQueueDefinition(&def); err != nil {
		return nil, err
	}
	return def.Members, nil
}

func queueResponseFrom(def acd.QueueDefinition) queueResponse {
	members := def.Members
	if members == nil {
		members = []acd.QueueMember{}
	}
	return queueResponse{
		Domain:           def.Domain,
		Name:             def.Name,
		Strategy:         string(def.Strategy),
		MaxWait:          int(def.MaxWait / time.Second),
		RingTimeout:      int(def.RingTimeout / time.Second),
		RetryDelay:       int(def.RetryDelay / time.Second),
		WrapUp:           int(def.WrapUp / time.Second),
		MaxWaiting:       def.MaxWaiting,
		ServiceLevel:     int(def.ServiceLevel / time.Second),
		MOH:              def.MOH,
		TTSEngine:        def.TTSEngine,
		TTSVoice:         def.TTSVoice,
		AnnounceTemplate: def.AnnounceTemplate,
		AnnounceInterval: int(def.AnnounceInterval / time.Second),
		Enabled:          def.Enabled,
		Version:          def.Version,
		Members:          members,
	}
}

func (s *Server) writeQueueError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, acd.ErrQueueNotFound):
		writeError(w, http.StatusNotFound, "QUEUE_NOT_FOUND", err.Error(), requestID(r.Context()))
	case errors.Is(err, acd.ErrQueueExists):
		writeError(w, http.StatusConflict, "QUEUE_EXISTS", err.Error(), requestID(r.Context()))
	case errors.Is(err, acd.ErrQueueUnavailable):
		writeError(w, http.StatusServiceUnavailable, "QUEUE_UNAVAILABLE", err.Error(), requestID(r.Context()))
	case errors.Is(err, store.ErrVersionConflict):
		writeError(w, http.StatusConflict, "CONFIG_VERSION_CONFLICT", "config version conflict", requestID(r.Context()))
	case errors.Is(err, telephony.ErrInvalidArgument):
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
	default:
		s.logger.Error("queue store error", "request_id", requestID(r.Context()), "error", err)
		writeError(w, http.StatusInternalServerError, "QUEUE_ERROR", "queue store error", requestID(r.Context()))
	}
}
