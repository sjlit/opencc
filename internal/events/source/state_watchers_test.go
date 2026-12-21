package source

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/events"
	"github.com/sjlit/opencc/internal/telephony"
)

type fakeCallSource struct {
	infos []telephony.CallInfo
}

func (f *fakeCallSource) Snapshots(_ string, _ string) []telephony.CallInfo {
	return f.infos
}

func TestCallStateWatcherPublishesSnapshotDeltasAndFilters(t *testing.T) {
	src := &fakeCallSource{infos: []telephony.CallInfo{{
		CallID: "call-1", Node: "fs1", Domain: "example.com", State: "ringing", Caller: "1000", Callee: "1001",
		StartedAt: time.Unix(1700000000, 0),
		Legs: []telephony.LegInfo{{
			LegID: "leg-1", State: "ringing", DeviceNumber: "2001", UserID: 7, QueueName: "sales",
		}},
	}}}
	pub := &capturePublisher{}
	watcher := NewCallStateWatcher(CallStateWatcherOptions{
		Domains: []string{"example.com"}, Source: src, Publisher: pub,
	})
	ctx := context.Background()
	watcher.Init(ctx)
	if len(pub.take()) != 0 {
		t.Fatal("Init must not publish")
	}
	items, revision := watcher.Snapshot("example.com", events.Filter{})
	if revision != 0 || len(items) != 1 {
		t.Fatalf("snapshot len=%d revision=%d", len(items), revision)
	}
	var decoded telephony.CallInfo
	if err := json.Unmarshal(items[0], &decoded); err != nil || decoded.CallID != "call-1" {
		t.Fatalf("snapshot item = %s err=%v", items[0], err)
	}
	if items, _ := watcher.Snapshot("example.com", events.Filter{UserIDs: []uint64{8}}); len(items) != 0 {
		t.Fatalf("filter should exclude user 8: %s", items)
	}
	if items, _ := watcher.Snapshot("example.com", events.Filter{DeviceNumbers: []string{"2001"}, QueueNames: []string{"sales"}}); len(items) != 1 {
		t.Fatalf("filter should include device/queue: %s", items)
	}

	// Change call state -> upsert event.
	src.infos[0].State = "bridged"
	items2, err := watcher.fetch("example.com")
	if err != nil {
		t.Fatal(err)
	}
	watcher.apply("example.com", items2, true)
	events1 := pub.take()
	if len(events1) != 1 || events1[0].Type != events.TypeCallState {
		t.Fatalf("unexpected events: %+v", events1)
	}
	var change events.CallStateChange
	if err := json.Unmarshal(events1[0].Data, &change); err != nil {
		t.Fatal(err)
	}
	if change.Action != events.ActionUpsert || change.Key != "fs1:call-1" || change.Revision != 1 ||
		change.CallID != "call-1" || len(change.State) == 0 || len(change.DeviceNumbers) != 1 {
		t.Fatalf("unexpected upsert: %+v", change)
	}
	_, revision = watcher.Snapshot("example.com", events.Filter{})
	if revision != 1 {
		t.Fatalf("revision = %d", revision)
	}

	// Remove call -> remove event carrying metadata for filters.
	src.infos = nil
	items3, _ := watcher.fetch("example.com")
	watcher.apply("example.com", items3, true)
	events2 := pub.take()
	if len(events2) != 1 {
		t.Fatalf("remove events len=%d", len(events2))
	}
	change = events.CallStateChange{}
	if err := json.Unmarshal(events2[0].Data, &change); err != nil {
		t.Fatal(err)
	}
	if change.Action != events.ActionRemove || change.Key != "fs1:call-1" || len(change.State) != 0 || len(change.UserIDs) != 1 {
		t.Fatalf("unexpected remove: %+v", change)
	}
	if items, _ := watcher.Snapshot("example.com", events.Filter{}); len(items) != 0 {
		t.Fatalf("snapshot should be empty after removal: %s", items)
	}
}

type fakeMonitorSource struct {
	sessions []telephony.MonitorState
}

func (f *fakeMonitorSource) List(_ context.Context, _ string, _ bool) []telephony.MonitorState {
	return f.sessions
}

func TestMonitorStateWatcherPublishesChanges(t *testing.T) {
	src := &fakeMonitorSource{sessions: []telephony.MonitorState{{
		ID: "mon-1", Domain: "example.com", Node: "fs1", TargetCallID: "call-1",
		SupervisorDeviceNumber: "1001", TargetDeviceNumber: "2001", Mode: "listen", State: "active",
		RequestedAt: time.Unix(1700000000, 0),
	}}}
	pub := &capturePublisher{}
	watcher := NewMonitorStateWatcher(MonitorStateWatcherOptions{
		Domains: []string{"example.com"}, Source: src, Publisher: pub,
	})
	ctx := context.Background()
	watcher.Init(ctx)
	items, _ := watcher.Snapshot("example.com", events.Filter{CallIDs: []string{"call-1"}})
	if len(items) != 1 {
		t.Fatalf("snapshot len=%d", len(items))
	}
	if items, _ := watcher.Snapshot("example.com", events.Filter{DeviceNumbers: []string{"9999"}}); len(items) != 0 {
		t.Fatalf("device filter should exclude: %s", items)
	}
	src.sessions[0].Mode = "barge"
	next, _ := watcher.fetch(ctx, "example.com")
	watcher.apply("example.com", next, true)
	events1 := pub.take()
	if len(events1) != 1 {
		t.Fatalf("events = %d", len(events1))
	}
	var change events.MonitorStateChange
	if err := json.Unmarshal(events1[0].Data, &change); err != nil {
		t.Fatal(err)
	}
	if change.Action != events.ActionUpsert || change.Key != "mon-1" || change.CallID != "call-1" ||
		change.Revision != 1 || len(change.State) == 0 {
		t.Fatalf("unexpected monitor change: %+v", change)
	}
}
