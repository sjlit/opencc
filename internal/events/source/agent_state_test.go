package source

import (
	"context"
	"encoding/json"
	"sync"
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
	list := f.views[domain]
	out := make([]telephony.AgentView, len(list))
	copy(out, list)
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
	list := f.users[domain]
	out := make([]store.User, len(list))
	copy(out, list)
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

func agentStateEvents(t *testing.T, list []events.Event) []events.AgentStateChange {
	t.Helper()
	out := make([]events.AgentStateChange, 0, len(list))
	for _, event := range list {
		if event.Type != events.TypeDeviceState {
			t.Fatalf("unexpected event type %s", event.Type)
		}
		if event.Domain != "example.com" {
			t.Fatalf("unexpected domain %s", event.Domain)
		}
		var change events.AgentStateChange
		if err := json.Unmarshal(event.Data, &change); err != nil {
			t.Fatal(err)
		}
		out = append(out, change)
	}
	return out
}

func TestAgentStateWatcherSnapshotAndDeltas(t *testing.T) {
	users := &fakeUsers{}
	users.set("example.com",
		store.User{ID: 1, Domain: "example.com", Username: "a1", DisplayName: "Agent 1", Role: store.UserRoleAgent, Enabled: true, ACDEnabled: true},
		store.User{ID: 2, Domain: "example.com", Username: "a2", DisplayName: "Agent 2", Role: store.UserRoleAgent, Enabled: true, ACDEnabled: true},
		// Non-agent and disabled users are not part of the directory.
		store.User{ID: 3, Domain: "example.com", Username: "sup", Role: store.UserRoleSupervisor, Enabled: true, ACDEnabled: true},
		store.User{ID: 4, Domain: "example.com", Username: "off", Role: store.UserRoleAgent, Enabled: false, ACDEnabled: true},
	)
	views := &fakeViews{}
	views.set("example.com", telephony.AgentView{
		UserID: 1, Domain: "example.com", ACDState: telephony.AcdAvailable,
		CurrentDeviceNumber: "1001", Registered: true, Registrar: "fs1",
		StateSince: time.Now().UTC(),
	})
	pub := &capturePublisher{}
	watcher := NewAgentStateWatcher(AgentStateWatcherOptions{
		Domains:   []string{"example.com"},
		Views:     views,
		Users:     users,
		Publisher: pub,
	})
	ctx := context.Background()
	watcher.Init(ctx)

	if len(pub.take()) != 0 {
		t.Fatal("Init must not publish events")
	}
	items, rev := watcher.Snapshot("example.com", events.Filter{})
	if rev != 0 || len(items) != 2 {
		t.Fatalf("snapshot len=%d rev=%d", len(items), rev)
	}
	if items[0].UserID != 1 || items[0].ACDState != string(telephony.AcdAvailable) ||
		items[0].Username != "a1" || items[1].UserID != 2 || items[1].ACDState != string(telephony.AcdLoggedOut) {
		t.Fatalf("unexpected snapshot: %+v", items)
	}

	// Pause agent 1: one upsert with a complete state and revision 1.
	pausedAt := time.Now().UTC()
	views.set("example.com", telephony.AgentView{
		UserID: 1, Domain: "example.com", ACDState: telephony.AcdPaused,
		PauseReason: "break", StateSince: pausedAt,
		CurrentDeviceNumber: "1001", Registered: true,
	})
	watcher.tick(ctx)
	changes := agentStateEvents(t, pub.take())
	if len(changes) != 1 {
		t.Fatalf("changes = %d: %+v", len(changes), changes)
	}
	change := changes[0]
	if change.Action != events.ActionUpsert || change.Key != "1" || change.UserID != 1 ||
		change.Revision != 1 || change.State == nil || change.State.ACDState != string(telephony.AcdPaused) ||
		change.State.PauseReason != "break" || change.State.Revision != 1 {
		t.Fatalf("unexpected change: %+v", change)
	}
	items, rev = watcher.Snapshot("example.com", events.Filter{UserIDs: []uint64{1}})
	if rev != 1 || len(items) != 1 || items[0].Revision != 1 {
		t.Fatalf("snapshot after change len=%d rev=%d %+v", len(items), rev, items)
	}

	// No change -> no event and no revision bump.
	watcher.tick(ctx)
	if got := pub.take(); len(got) != 0 {
		t.Fatalf("unexpected events on idle tick: %+v", got)
	}
	if _, rev = watcher.Snapshot("example.com", events.Filter{}); rev != 1 {
		t.Fatalf("revision changed on idle tick: %d", rev)
	}

	// Remove agent 2 from the directory -> remove event with revision 2.
	users.set("example.com",
		store.User{ID: 1, Domain: "example.com", Username: "a1", DisplayName: "Agent 1", Role: store.UserRoleAgent, Enabled: true, ACDEnabled: true},
	)
	watcher.refreshDirectory(ctx)
	watcher.tick(ctx)
	changes = agentStateEvents(t, pub.take())
	if len(changes) != 1 || changes[0].Action != events.ActionRemove || changes[0].Key != "2" || changes[0].Revision != 2 {
		t.Fatalf("unexpected removal: %+v", changes)
	}
	items, rev = watcher.Snapshot("example.com", events.Filter{})
	if rev != 2 || len(items) != 1 || items[0].UserID != 1 {
		t.Fatalf("snapshot after removal len=%d rev=%d", len(items), rev)
	}
}

func TestAgentStateWatcherTimeDerivedChange(t *testing.T) {
	users := &fakeUsers{}
	users.set("example.com", store.User{
		ID: 1, Domain: "example.com", Username: "a1", Role: store.UserRoleAgent, Enabled: true, ACDEnabled: true,
	})
	until := time.Now().UTC().Add(2 * time.Second)
	views := &fakeViews{}
	views.set("example.com", telephony.AgentView{
		UserID: 1, Domain: "example.com", ACDState: telephony.AcdWrapUp,
		CurrentDeviceNumber: "1001", Registered: true, WrapUpUntil: &until,
	})
	pub := &capturePublisher{}
	watcher := NewAgentStateWatcher(AgentStateWatcherOptions{
		Domains: []string{"example.com"}, Views: views, Users: users, Publisher: pub,
	})
	watcher.Init(context.Background())

	// Once the wrap-up window passes the computed view changes to available.
	views.set("example.com", telephony.AgentView{
		UserID: 1, Domain: "example.com", ACDState: telephony.AcdAvailable,
		CurrentDeviceNumber: "1001", Registered: true,
	})
	watcher.tick(context.Background())
	changes := agentStateEvents(t, pub.take())
	if len(changes) != 1 || changes[0].State == nil || changes[0].State.ACDState != string(telephony.AcdAvailable) {
		t.Fatalf("unexpected time-derived change: %+v", changes)
	}
}
