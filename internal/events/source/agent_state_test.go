package source

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/events"
	"github.com/sjlit/opencc/internal/store"
	"github.com/sjlit/opencc/internal/telephony"
)

type fakeViews struct {
	mu    sync.Mutex
	views map[string][]telephony.AgentView
}

func (f *fakeViews) Agents(domain string) []telephony.AgentView {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]telephony.AgentView, len(f.views[domain]))
	copy(out, f.views[domain])
	return out
}

func (f *fakeViews) set(domain string, views ...telephony.AgentView) {
	f.mu.Lock()
	if f.views == nil {
		f.views = make(map[string][]telephony.AgentView)
	}
	f.views[domain] = views
	f.mu.Unlock()
}

type fakeUsers struct {
	mu    sync.Mutex
	users map[string][]store.User
}

func (f *fakeUsers) ListUsers(_ context.Context, domain string) ([]store.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]store.User, len(f.users[domain]))
	copy(out, f.users[domain])
	return out, nil
}

func (f *fakeUsers) set(domain string, users ...store.User) {
	f.mu.Lock()
	if f.users == nil {
		f.users = make(map[string][]store.User)
	}
	f.users[domain] = users
	f.mu.Unlock()
}

func TestAgentStateProjectorDirectoryRuntimeAndDeadline(t *testing.T) {
	users := &fakeUsers{}
	users.set("example.com",
		store.User{ID: 1, Domain: "example.com", Username: "a1", DisplayName: "Agent 1", Role: store.UserRoleAgent, Enabled: true, ACDEnabled: true},
		store.User{ID: 2, Domain: "example.com", Username: "a2", DisplayName: "Agent 2", Role: store.UserRoleAgent, Enabled: true, ACDEnabled: true},
		store.User{ID: 3, Domain: "example.com", Username: "sup", Role: store.UserRoleSupervisor, Enabled: true, ACDEnabled: true},
	)
	views := &fakeViews{}
	views.set("example.com", telephony.AgentView{
		UserID: 1, Domain: "example.com", ACDState: telephony.AcdAvailable,
		CurrentDeviceNumber: "1001", Registered: true, StateSince: time.Now().UTC(),
	})
	sink := &captureStateSink{}
	projector := NewAgentStateProjector(AgentStateProjectorOptions{
		Domains: []string{"example.com"}, Views: views, Users: users, Sink: sink,
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	projector.Init(ctx)
	init := sink.take()
	if len(init) != 1 || len(init[0].changes) != 2 {
		t.Fatalf("init batches: %+v", init)
	}
	var item events.AgentState
	if err := json.Unmarshal(init[0].changes[0].Item, &item); err != nil || item.UserID != 1 ||
		item.ACDState != string(telephony.AcdAvailable) || item.Username != "a1" {
		t.Fatalf("unexpected item: %s err=%v", init[0].changes[0].Item, err)
	}

	go projector.Run(ctx)

	// Runtime pause -> one upsert.
	views.set("example.com", telephony.AgentView{
		UserID: 1, Domain: "example.com", ACDState: telephony.AcdPaused,
		PauseReason: "break", CurrentDeviceNumber: "1001", Registered: true,
		StateSince: time.Now().UTC(),
	})
	projector.NotifyRuntimeChanged()
	batch := waitForBatch(t, sink, time.Second)
	if len(batch.changes) != 1 || batch.changes[0].Action != events.ActionUpsert || batch.changes[0].Key != "1" {
		t.Fatalf("unexpected pause batch: %+v", batch)
	}

	// Directory change removes agent 2.
	users.set("example.com",
		store.User{ID: 1, Domain: "example.com", Username: "a1", DisplayName: "Agent 1", Role: store.UserRoleAgent, Enabled: true, ACDEnabled: true},
	)
	projector.NotifyDirectoryChanged("example.com")
	batch = waitForBatch(t, sink, time.Second)
	if len(batch.changes) != 1 || batch.changes[0].Action != events.ActionRemove || batch.changes[0].Key != "2" {
		t.Fatalf("unexpected directory batch: %+v", batch)
	}

	// Time-derived wrap-up expiry wakes the projector without polling.
	until := time.Now().UTC().Add(60 * time.Millisecond)
	views.set("example.com", telephony.AgentView{
		UserID: 1, Domain: "example.com", ACDState: telephony.AcdWrapUp,
		CurrentDeviceNumber: "1001", Registered: true, WrapUpUntil: &until,
	})
	projector.NotifyRuntimeChanged()
	batch = waitForBatch(t, sink, time.Second)
	if len(batch.changes) != 1 || batch.changes[0].Action != events.ActionUpsert {
		t.Fatalf("unexpected wrapup batch: %+v", batch)
	}
	views.set("example.com", telephony.AgentView{
		UserID: 1, Domain: "example.com", ACDState: telephony.AcdAvailable,
		CurrentDeviceNumber: "1001", Registered: true,
	})
	batch = waitForBatch(t, sink, time.Second)
	var available events.AgentState
	if err := json.Unmarshal(batch.changes[0].Item, &available); err != nil || available.ACDState != string(telephony.AcdAvailable) {
		t.Fatalf("deadline refresh did not publish available: %+v err=%v", batch, err)
	}
}

func TestAgentStateProjectorRegistrationExpiryDeadline(t *testing.T) {
	users := &fakeUsers{}
	users.set("example.com", store.User{
		ID: 1, Domain: "example.com", Username: "a1", Role: store.UserRoleAgent, Enabled: true, ACDEnabled: true,
	})
	expires := time.Now().UTC().Add(60 * time.Millisecond)
	views := &fakeViews{}
	views.set("example.com", telephony.AgentView{
		UserID: 1, Domain: "example.com", ACDState: telephony.AcdAvailable,
		CurrentDeviceNumber: "1001", Registered: true, RegistrationExpiresAt: &expires,
	})
	sink := &captureStateSink{}
	projector := NewAgentStateProjector(AgentStateProjectorOptions{
		Domains: []string{"example.com"}, Views: views, Users: users, Sink: sink,
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	projector.Init(ctx)
	_ = sink.take()
	go projector.Run(ctx)

	// The registry view recomputes registered=false once the deadline passes.
	views.set("example.com", telephony.AgentView{
		UserID: 1, Domain: "example.com", ACDState: telephony.AcdAvailable,
		CurrentDeviceNumber: "1001", Registered: false,
	})
	batch := waitForBatch(t, sink, time.Second)
	var state events.AgentState
	if err := json.Unmarshal(batch.changes[0].Item, &state); err != nil {
		t.Fatal(err)
	}
	if state.Registered {
		t.Fatalf("registration expiry did not publish registered=false: %+v", state)
	}
}

type blockingUserLister struct {
	calls   atomic.Int32
	started chan struct{}
	release chan struct{}
	users   []store.User
}

func (f *blockingUserLister) ListUsers(ctx context.Context, _ string) ([]store.User, error) {
	if f.calls.Add(1) == 1 {
		return f.users, nil
	}
	select {
	case f.started <- struct{}{}:
	default:
	}
	select {
	case <-f.release:
		return f.users, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestAgentStateProjectorDirectoryLoadDoesNotBlockRuntimeRefresh(t *testing.T) {
	users := &blockingUserLister{
		started: make(chan struct{}, 1),
		release: make(chan struct{}),
		users: []store.User{{
			ID: 1, Domain: "example.com", Username: "a1", Role: store.UserRoleAgent, Enabled: true, ACDEnabled: true,
		}},
	}
	views := &fakeViews{}
	views.set("example.com", telephony.AgentView{
		UserID: 1, Domain: "example.com", ACDState: telephony.AcdAvailable,
		CurrentDeviceNumber: "1001", Registered: true,
	})
	sink := &captureStateSink{}
	projector := NewAgentStateProjector(AgentStateProjectorOptions{
		Domains: []string{"example.com"}, Views: views, Users: users, Sink: sink,
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	projector.Init(ctx)
	_ = sink.take()
	go projector.Run(ctx)

	projector.NotifyDirectoryChanged("example.com")
	select {
	case <-users.started:
	case <-time.After(time.Second):
		t.Fatal("directory refresh did not start")
	}
	// Directory query is blocked, but runtime state must still refresh.
	views.set("example.com", telephony.AgentView{
		UserID: 1, Domain: "example.com", ACDState: telephony.AcdPaused,
		CurrentDeviceNumber: "1001", Registered: true, PauseReason: "break",
	})
	projector.NotifyRuntimeChanged()
	batch := waitForBatch(t, sink, time.Second)
	if len(batch.changes) != 1 || batch.changes[0].Action != events.ActionUpsert {
		t.Fatalf("unexpected runtime batch: %+v", batch)
	}
	close(users.release)
}
