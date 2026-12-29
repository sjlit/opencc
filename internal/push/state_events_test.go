package push

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/realtime/schema"
)

func TestHubCallAndMonitorStateBatches(t *testing.T) {
	hub := newTestPush(t, HubOptions{})
	hub.ApplyState("example.com", schema.TypeCallState, []schema.StateChange{{
		Action: schema.ActionUpsert, Key: "fs1:call-1", CallID: "call-1",
		UserIDs: []uint64{7}, DeviceNumbers: []string{"2001"}, QueueNames: []string{"sales"},
		Item: json.RawMessage(`{"call_id":"call-1","node":"fs1","state":"bridged"}`),
	}})
	hub.ApplyState("example.com", schema.TypeMonitorState, []schema.StateChange{{
		Action: schema.ActionUpsert, Key: "mon-1", CallID: "call-1", DeviceNumbers: []string{"1001", "2001"},
		Item: json.RawMessage(`{"id":"mon-1","target_call_id":"call-1","state":"active"}`),
	}})
	client := testClient(t, hub, "example.com", 1)

	sendFrame(t, client, `{"op":"subscribe","id":"calls-live","types":["call.state.changed"],"filter":{"device_numbers":["2001"],"queue_names":["sales"],"user_ids":[7],"call_ids":["call-1"]}}`)
	if frame := readTestFrame(t, client); frame.Op != opAck || frame.ID != "calls-live" {
		t.Fatalf("unexpected call ack: %+v", frame)
	}
	snapshot := readTestFrame(t, client)
	if snapshot.Op != opSnapshot || snapshot.Type != schema.TypeCallState || snapshot.Revision != 1 {
		t.Fatalf("unexpected call snapshot: %+v", snapshot)
	}

	hub.ApplyState("example.com", schema.TypeCallState, []schema.StateChange{
		{Action: schema.ActionUpsert, Key: "fs1:call-1", CallID: "call-1",
			UserIDs: []uint64{7}, DeviceNumbers: []string{"2001"}, QueueNames: []string{"sales"},
			Item: json.RawMessage(`{"call_id":"call-1","node":"fs1","state":"ending"}`)},
		{Action: schema.ActionUpsert, Key: "fs1:call-2", CallID: "call-2",
			UserIDs: []uint64{7}, DeviceNumbers: []string{"9999"}, QueueNames: []string{"sales"},
			Item: json.RawMessage(`{"call_id":"call-2","node":"fs1","state":"ringing"}`)},
	})
	frame := readTestFrame(t, client)
	if frame.Op != opDelta || frame.Type != schema.TypeCallState || frame.Revision != 2 {
		t.Fatalf("unexpected call delta: %+v", frame)
	}
	var delta schema.Delta
	if err := json.Unmarshal(frame.Data, &delta); err != nil || len(delta.Upsert) != 1 {
		t.Fatalf("delta = %s err=%v", frame.Data, err)
	}
	expectNoFrame(t, client, 40*time.Millisecond)

	// Removing a matched call emits remove using the old entry metadata.
	hub.ApplyState("example.com", schema.TypeCallState, []schema.StateChange{
		{Action: schema.ActionRemove, Key: "fs1:call-1", CallID: "call-1"},
	})
	frame = readTestFrame(t, client)
	if frame.Op != opDelta || frame.Revision != 3 {
		t.Fatalf("unexpected remove delta: %+v", frame)
	}
	delta = schema.Delta{}
	if err := json.Unmarshal(frame.Data, &delta); err != nil || len(delta.Remove) != 1 || delta.Remove[0] != "fs1:call-1" {
		t.Fatalf("remove delta = %s err=%v", frame.Data, err)
	}

	// Monitor state subscription snapshot and delta.
	sendFrame(t, client, `{"op":"subscribe","id":"monitors-live","types":["monitor.state.changed"],"filter":{"call_ids":["call-1"],"device_numbers":["1001"]}}`)
	if frame := readTestFrame(t, client); frame.Op != opAck || frame.ID != "monitors-live" {
		t.Fatalf("unexpected monitor ack: %+v", frame)
	}
	if frame := readTestFrame(t, client); frame.Op != opSnapshot || frame.Type != schema.TypeMonitorState {
		t.Fatalf("unexpected monitor snapshot: %+v", frame)
	}
	hub.ApplyState("example.com", schema.TypeMonitorState, []schema.StateChange{{
		Action: schema.ActionUpsert, Key: "mon-1", CallID: "call-1",
		DeviceNumbers: []string{"1001", "2001"},
		Item:          json.RawMessage(`{"id":"mon-1","mode":"barge"}`),
	}})
	frame = readTestFrame(t, client)
	if frame.Op != opDelta || frame.Type != schema.TypeMonitorState || frame.Revision != 2 {
		t.Fatalf("unexpected monitor delta: %+v", frame)
	}

	// Historical call.* wildcard must not attach call.state.changed snapshots.
	client2 := testClient(t, hub, "example.com", 2)
	sendFrame(t, client2, `{"op":"subscribe","id":"events","types":["call.*"]}`)
	if frame := readTestFrame(t, client2); frame.Op != opAck || frame.ID != "events" {
		t.Fatalf("unexpected call.* ack: %+v", frame)
	}
	expectNoFrame(t, client2, 50*time.Millisecond)
}
