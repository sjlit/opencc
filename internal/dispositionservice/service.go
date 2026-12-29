// Package dispositionservice owns disposition-code management and the agent
// wrap-up workflow that files a call disposition and optionally finishes the
// wrap-up.
package dispositionservice

import (
	"context"
	"errors"
	"strings"

	telregistry "github.com/sjlit/opencc/internal/telephony/registry"

	cdrquery "github.com/sjlit/opencc/internal/cdr/query"
	"github.com/sjlit/opencc/internal/disposition"
	"github.com/sjlit/opencc/internal/queue"
	"github.com/sjlit/opencc/internal/tenant"
)

type Store interface {
	ListDispositionCodes(ctx context.Context, filter disposition.DispositionCodeFilter) ([]disposition.DispositionCode, error)
	CreateDispositionCode(ctx context.Context, code disposition.DispositionCode) (*disposition.DispositionCode, error)
	UpdateDispositionCode(ctx context.Context, code disposition.DispositionCode) error
	DeleteDispositionCode(ctx context.Context, domain string, id uint64) error
	UpsertCallDisposition(ctx context.Context, item cdrquery.CallDisposition) (*cdrquery.CallDisposition, error)
	GetCallDisposition(ctx context.Context, domain, node, callID string) (*cdrquery.CallDisposition, error)
}

type QueueLookup interface {
	LoadQueue(ctx context.Context, domain, name string) (*queue.QueueDefinition, error)
}

type Agents interface {
	AgentInfo(domain string, userID uint64) (telregistry.AgentView, bool)
}

type WrapUpFinisher interface {
	AgentFinishWrapUp(ctx context.Context, domain string, userID uint64) (telregistry.AgentView, error)
}

type Options struct {
	Store  Store
	Queues QueueLookup
	Agents Agents
	WrapUp WrapUpFinisher
}

type Service struct {
	store  Store
	queues QueueLookup
	agents Agents
	wrapUp WrapUpFinisher
}

func New(options Options) *Service {
	return &Service{
		store:  options.Store,
		queues: options.Queues,
		agents: options.Agents,
		wrapUp: options.WrapUp,
	}
}

func (s *Service) ListDispositionCodes(ctx context.Context, filter disposition.DispositionCodeFilter) ([]disposition.DispositionCode, error) {
	return s.store.ListDispositionCodes(ctx, filter)
}

func (s *Service) GetDispositionCode(ctx context.Context, domain string, id uint64) (*disposition.DispositionCode, error) {
	codes, err := s.store.ListDispositionCodes(ctx, disposition.DispositionCodeFilter{Domain: domain})
	if err != nil {
		return nil, err
	}
	for _, item := range codes {
		if item.ID == id {
			return &item, nil
		}
	}
	return nil, disposition.ErrCodeNotFound
}

func (s *Service) CreateDispositionCode(ctx context.Context, code disposition.DispositionCode) (*disposition.DispositionCode, error) {
	return s.store.CreateDispositionCode(ctx, code)
}

func (s *Service) UpdateDispositionCode(ctx context.Context, code disposition.DispositionCode) error {
	return s.store.UpdateDispositionCode(ctx, code)
}

func (s *Service) DeleteDispositionCode(ctx context.Context, domain string, id uint64) error {
	return s.store.DeleteDispositionCode(ctx, domain, id)
}

// OwnDispositionCodes lists enabled codes available to an agent. Without an
// explicit queue name it uses the queue of the agent's active wrap-up, else
// the most recent call.
func (s *Service) OwnDispositionCodes(ctx context.Context, domain string, userID uint64, queueName string) ([]disposition.DispositionCode, error) {
	if queueName == "" && s.agents != nil {
		if view, found := s.agents.AgentInfo(domain, userID); found {
			queueName = view.WrapUpQueueName
			if queueName == "" {
				queueName = view.LastQueueName
			}
		}
	}
	return s.store.ListDispositionCodes(ctx, disposition.DispositionCodeFilter{
		Domain: domain, QueueName: queueName, EnabledOnly: true,
	})
}

