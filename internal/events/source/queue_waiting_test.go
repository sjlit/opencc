package source

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/acd"
	"github.com/sjlit/opencc/internal/events"
)

type fakeWaitingSource struct {
	mu    sync.Mutex
	calls map[string][]acd.WaitingCall
	err   error
}

func (f *fakeWaitingSource) WaitingCalls(_ context.Context, domain string) ([]acd.WaitingCall, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	out := append([]acd.WaitingCall(nil), f.calls[domain]...)
	return out, nil
}

func (f *fakeWaitingSource) set(domain string, calls ...acd.WaitingCall) {
	f.mu.Lock()
	if f.calls == nil {
		f.calls = make(map[string][]acd.WaitingCall)
	}
	f.calls[domain] = calls
	f.mu.Unlock()
}

func queueWaitingChanges(t *testing.T, list []events.Event) []events.QueueWaitingChange {
	t.Helper()
	out := make([]events.QueueWaitingChange, 0, len(list))
	for _, event := range list {
		if event.Type != events.TypeQueueWaiting {
			t.Fatalf("unexpected event type %s", event.Type)
		}
		var change events.QueueWaitingChange
		if err := json.Unmarshal(event.Data, &change); err != nil {
			t.Fatal(err)
		}
		out = append(out, change)
	}
	return out
}

func TestQueueWaitingWatcherSnapshotAndDeltas(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	src := &fakeWaitingSource{calls: make(map[string][]acd.WaitingCall)}
	src.set("example.com",
		acd.WaitingCall{
			CallID: "call-b", Node: "fs1", QueueAttemptID: "attempt-b", QueueName: "sales",
			Caller: "13800000002", Callee: "400", Direction: "inbound",
			EnqueuedAt: now, MaxWait: 120 * time.Second,
		},
		acd.WaitingCall{
			CallID: "call-a", Node: "fs1", QueueAttemptID: "attempt-a", QueueName: "support",
			Caller: "13800000001", Callee: "400", Direction: "inbound",
			EnqueuedAt: now.Add(-time.Second), MaxWait: 60 * time.Second,
		},
	)
	pub := &capturePublisher{}
	watcher := NewQueueWaitingWatcher(QueueWaitingWatcherOptions{
		Domains: []string{"example.com"}, Source: src, Publisher: pub,
	})
	ctx := context.Background()
	watcher.Init(ctx)
	if len(pub.take()) != 0 {
		t.Fatal("Init must not publish")
	}
	items, rev := watcher.Snapshot("example.com", events.Filter{})
	if rev != 0 || len(items) != 2 {
		t.Fatalf("snapshot len=%d rev=%d", len(items), rev)
	}
	if items[0].QueueName != "sales" || items[1].QueueName != "support" {
		t.Fatalf("snapshot not sorted by queue: %+v", items)
	}
	if items[0].MaxWaitSeconds != 120 || items[0].Caller != "13800000002" || items[0].QueueAttemptID != "attempt-b" {
		t.Fatalf("unexpected waiting detail: %+v", items[0])
	}

	// offer call-b (removed from waiting), update call-a caller and add call-c.
	src.set("example.com",
		acd.WaitingCall{
			CallID: "call-a", Node: "fs1", QueueAttemptID: "attempt-a", QueueName: "support",
			Caller: "13900000001", Callee: "400", Direction: "inbound",
			EnqueuedAt: now.Add(-time.Second), MaxWait: 60 * time.Second,
		},
		acd.WaitingCall{
			CallID: "call-c", Node: "fs1", QueueAttemptID: "attempt-c", QueueName: "sales",
			Caller: "13800000003", Callee: "400", Direction: "inbound",
			EnqueuedAt: now, MaxWait: 90 * time.Second,
		},
	)
	watcher.tick(ctx)
	changes := queueWaitingChanges(t, pub.take())
	if len(changes) != 3 {
		t.Fatalf("changes = %d: %+v", len(changes), changes)
	}
	if changes[0].Action != events.ActionRemove || changes[0].CallID != "call-b" ||
		changes[0].QueueName != "sales" || changes[0].Revision != 1 {
		t.Fatalf("unexpected remove change: %+v", changes[0])
	}
	upserts := map[string]events.QueueWaitingChange{}
	for _, change := range changes[1:] {
		if change.Action != events.ActionUpsert || change.Item == nil || change.Revision != 1 {
			t.Fatalf("unexpected upsert change: %+v", change)
		}
		upserts[change.CallID] = change
	}
	if upserts["call-a"].Item.Caller != "13900000001" || upserts["call-c"].Item.QueueName != "sales" {
		t.Fatalf("unexpected upserts: %+v", upserts)
	}

	items, rev = watcher.Snapshot("example.com", events.Filter{QueueNames: []string{"sales"}})
	if rev != 1 || len(items) != 1 || items[0].CallID != "call-c" {
		t.Fatalf("filtered snapshot: rev=%d items=%+v", rev, items)
	}

	// No changes: no events and no revision bump.
	watcher.tick(ctx)
	if got := pub.take(); len(got) != 0 {
		t.Fatalf("unexpected events on idle tick: %+v", got)
	}
	if _, rev = watcher.Snapshot("example.com", events.Filter{}); rev != 1 {
		t.Fatalf("revision changed on idle tick: %d", rev)
	}
}
