// Package queueservice owns queue definition validation, membership checks and
// persistence orchestration for the queue administration API.
package queueservice

import (
	"context"
	"errors"
	"fmt"

	"github.com/sjlit/opencc/internal/confignotify"
	"github.com/sjlit/opencc/internal/configstate"
	tenantdomain "github.com/sjlit/opencc/internal/domain"
	"github.com/sjlit/opencc/internal/identity"
	"github.com/sjlit/opencc/internal/queue"
)

type Store interface {
	LoadQueue(ctx context.Context, domain, name string) (*queue.QueueDefinition, error)
	ListQueues(ctx context.Context, domain string) ([]queue.QueueDefinition, error)
	ListQueuesPage(ctx context.Context, filter queue.QueueListFilter) ([]queue.QueueDefinition, int64, error)
	CreateQueue(ctx context.Context, def queue.QueueDefinition) error
	UpdateQueue(ctx context.Context, def queue.QueueDefinition) error
	ReplaceMembers(ctx context.Context, domain, name string, members []queue.QueueMember, expectedVersion uint64) error
	DeleteQueue(ctx context.Context, domain, name string) error
}

type UserLookup interface {
	GetUserByID(ctx context.Context, id uint64) (*identity.User, error)
}

type Options struct {
	Store  Store
	Users  UserLookup
	Config confignotify.Notifier
}

type Service struct {
	store  Store
	users  UserLookup
	config confignotify.Notifier
}

func New(options Options) *Service {
	return &Service{store: options.Store, users: options.Users, config: options.Config}
}

func (s *Service) ListQueues(ctx context.Context, domain string) ([]queue.QueueDefinition, error) {
	return s.store.ListQueues(ctx, domain)
}

func (s *Service) ListQueuesPage(ctx context.Context, filter queue.QueueListFilter) ([]queue.QueueDefinition, int64, error) {
	return s.store.ListQueuesPage(ctx, filter)
}

func (s *Service) LoadQueue(ctx context.Context, domain, name string) (*queue.QueueDefinition, error) {
	return s.store.LoadQueue(ctx, domain, name)
}

func (s *Service) CreateQueue(ctx context.Context, def queue.QueueDefinition) (*queue.QueueDefinition, error) {
	if err := queue.NormalizeQueueDefinition(&def); err != nil {
		return nil, err
	}
	if err := s.validateMembers(ctx, def.Domain, def.Members); err != nil {
		return nil, err
	}
	if err := s.store.CreateQueue(ctx, def); err != nil {
		return nil, err
	}
	confignotify.Notify(ctx, s.config)
	return s.store.LoadQueue(ctx, def.Domain, def.Name)
}

func (s *Service) UpdateQueue(ctx context.Context, domain, name string, def queue.QueueDefinition) (*queue.QueueDefinition, error) {
	existing, err := s.store.LoadQueue(ctx, domain, name)
	if err != nil {
		return nil, err
	}
	if def.Revision == 0 {
		return nil, configstate.ErrRevisionRequired
	}
	def.Domain = existing.Domain
	def.Name = existing.Name
	if err := queue.NormalizeQueueDefinition(&def); err != nil {
		return nil, err
	}
	if err := s.validateMembers(ctx, def.Domain, def.Members); err != nil {
		return nil, err
	}
	if err := s.store.UpdateQueue(ctx, def); err != nil {
		return nil, err
	}
	confignotify.Notify(ctx, s.config)
	return s.store.LoadQueue(ctx, def.Domain, def.Name)
}

func (s *Service) ReplaceQueueMembers(
	ctx context.Context, domain, name string, members []queue.QueueMember, revision uint64,
) (*queue.QueueDefinition, error) {
	existing, err := s.store.LoadQueue(ctx, domain, name)
	if err != nil {
		return nil, err
	}
	members, err = queue.NormalizeQueueMembers(members)
	if err != nil {
		return nil, err
	}
	if err := s.validateMembers(ctx, existing.Domain, members); err != nil {
		return nil, err
	}
	if revision == 0 {
		return nil, configstate.ErrRevisionRequired
	}
	if err := s.store.ReplaceMembers(ctx, existing.Domain, existing.Name, members, revision); err != nil {
		return nil, err
	}
	confignotify.Notify(ctx, s.config)
	return s.store.LoadQueue(ctx, existing.Domain, existing.Name)
}

func (s *Service) DeleteQueue(ctx context.Context, domain, name string) (*queue.QueueDefinition, error) {
	existing, err := s.store.LoadQueue(ctx, domain, name)
	if err != nil {
		return nil, err
	}
	if err := s.store.DeleteQueue(ctx, existing.Domain, existing.Name); err != nil {
		return nil, err
	}
	confignotify.Notify(ctx, s.config)
	return existing, nil
}

func (s *Service) validateMembers(ctx context.Context, domain string, members []queue.QueueMember) error {
	if s.users == nil {
		return nil
	}
	normalized := tenantdomain.Normalize(domain)
	for _, member := range members {
		user, err := s.users.GetUserByID(ctx, member.UserID)
		if err != nil {
			if errors.Is(err, identity.ErrUserNotFound) {
				return &memberValidationError{message: fmt.Sprintf("queue member user %d not found", member.UserID)}
			}
			return err
		}
		if tenantdomain.Normalize(user.Domain) != normalized {
			return &memberValidationError{message: fmt.Sprintf("queue member user %d is not in the queue domain", member.UserID)}
		}
		if member.Enabled && (!user.Enabled || !user.ACDEnabled) {
			return &memberValidationError{message: fmt.Sprintf("queue member user %d is not enabled for ACD", member.UserID)}
		}
	}
	return nil
}

type memberValidationError struct {
	message string
}

func (e *memberValidationError) Error() string { return e.message }
func (e *memberValidationError) Unwrap() error { return queue.ErrQueueMemberInvalid }