// SubmitWrapUp files the outcome of the agent's most recent call. Finish ends
// the wrap-up afterwards. The returned agent view is the state after the
// operation when agent state is available.
func (s *Service) SubmitWrapUp(
	ctx context.Context, domain string, userID uint64, code, note string, finish bool,
) (string, *telregistry.AgentView, error) {
	if s.agents == nil || s.wrapUp == nil {
		return "", nil, disposition.ErrAgentControlUnavailable
	}
	domain = tenant.Normalize(domain)
	if domain == "" {
		return "", nil, disposition.ErrDomainRequired
	}
	view, callID, node, queueName, err := s.wrapUpTarget(domain, userID)
	if err != nil {
		return "", nil, err
	}
	code = strings.TrimSpace(code)
	note = strings.TrimSpace(note)
	if len(note) > 2000 {
		return "", nil, disposition.ErrNoteTooLong
	}
	viewDomain := tenant.Normalize(view.Domain)
	if viewDomain == "" {
		viewDomain = domain
	}
	if code != "" || note != "" {
		label, err := s.validateSelection(ctx, viewDomain, queueName, code, note)
		if err != nil {
			return "", nil, err
		}
		if _, err := s.store.UpsertCallDisposition(ctx, cdrquery.CallDisposition{
			Domain: viewDomain, Node: node, CallID: callID, UserID: userID,
			QueueName: queueName, Code: code, Label: label, Note: note,
		}); err != nil {
			return "", nil, err
		}
	} else if s.queueRequiresDisposition(ctx, viewDomain, queueName) {
		return "", nil, disposition.ErrDispositionRequired
	}
	result := "wrap_up_recorded"
	if finish {
		if err := s.finishWrapUp(ctx, viewDomain, userID); err != nil {
			return "", nil, err
		}
		result = "wrap_up_finished"
	}
	return result, s.agentView(domain, userID), nil
}

// SubmitWrapUpDone ends the wrap-up without recording a new disposition. A
// queue that requires a disposition is blocked until one was filed during the
// active wrap-up.
func (s *Service) SubmitWrapUpDone(ctx context.Context, domain string, userID uint64) (string, *telregistry.AgentView, error) {
	if s.agents == nil || s.wrapUp == nil {
		return "", nil, disposition.ErrAgentControlUnavailable
	}
	domain = tenant.Normalize(domain)
	if domain == "" {
		return "", nil, disposition.ErrDomainRequired
	}
	view, callID, node, queueName, err := s.wrapUpTarget(domain, userID)
	if err != nil {
		return "", nil, err
	}
	viewDomain := tenant.Normalize(view.Domain)
	if viewDomain == "" {
		viewDomain = domain
	}
	if view.WrapUpCallID != "" && s.queueRequiresDisposition(ctx, viewDomain, queueName) {
		_, err := s.store.GetCallDisposition(ctx, viewDomain, node, callID)
		if errors.Is(err, disposition.ErrNotFound) {
			return "", nil, disposition.ErrDispositionRequired
		}
		if err != nil {
			return "", nil, err
		}
	}
	if err := s.finishWrapUp(ctx, viewDomain, userID); err != nil {
		return "", nil, err
	}
	return "wrap_up_finished", s.agentView(domain, userID), nil
}

func (s *Service) wrapUpTarget(domain string, userID uint64) (telregistry.AgentView, string, string, string, error) {
	current, found := s.agents.AgentInfo(domain, userID)
	if !found {
		return telregistry.AgentView{}, "", "", "", disposition.ErrAgentNotFound
	}
	if current.WrapUpCallID != "" {
		return current, current.WrapUpCallID, current.LastCallNode, current.WrapUpQueueName, nil
	}
	if current.LastCallID == "" {
		return telregistry.AgentView{}, "", "", "", disposition.ErrWrapUpNotActive
	}
	return current, current.LastCallID, current.LastCallNode, current.LastQueueName, nil
}

func (s *Service) finishWrapUp(ctx context.Context, domain string, userID uint64) error {
	if _, err := s.wrapUp.AgentFinishWrapUp(ctx, domain, userID); err != nil && !errors.Is(err, telregistry.ErrAgentNotInWrapUp) {
		return &disposition.DeviceControlError{Err: err}
	}
	return nil
}

func (s *Service) agentView(domain string, userID uint64) *telregistry.AgentView {
	view, _ := s.agents.AgentInfo(domain, userID)
	return &view
}

// validateSelection checks a submitted code and note against the codes the
// queue offers. An empty code is allowed unless the queue requires one.
func (s *Service) validateSelection(ctx context.Context, domain, queueName, code, note string) (string, error) {
	if code == "" {
		if s.queueRequiresDisposition(ctx, domain, queueName) {
			return "", disposition.ErrDispositionRequired
		}
		return "", nil
	}
	codes, err := s.store.ListDispositionCodes(ctx, disposition.DispositionCodeFilter{
		Domain: domain, QueueName: queueName, EnabledOnly: true,
	})
	if err != nil {
		return "", err
	}
	for _, item := range codes {
		if item.Code != code {
			continue
		}
		if item.RequireNote && note == "" {
			return "", disposition.ErrDispositionNoteRequired
		}
		return item.Label, nil
	}
	return "", disposition.ErrDispositionCodeInvalid
}

func (s *Service) queueRequiresDisposition(ctx context.Context, domain, queueName string) bool {
	if s.queues == nil || queueName == "" {
		return false
	}
	def, err := s.queues.LoadQueue(ctx, domain, queueName)
	if err != nil {
		return false
	}
	return def.DispositionRequired
}
