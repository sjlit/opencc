package queueservice

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/sjlit/opencc/internal/configstate"
	"github.com/sjlit/opencc/internal/identity"
	"github.com/sjlit/opencc/internal/queue"
)

type fakeStore struct {
	defs            map[string]queue.QueueDefinition
	created         *queue.QueueDefinition
	updated         *queue.QueueDefinition
	replacedMembers []queue.QueueMember
	replacedVersion uint64
	deleted         string
	err             error
	loadErr         error
}

func newFakeStore() *fakeStore {
	return &fakeStore{defs: map[string]queue.QueueDefinition{}}
}

func queueKey(domain, name string) string { return domain + "/" + name }

func (f *fakeStore) LoadQueue(_ context.Context, domain, name string) (*queue.QueueDefinition, error) {
	if f.loadErr != nil {
		return nil, f.loadErr
	}
	if f.err != nil {
		return nil, f.err
	}
	def, ok := f.defs[queueKey(domain, name)]
	if !ok {
		return nil, queue.ErrQueueNotFound
	}
	return &def, nil
}

func (f *fakeStore) ListQueues(_ context.Context, domain string) ([]queue.QueueDefinition, error) {
	if f.err != nil {
		return nil, f.err
	}
	var result []queue.QueueDefinition
	for _, def := range f.defs {
		if def.Domain == domain {
			result = append(result, def)
		}
	}
	return result, nil
}

func (f *fakeStore) ListQueuesPage(_ context.Context, filter queue.QueueListFilter) ([]queue.QueueDefinition, int64, error) {
	if f.err != nil {
		return nil, 0, f.err
	}
	var result []queue.QueueDefinition
	for _, def := range f.defs {
		if def.Domain == filter.Domain {
			result = append(result, def)
		}
	}
	return result, int64(len(result)), nil
}

func (f *fakeStore) CreateQueue(_ context.Context, def queue.QueueDefinition) error {
	if f.err != nil {
		return f.err
	}
	key := queueKey(def.Domain, def.Name)
	if _, ok := f.defs[key]; ok {
		return queue.ErrQueueExists
	}
	def.Revision = 1
	f.defs[key] = def
	f.created = &def
	return nil
}

func (f *fakeStore) UpdateQueue(_ context.Context, def queue.QueueDefinition) error {
	if f.err != nil {
		return f.err
	}
	key := queueKey(def.Domain, def.Name)
	existing, ok := f.defs[key]
	if !ok {
		return queue.ErrQueueNotFound
	}
	if def.Revision != existing.Revision {
		return configstate.ErrRevisionConflict
	}
	def.Revision = existing.Revision + 1
	f.defs[key] = def
	f.updated = &def
	return nil
}

func (f *fakeStore) ReplaceMembers(_ context.Context, domain, name string, members []queue.QueueMember, expectedVersion uint64) error {
	if f.err != nil {
		return f.err
	}
	key := queueKey(domain, name)
	def, ok := f.defs[key]
	if !ok {
		return queue.ErrQueueNotFound
	}
	if expectedVersion != def.Revision {
		return configstate.ErrRevisionConflict
	}
	def.Members = members
	def.Revision++
	f.defs[key] = def
	f.replacedMembers = members
	f.replacedVersion = expectedVersion
	return nil
}

func (f *fakeStore) DeleteQueue(_ context.Context, domain, name string) error {
	if f.err != nil {
		return f.err
	}
	key := queueKey(domain, name)
	if _, ok := f.defs[key]; !ok {
		return queue.ErrQueueNotFound
	}
	delete(f.defs, key)
	f.deleted = key
	return nil
}

type fakeUsers map[uint64]identity.User

func (f fakeUsers) GetUserByID(_ context.Context, id uint64) (*identity.User, error) {
	user, ok := f[id]
	if !ok {
		return nil, identity.ErrUserNotFound
	}
	return &user, nil
}

type fakeNotifier struct{ notifies int }

func (f *fakeNotifier) Notify() { f.notifies++ }

func validQueue() queue.QueueDefinition {
	return queue.QueueDefinition{
		Domain: "Example.COM", Name: " support ",
		Enabled: true,
		Members: []queue.QueueMember{{UserID: 7, Penalty: -2, Enabled: true}},
	}
}

func TestCreateQueueNormalizesAndNotifies(t *testing.T) {
	store := newFakeStore()
	notifier := &fakeNotifier{}
	users := fakeUsers{7: {ID: 7, Domain: "example.com", Enabled: true, ACDEnabled: true}}
	service := New(Options{Store: store, Users: users, Config: notifier})
	def, err := service.CreateQueue(context.Background(), validQueue())
	if err != nil {
		t.Fatal(err)
	}
	if def.Name != "support" || def.Domain != "example.com" || def.Revision != 1 {
		t.Fatalf("created = %+v", def)
	}
	if def.Strategy != queue.StrategyLongestIdle || def.MaxWait != queue.DefaultMaxWait {
		t.Fatalf("defaults missing: %+v", def)
	}
	if len(def.Members) != 1 || def.Members[0].Penalty != 0 || !def.Members[0].Enabled {
		t.Fatalf("members = %+v", def.Members)
	}
	if notifier.notifies != 1 {
		t.Fatalf("notifies = %d, want 1", notifier.notifies)
	}
	if store.created == nil || store.created.Name != "support" {
		t.Fatalf("stored = %+v", store.created)
	}
}

