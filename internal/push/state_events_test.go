package push

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/events"
)

func TestHubCallAndMonitorStateEvents(t *testing.T) {
	broker, hub, _ := newTestPush(t, HubOptions{})
	hub.RegisterSnapshot(events.TypeCallState, &fakeSnapshotProvider{
		snapshot: Snapshot{Items: []json.RawMessage{json.RawMessage(`{"call_id":"call-1","node":"fs1"}`)}, Revision: 1},
	})
	hub.RegisterSnapshot(events.TypeMonitorState, &fakeSnapshotProvider{
		snapshot: Snapshot{Items: []json.RawMessage{json.RawMessage(`{"id":"mon-1","target_call_id":"call-1"}`)}, Revision: 1},
	})
	client := testClient(t, hub, "example.com", 1)

	sendFrame(t, client, `{"op":"subscribe","id":"calls-live","types":["call.state.changed"],"filter":{"device_numbers":["2001"],"queue_names":["sales"],"user_ids":[7],"call_ids":["call-1"]}}`)
	if frame := readTestFrame(t, client); frame.Op != opAck || frame.ID != "calls-live" {
		t.Fatalf("unexpected call ack: %+v", frame)
	}
	if frame := readTestFrame(t, client); frame.Op != opSnapshot || frame.Type != events.TypeCallState || frame.Revision != 1 {
		t.Fatalf("unexpected call snapshot: %+v", frame)
	}

	publishJSON(t, broker, events.TypeCallState, "example.com", events.CallStateChange{
		Action: events.ActionUpsert, Key: "fs1:call-1", CallID: "call-1", Node: "fs1", Revision: 2,
		UserIDs: []uint64{7}, DeviceNumbers: []string{"2001"}, QueueNames: []string{"sales"},
		State: json.RawMessage(`{"call_id":"call-1","node":"fs1","state":"bridged"}`),
	})
	frame := readTestFrame(t, client)
	if frame.Op != opDelta || frame.Type != events.TypeCallState || frame.Revision != 2 {
		t.Fatalf("unexpected call delta: %+v", frame)
	}
	var delta events.Delta
	if err := json.Unmarshal(frame.Data, &delta); err != nil || len(delta.Upsert) != 1 {
		t.Fatalf("delta = %s err=%v", frame.Data, err)
	}

	// Filtered out event (different device/queue/call) is not sent.
	publishJSON(t, broker, events.TypeCallState, "example.com", events.CallStateChange{
		Action: events.ActionUpsert, Key: "fs1:call-2", CallID: "call-2", Revision: 3,
		DeviceNumbers: []string{"9999"}, QueueNames: []string{"sales"}, UserIDs: []uint64{7},
		State: json.RawMessage(`{"call_id":"call-2"}`),
	})
	expectNoFrame(t, client, 50*time.Millisecond)

	// Remove event matches using metadata and removes the key.
	publishJSON(t, broker, events.TypeCallState, "example.com", events.CallStateChange{
		Action: events.ActionRemove, Key: "fs1:call-1", CallID: "call-1", Revision: 4,
		UserIDs: []uint64{7}, DeviceNumbers: []string{"2001"}, QueueNames: []string{"sales"},
	})
	frame = readTestFrame(t, client)
	if frame.Op != opDelta || frame.Revision != 4 {
		t.Fatalf("unexpected remove delta: %+v", frame)
	}
	if err := json.Unmarshal(frame.Data, &delta); err != nil || len(delta.Remove) != 1 || delta.Remove[0] != "fs1:call-1" {
		t.Fatalf("remove delta = %s err=%v", frame.Data, err)
	}

	// Monitor state subscription snapshot and delta.
	sendFrame(t, client, `{"op":"subscribe","id":"monitors-live","types":["monitor.state.changed"],"filter":{"call_ids":["call-1"],"device_numbers":["1001"]}}`)
	if frame := readTestFrame(t, client); frame.Op != opAck || frame.ID != "monitors-live" {
		t.Fatalf("unexpected monitor ack: %+v", frame)
	}
	if frame := readTestFrame(t, client); frame.Op != opSnapshot || frame.Type != events.TypeMonitorState {
		t.Fatalf("unexpected monitor snapshot: %+v", frame)
	}
	publishJSON(t, broker, events.TypeMonitorState, "example.com", events.MonitorStateChange{
		Action: events.ActionUpsert, Key: "mon-1", CallID: "call-1", Revision: 2,
		DeviceNumbers: []string{"1001", "2001"}, State: json.RawMessage(`{"id":"mon-1","mode":"barge"}`),
	})
	frame = readTestFrame(t, client)
	if frame.Op != opDelta || frame.Type != events.TypeMonitorState {
		t.Fatalf("unexpected monitor delta: %+v", frame)
	}

	// Historical call.* wildcard must not attach call.state.changed snapshots.
	client2 := testClient(t, hub, "example.com", 2)
	sendFrame(t, client2, `{"op":"subscribe","id":"events","types":["call.*"]}`)
	if frame := readTestFrame(t, client2); frame.Op != opAck || frame.ID != "events" {
		t.Fatalf("unexpected call.* ack: %+v", frame)
	}
	expectNoFrame(t, client2, 50*time.Millisecond)
	_ = context.Background()
}