func TestCreateQueueRejectsInvalidMembers(t *testing.T) {
	cases := []struct {
		name string
		user identity.User
		want string
	}{
		{"missing", identity.User{}, "user 7 not found"},
		{"wrong domain", identity.User{ID: 7, Domain: "other.com", Enabled: true, ACDEnabled: true}, "not in the queue domain"},
		{"disabled", identity.User{ID: 7, Domain: "example.com", Enabled: true, ACDEnabled: false}, "not enabled for ACD"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := newFakeStore()
			notifier := &fakeNotifier{}
			var users fakeUsers
			if tc.name != "missing" {
				users = fakeUsers{7: tc.user}
			} else {
				users = fakeUsers{}
			}
			service := New(Options{Store: store, Users: users, Config: notifier})
			_, err := service.CreateQueue(context.Background(), validQueue())
			if !errors.Is(err, queue.ErrQueueMemberInvalid) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want ErrQueueMemberInvalid containing %q", err, tc.want)
			}
			if store.created != nil || notifier.notifies != 0 {
				t.Fatalf("invalid queue wrote or notified: store=%+v notifies=%d", store.created, notifier.notifies)
			}
		})
	}
}

func TestCreateQueueDoesNotNotifyOnStoreError(t *testing.T) {
	store := newFakeStore()
	store.err = errors.New("db down")
	notifier := &fakeNotifier{}
	service := New(Options{Store: store, Config: notifier})
	if _, err := service.CreateQueue(context.Background(), validQueue()); err == nil {
		t.Fatal("expected store error")
	}
	if notifier.notifies != 0 {
		t.Fatalf("notifies = %d, want 0", notifier.notifies)
	}
}

func TestUpdateQueuePreservesIdentityAndRequiresRevision(t *testing.T) {
	store := newFakeStore()
	notifier := &fakeNotifier{}
	service := New(Options{Store: store, Config: notifier})
	created, err := service.CreateQueue(context.Background(), validQueue())
	if err != nil {
		t.Fatal(err)
	}
	if notifier.notifies != 1 {
		t.Fatalf("initial notifies = %d", notifier.notifies)
	}
	_, err = service.UpdateQueue(context.Background(), "example.com", "support", queue.QueueDefinition{Name: "other", Enabled: true})
	if !errors.Is(err, configstate.ErrRevisionRequired) {
		t.Fatalf("missing revision error = %v", err)
	}
	if notifier.notifies != 1 {
		t.Fatal("missing revision notified")
	}
	updated, err := service.UpdateQueue(context.Background(), "example.com", "support", queue.QueueDefinition{
		Name: "other", Strategy: queue.StrategyRoundRobin, MaxWait: 30 * 1e9, Enabled: false, Revision: created.Revision,
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Name != "support" || updated.Domain != "example.com" || updated.Revision != 2 {
		t.Fatalf("updated = %+v", updated)
	}
	if updated.Strategy != queue.StrategyRoundRobin || updated.Enabled {
		t.Fatalf("update fields = %+v", updated)
	}
	if notifier.notifies != 2 {
		t.Fatalf("notifies = %d, want 2", notifier.notifies)
	}
}

func TestReplaceQueueMembersNormalizesValidatesAndNotifies(t *testing.T) {
	store := newFakeStore()
	notifier := &fakeNotifier{}
	users := fakeUsers{7: {ID: 7, Domain: "example.com", Enabled: true, ACDEnabled: true}}
	service := New(Options{Store: store, Users: users, Config: notifier})
	created, err := service.CreateQueue(context.Background(), validQueue())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.ReplaceQueueMembers(context.Background(), "example.com", "support",
		[]queue.QueueMember{{UserID: 7, Enabled: true}}, 0); !errors.Is(err, configstate.ErrRevisionRequired) {
		t.Fatalf("zero revision error = %v", err)
	}
	if store.replacedMembers != nil {
		t.Fatal("zero revision replaced members")
	}
	updated, err := service.ReplaceQueueMembers(context.Background(), "example.com", "support",
		[]queue.QueueMember{{UserID: 7, Penalty: -1, Enabled: true}, {UserID: 7, Penalty: 5, Enabled: false}}, created.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if len(updated.Members) != 1 || updated.Members[0].Penalty != 0 || !updated.Members[0].Enabled {
		t.Fatalf("members = %+v", updated.Members)
	}
	if store.replacedVersion != created.Revision || notifier.notifies != 2 {
		t.Fatalf("store=%+v notifies=%d", store, notifier.notifies)
	}
}

func TestDeleteQueueNotifiesAndReturnsDeletedDefinition(t *testing.T) {
	store := newFakeStore()
	notifier := &fakeNotifier{}
	service := New(Options{Store: store, Config: notifier})
	if _, err := service.CreateQueue(context.Background(), validQueue()); err != nil {
		t.Fatal(err)
	}
	deleted, err := service.DeleteQueue(context.Background(), "example.com", "support")
	if err != nil {
		t.Fatal(err)
	}
	if deleted.Name != "support" || store.deleted != "example.com/support" {
		t.Fatalf("deleted = %+v store=%+v", deleted, store)
	}
	if notifier.notifies != 2 {
		t.Fatalf("notifies = %d, want 2", notifier.notifies)
	}
	if _, err := service.DeleteQueue(context.Background(), "example.com", "support"); !errors.Is(err, queue.ErrQueueNotFound) {
		t.Fatalf("second delete error = %v", err)
	}
}
