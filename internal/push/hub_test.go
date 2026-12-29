package push

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/realtime/schema"

	"github.com/sjlit/opencc/internal/events"
	"github.com/sjlit/opencc/internal/identity"
)

type testFrame struct {
	Op       string          `json:"op"`
	ID       string          `json:"id"`
	Action   string          `json:"action"`
	Code     string          `json:"code"`
	Message  string          `json:"message"`
	Type     string          `json:"type"`
	Revision uint64          `json:"revision"`
	Data     json.RawMessage `json:"data"`
}

func newTestPush(t *testing.T, opts HubOptions) *Hub {
	t.Helper()
	if opts.MinInterval == 0 {
		opts.MinInterval = 10 * time.Millisecond
	}
	if opts.MaxInterval == 0 {
		opts.MaxInterval = time.Second
	}
	if opts.FlushTick == 0 {
		opts.FlushTick = 5 * time.Millisecond
	}
	hub := NewHub(opts)
	ctx, cancel := context.WithCancel(context.Background())
	if err := hub.Start(ctx); err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		hub.Close()
		cancel()
	})
	return hub
}

func testClient(t *testing.T, hub *Hub, domain string, userID uint64) *Client {
	t.Helper()
	return testPrincipalClient(t, hub, identity.Principal{
		UserID: userID, Username: "tester", Domain: domain, Permissions: map[string]struct{}{"monitor.agent.view": {}, "monitor.realtime.view": {}, "monitor.wallboard.view": {}, "monitor.queue.view": {}, "monitor.call.view": {}}, Enabled: true,
	})
}

func testAgentClient(t *testing.T, hub *Hub, domain string, userID uint64, device string) *Client {
	t.Helper()
	return testPrincipalClient(t, hub, identity.Principal{
		UserID: userID, Username: "agent", Domain: domain, Permissions: map[string]struct{}{},
		PrimaryDeviceNumber: device, Enabled: true,
	})
}

func testPrincipalClient(t *testing.T, hub *Hub, principal identity.Principal) *Client {
	t.Helper()
	client, err := hub.Connect(context.Background(), principal)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	return client
}

func readTestFrame(t *testing.T, client *Client) testFrame {
	t.Helper()
	select {
	case raw := <-client.Outbound():
		var frame testFrame
		if err := json.Unmarshal(raw, &frame); err != nil {
			t.Fatalf("decode frame %s: %v", raw, err)
		}
		return frame
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for push frame")
		return testFrame{}
	}
}

func expectNoFrame(t *testing.T, client *Client, wait time.Duration) {
	t.Helper()
	select {
	case raw := <-client.Outbound():
		t.Fatalf("unexpected frame: %s", raw)
	case <-time.After(wait):
	}
}

func sendFrame(t *testing.T, client *Client, raw string) {
	t.Helper()
	client.HandleFrame(context.Background(), []byte(raw))
}

func publishEvent(t *testing.T, hub *Hub, eventType, domain string, payload any) events.Event {
	t.Helper()
	event, err := events.NewEvent(eventType, domain, payload)
	if err != nil {
		t.Fatal(err)
	}
	if err := hub.Publish(context.Background(), event); err != nil {
		t.Fatal(err)
	}
	return event
}

func TestHubCallEventDedupeAndUnsubscribe(t *testing.T) {
	hub := newTestPush(t, HubOptions{})
	client := testClient(t, hub, "example.com", 1)

	sendFrame(t, client, `{"op":"subscribe","id":"s1","types":["call.*"],"filter":{"user_ids":[1]}}`)
	if frame := readTestFrame(t, client); frame.Op != opAck || frame.ID != "s1" {
		t.Fatalf("unexpected ack: %+v", frame)
	}
	sendFrame(t, client, `{"op":"subscribe","id":"s2","types":["call.answered"],"filter":{"user_ids":[1]}}`)
	if frame := readTestFrame(t, client); frame.Op != opAck || frame.ID != "s2" {
		t.Fatalf("unexpected ack: %+v", frame)
	}

	publishEvent(t, hub, schema.TypeCallAnswered, "example.com", map[string]any{
		"call_id": "c1", "user_id": 1, "device_number": "1001", "queue_name": "sales",
	})
	frame := readTestFrame(t, client)
	if frame.Op != opEvent || frame.Type != schema.TypeCallAnswered || frame.ID == "" {
		t.Fatalf("unexpected event frame: %+v", frame)
	}
	// Both subscriptions match the event but it is delivered once.
	expectNoFrame(t, client, 50*time.Millisecond)

	// Different agent, different domain and non-subscribed type are not sent.
	publishEvent(t, hub, schema.TypeCallAssigned, "example.com", map[string]any{
		"call_id": "c2", "user_id": 2, "device_number": "1002", "queue_name": "sales",
	})
	publishEvent(t, hub, schema.TypeCallHungup, "other.com", map[string]any{
		"call_id": "c1", "user_id": 1, "device_number": "1001", "queue_name": "sales",
	})
	expectNoFrame(t, client, 100*time.Millisecond)

	sendFrame(t, client, `{"op":"unsubscribe","id":"s1"}`)
	if frame := readTestFrame(t, client); frame.Op != opUnsubscribed || frame.ID != "s1" {
		t.Fatalf("unexpected unsubscribe frame: %+v", frame)
	}
	publishEvent(t, hub, schema.TypeCallAssigned, "example.com", map[string]any{
		"call_id": "c3", "user_id": 1, "device_number": "1001", "queue_name": "sales",
	})
	expectNoFrame(t, client, 50*time.Millisecond)
	publishEvent(t, hub, schema.TypeCallAnswered, "example.com", map[string]any{
		"call_id": "c3", "user_id": 1, "device_number": "1001", "queue_name": "sales",
	})
	if frame := readTestFrame(t, client); frame.Op != opEvent || frame.Type != schema.TypeCallAnswered {
		t.Fatalf("unexpected event after unsubscribe: %+v", frame)
	}
}

func TestHubStateBatchIsOneDeltaPerRevision(t *testing.T) {
	hub := newTestPush(t, HubOptions{})
	client := testClient(t, hub, "example.com", 1)

	// Seed two agents before subscribing.
	hub.ApplyState("example.com", schema.TypeDeviceState, []schema.StateChange{
		{Action: schema.ActionUpsert, Key: "1", UserID: 1, DeviceNumbers: []string{"1001"},
			Item: json.RawMessage(`{"user_id":1,"acd_state":"available"}`)},
		{Action: schema.ActionUpsert, Key: "2", UserID: 2, DeviceNumbers: []string{"1002"},
			Item: json.RawMessage(`{"user_id":2,"acd_state":"available"}`)},
	})
	sendFrame(t, client, `{"op":"subscribe","id":"agents","types":["device.state.changed"],"filter":{"user_ids":[1,2]}}`)
	if frame := readTestFrame(t, client); frame.Op != opAck {
		t.Fatalf("unexpected ack: %+v", frame)
	}
	snapshot := readTestFrame(t, client)
	if snapshot.Op != opSnapshot || snapshot.Revision != 1 {
		t.Fatalf("unexpected snapshot: %+v", snapshot)
	}
	if items := decodeRawList(t, snapshot.Data); len(items) != 2 {
		t.Fatalf("snapshot items = %+v", items)
	}

	// One batch changing two matching agents and one filtered-out agent must
	// produce exactly one delta with both upserts, not one frame per item.
	hub.ApplyState("example.com", schema.TypeDeviceState, []schema.StateChange{
		{Action: schema.ActionUpsert, Key: "1", UserID: 1, DeviceNumbers: []string{"1001"},
			Item: json.RawMessage(`{"user_id":1,"acd_state":"paused"}`)},
		{Action: schema.ActionUpsert, Key: "2", UserID: 2, DeviceNumbers: []string{"1002"},
			Item: json.RawMessage(`{"user_id":2,"acd_state":"paused"}`)},
		{Action: schema.ActionUpsert, Key: "3", UserID: 3, DeviceNumbers: []string{"1003"},
			Item: json.RawMessage(`{"user_id":3,"acd_state":"paused"}`)},
	})
	delta := readTestFrame(t, client)
	if delta.Op != opDelta || delta.Revision != 2 {
		t.Fatalf("unexpected delta: %+v", delta)
	}
	var payload struct {
		Upsert []map[string]any `json:"upsert"`
		Remove []string         `json:"remove"`
	}
	if err := json.Unmarshal(delta.Data, &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Upsert) != 2 || len(payload.Remove) != 0 {
		t.Fatalf("unexpected delta payload: %+v", payload)
	}
	expectNoFrame(t, client, 50*time.Millisecond)

	// Remove plus another change in one batch is still one frame.
	hub.ApplyState("example.com", schema.TypeDeviceState, []schema.StateChange{
		{Action: schema.ActionRemove, Key: "2", UserID: 2},
		{Action: schema.ActionUpsert, Key: "1", UserID: 1, DeviceNumbers: []string{"1001"},
			Item: json.RawMessage(`{"user_id":1,"acd_state":"available"}`)},
	})
	delta = readTestFrame(t, client)
	if delta.Op != opDelta || delta.Revision != 3 {
		t.Fatalf("unexpected remove delta: %+v", delta)
	}
	payload.Upsert, payload.Remove = nil, nil
	if err := json.Unmarshal(delta.Data, &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Upsert) != 1 || len(payload.Remove) != 1 || payload.Remove[0] != "2" {
		t.Fatalf("unexpected remove payload: %+v", payload)
	}
}

func TestHubIntervalBatchingCoalescesChanges(t *testing.T) {
	hub := newTestPush(t, HubOptions{})
	client := testClient(t, hub, "example.com", 1)
	sendFrame(t, client, `{"op":"subscribe","id":"mon","types":["device.state.changed"],"interval_ms":40}`)
	_ = readTestFrame(t, client) // ack
	_ = readTestFrame(t, client) // initial snapshot

	hub.ApplyState("example.com", schema.TypeDeviceState, []schema.StateChange{
		{Action: schema.ActionUpsert, Key: "1", UserID: 1, Item: json.RawMessage(`{"user_id":1,"acd_state":"paused"}`)},
	})
	hub.ApplyState("example.com", schema.TypeDeviceState, []schema.StateChange{
		{Action: schema.ActionUpsert, Key: "1", UserID: 1, Item: json.RawMessage(`{"user_id":1,"acd_state":"available"}`)},
		{Action: schema.ActionUpsert, Key: "2", UserID: 2, Item: json.RawMessage(`{"user_id":2,"acd_state":"paused"}`)},
	})
	hub.ApplyState("example.com", schema.TypeDeviceState, []schema.StateChange{
		{Action: schema.ActionRemove, Key: "2", UserID: 2},
	})
	delta := readTestFrame(t, client)
	if delta.Op != opDelta || delta.Revision != 3 {
		t.Fatalf("unexpected coalesced delta: %+v", delta)
	}
	var payload struct {
		Upsert []map[string]any `json:"upsert"`
		Remove []string         `json:"remove"`
	}
	if err := json.Unmarshal(delta.Data, &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Upsert) != 1 || payload.Upsert[0]["acd_state"] != "available" ||
		len(payload.Remove) != 1 || payload.Remove[0] != "2" {
		t.Fatalf("unexpected coalesced payload: %+v", payload)
	}
	expectNoFrame(t, client, 80*time.Millisecond)
}

func TestHubFilteredStateTransitionEmitsRemove(t *testing.T) {
	hub := newTestPush(t, HubOptions{})
	client := testClient(t, hub, "example.com", 1)
	hub.ApplyState("example.com", schema.TypeDeviceState, []schema.StateChange{
		{Action: schema.ActionUpsert, Key: "1", UserID: 1, DeviceNumbers: []string{"1001"},
			Item: json.RawMessage(`{"user_id":1,"current_device_number":"1001","acd_state":"available"}`)},
	})
	sendFrame(t, client, `{"op":"subscribe","id":"dev","types":["device.state.changed"],"filter":{"device_numbers":["1001"]}}`)
	_ = readTestFrame(t, client) // ack
	_ = readTestFrame(t, client) // snapshot with user 1

	// Agent changes device; the new state no longer matches the filter, so the
	// client must still receive a remove for the key it previously held.
	hub.ApplyState("example.com", schema.TypeDeviceState, []schema.StateChange{
		{Action: schema.ActionUpsert, Key: "1", UserID: 1, DeviceNumbers: []string{"1002"},
			Item: json.RawMessage(`{"user_id":1,"current_device_number":"1002","acd_state":"available"}`)},
	})
	delta := readTestFrame(t, client)
	if delta.Op != opDelta || delta.Revision != 2 {
		t.Fatalf("unexpected transition delta: %+v", delta)
	}
	var payload struct {
		Upsert []json.RawMessage `json:"upsert"`
		Remove []string          `json:"remove"`
	}
	if err := json.Unmarshal(delta.Data, &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Remove) != 1 || payload.Remove[0] != "1" || len(payload.Upsert) != 0 {
		t.Fatalf("expected remove on filter exit: %+v", payload)
	}

	// Agent 2 enters the filter -> upsert.
	hub.ApplyState("example.com", schema.TypeDeviceState, []schema.StateChange{
		{Action: schema.ActionUpsert, Key: "2", UserID: 2, DeviceNumbers: []string{"1001"},
			Item: json.RawMessage(`{"user_id":2,"current_device_number":"1001","acd_state":"paused"}`)},
	})
	delta = readTestFrame(t, client)
	if delta.Op != opDelta || delta.Revision != 3 {
		t.Fatalf("unexpected enter delta: %+v", delta)
	}
}

func TestHubQueueWaitingFilteredSnapshotAndDelta(t *testing.T) {
	hub := newTestPush(t, HubOptions{})
	client := testClient(t, hub, "example.com", 1)
	hub.ApplyState("example.com", schema.TypeQueueWaiting, []schema.StateChange{
		{Action: schema.ActionUpsert, Key: "c1", CallID: "c1", QueueNames: []string{"sales"},
			Item: json.RawMessage(`{"call_id":"c1","queue_name":"sales","caller":"138"}`)},
		{Action: schema.ActionUpsert, Key: "c2", CallID: "c2", QueueNames: []string{"support"},
			Item: json.RawMessage(`{"call_id":"c2","queue_name":"support","caller":"139"}`)},
	})
	sendFrame(t, client, `{"op":"subscribe","id":"q","types":["queue.waiting.changed"],"filter":{"queue_names":["sales"]}}`)
	_ = readTestFrame(t, client)
	snapshot := readTestFrame(t, client)
	if len(decodeRawList(t, snapshot.Data)) != 1 {
		t.Fatalf("unexpected filtered snapshot: %s", snapshot.Data)
	}
	hub.ApplyState("example.com", schema.TypeQueueWaiting, []schema.StateChange{
		{Action: schema.ActionUpsert, Key: "c3", CallID: "c3", QueueNames: []string{"sales"},
			Item: json.RawMessage(`{"call_id":"c3","queue_name":"sales"}`)},
	})
	frame := readTestFrame(t, client)
	if frame.Op != opDelta || frame.Type != schema.TypeQueueWaiting || frame.Revision != 2 {
		t.Fatalf("unexpected queue delta: %+v", frame)
	}
	var payload struct {
		Upsert []schema.QueueWaitingCall `json:"upsert"`
		Remove []string                  `json:"remove"`
	}
	if err := json.Unmarshal(frame.Data, &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Upsert) != 1 || payload.Upsert[0].CallID != "c3" {
		t.Fatalf("unexpected queue payload: %+v", payload)
	}
}

func TestHubSlowClientIsClosedWithoutBlockingOthers(t *testing.T) {
	hub := newTestPush(t, HubOptions{SendQueueSize: 1})
	slow := testClient(t, hub, "example.com", 1)
	fast := testClient(t, hub, "example.com", 2)
	for _, client := range []*Client{slow, fast} {
		sendFrame(t, client, `{"op":"subscribe","id":"s","types":["call.answered"]}`)
		if frame := readTestFrame(t, client); frame.Op != opAck {
			t.Fatalf("unexpected ack: %+v", frame)
		}
	}
	publishEvent(t, hub, schema.TypeCallAnswered, "example.com", map[string]any{"call_id": "c1", "user_id": 1})
	if frame := readTestFrame(t, fast); frame.Op != opEvent {
		t.Fatalf("fast client frame: %+v", frame)
	}
	publishEvent(t, hub, schema.TypeCallAnswered, "example.com", map[string]any{"call_id": "c2", "user_id": 1})
	if frame := readTestFrame(t, fast); frame.Op != opEvent {
		t.Fatalf("fast client frame: %+v", frame)
	}
	select {
	case <-slow.Done():
	case <-time.After(time.Second):
		t.Fatal("slow client was not closed")
	}
	if code, _ := slow.CloseInfo(); code != CloseTryAgainLater {
		t.Fatalf("slow close code = %d", code)
	}
	publishEvent(t, hub, schema.TypeCallAnswered, "example.com", map[string]any{"call_id": "c3", "user_id": 1})
	if frame := readTestFrame(t, fast); frame.Op != opEvent {
		t.Fatalf("fast client after slow close: %+v", frame)
	}
}

func TestHubProtocolErrorsAndRoleAuthorization(t *testing.T) {
	hub := newTestPush(t, HubOptions{MaxSubscriptions: 1, MaxFilterValues: 1})
	client := testClient(t, hub, "example.com", 1)
	expectError := func(c *Client, raw, wantCode string) testFrame {
		t.Helper()
		sendFrame(t, c, raw)
		frame := readTestFrame(t, c)
		if frame.Op != opError || frame.Code != wantCode {
			t.Fatalf("frame = %+v, want error code %s", frame, wantCode)
		}
		return frame
	}
	expectError(client, `{"op":"subscribe","id":"bad-type","types":["unknown.event"]}`, CodeInvalidType)
	expectError(client, `{"op":"subscribe","id":"bad-json"`, CodeInvalidFrame)
	expectError(client, `{"op":"nope","id":"x"}`, CodeInvalidFrame)
	expectError(client, `{"op":"subscribe","id":"bad-interval","types":["call.*"],"interval_ms":1}`, CodeInvalidInterval)
	expectError(client, `{"op":"subscribe","id":"too-many-values","types":["call.*"],"filter":{"user_ids":[1,2]}}`, CodeLimitExceeded)
	expectError(client, `{"op":"subscribe","id":"wrong-filter-queue","types":["queue.waiting.changed"],"filter":{"user_ids":[1]}}`, CodeInvalidFilter)
	expectError(client, `{"op":"subscribe","id":"wrong-filter-agent","types":["device.state.changed"],"filter":{"queue_names":["sales"]}}`, CodeInvalidFilter)

	sendFrame(t, client, `{"op":"subscribe","id":"ok","types":["device.state.changed"]}`)
	if frame := readTestFrame(t, client); frame.Op != opAck {
		t.Fatalf("expected ack, got %+v", frame)
	}
	if frame := readTestFrame(t, client); frame.Op != opSnapshot {
		t.Fatalf("expected snapshot, got %+v", frame)
	}
	expectError(client, `{"op":"subscribe","id":"ok","types":["call.*"]}`, CodeDuplicate)
	expectError(client, `{"op":"subscribe","id":"second","types":["call.*"]}`, CodeTooManySubs)

	// An agent cannot subscribe to the whole-domain call/agent/monitor stream,
	// and its device-state subscription must be scoped to itself.
	agent := testAgentClient(t, hub, "example.com", 7, "1007")
	expectError(agent, `{"op":"subscribe","id":"a1","types":["call.state.changed"]}`, CodeForbidden)
	expectError(agent, `{"op":"subscribe","id":"a2","types":["device.state.changed"]}`, CodeForbidden)
	expectError(agent, `{"op":"subscribe","id":"a3","types":["device.state.changed"],"filter":{"user_ids":[8]}}`, CodeForbidden)
	expectError(agent, `{"op":"subscribe","id":"a4","types":["device.state.changed"],"filter":{"device_numbers":["9999"]}}`, CodeForbidden)
	sendFrame(t, agent, `{"op":"subscribe","id":"own","types":["device.state.changed"],"filter":{"user_ids":[7]}}`)
	if frame := readTestFrame(t, agent); frame.Op != opAck {
		t.Fatalf("agent own subscription ack: %+v", frame)
	}
	_ = readTestFrame(t, agent) // snapshot
}

func TestHubAgentSubscribesOwnCallEvents(t *testing.T) {
	hub := newTestPush(t, HubOptions{})
	agent := testAgentClient(t, hub, "example.com", 7, "1007")
	expectForbidden := func(raw string) {
		t.Helper()
		sendFrame(t, agent, raw)
		if frame := readTestFrame(t, agent); frame.Op != opError || frame.Code != CodeForbidden {
			t.Fatalf("subscription frame = %+v, want forbidden", frame)
		}
	}
	// Wildcards and full call snapshots stay behind monitoring permissions, and
	// another user's events are out of scope.
	expectForbidden(`{"op":"subscribe","id":"wild","types":["call.*"],"filter":{"user_ids":[7]}}`)
	expectForbidden(`{"op":"subscribe","id":"state","types":["call.state.changed"],"filter":{"user_ids":[7]}}`)
	expectForbidden(`{"op":"subscribe","id":"foreign","types":["call.assigned"],"filter":{"user_ids":[8]}}`)

	sendFrame(t, agent, `{"op":"subscribe","id":"mine","types":["call.assigned","call.answered","call.hungup"],"filter":{"user_ids":[7]}}`)
	if frame := readTestFrame(t, agent); frame.Op != opAck || frame.ID != "mine" {
		t.Fatalf("ack frame = %+v", frame)
	}

	publishEvent(t, hub, schema.TypeCallAssigned, "example.com", schema.CallAssigned{UserID: 8, CallID: "c-foreign"})
	expectNoFrame(t, agent, 50*time.Millisecond)

	mine := publishEvent(t, hub, schema.TypeCallAssigned, "example.com", schema.CallAssigned{
		UserID: 7, CallID: "c-mine", QueueName: "sales", Caller: "13800138000", WaitSeconds: 12,
	})
	frame := readTestFrame(t, agent)
	if frame.Op != opEvent || frame.Type != schema.TypeCallAssigned || frame.ID != mine.ID {
		t.Fatalf("event frame = %+v", frame)
	}
	if !strings.Contains(string(frame.Data), `"caller":"13800138000"`) || !strings.Contains(string(frame.Data), `"wait_seconds":12`) {
		t.Fatalf("event data missing screen-pop fields: %s", frame.Data)
	}
}

func TestHubDisconnectsRevokedSessions(t *testing.T) {
	hub := newTestPush(t, HubOptions{})
	alice := testPrincipalClient(t, hub, identity.Principal{
		UserID: 1, Username: "alice", Domain: "example.com", Permissions: map[string]struct{}{"monitor.agent.view": {}, "monitor.realtime.view": {}, "monitor.wallboard.view": {}, "monitor.queue.view": {}, "monitor.call.view": {}}, SessionID: "sess-a", Enabled: true,
	})
	bob := testPrincipalClient(t, hub, identity.Principal{
		UserID: 2, Username: "bob", Domain: "example.com", Permissions: map[string]struct{}{"monitor.agent.view": {}, "monitor.realtime.view": {}, "monitor.wallboard.view": {}, "monitor.queue.view": {}, "monitor.call.view": {}}, SessionID: "sess-b", Enabled: true,
	})
	hub.DisconnectSession("sess-a", "logout")
	select {
	case <-alice.Done():
	case <-time.After(time.Second):
		t.Fatal("session client not closed")
	}
	if code, _ := alice.CloseInfo(); code != ClosePolicyViolation {
		t.Fatalf("close code = %d", code)
	}
	select {
	case <-bob.Done():
		t.Fatal("unrelated session was closed")
	default:
	}
	hub.DisconnectUser(2, "", "account_changed")
	select {
	case <-bob.Done():
	case <-time.After(time.Second):
		t.Fatal("user client not closed")
	}
}

func TestHubSessionValidatorRejectsAndClosesInvalidConnections(t *testing.T) {
	var revoked atomic.Bool
	hub := newTestPush(t, HubOptions{
		SessionCheckInterval: 10 * time.Millisecond,
		ValidateSession: func(_ context.Context, sessionID string) bool {
			return sessionID != "revoked" && !revoked.Load()
		},
	})
	if _, err := hub.Connect(context.Background(), identity.Principal{
		UserID: 3, Username: "bad", Domain: "example.com", Permissions: map[string]struct{}{"monitor.agent.view": {}, "monitor.realtime.view": {}, "monitor.wallboard.view": {}, "monitor.queue.view": {}, "monitor.call.view": {}}, SessionID: "revoked", Enabled: true,
	}); !errors.Is(err, ErrSessionInvalid) {
		t.Fatalf("Connect invalid session error = %v", err)
	}
	if _, err := hub.Connect(context.Background(), identity.Principal{
		UserID: 4, Username: "empty", Domain: "example.com", Permissions: map[string]struct{}{"monitor.agent.view": {}, "monitor.realtime.view": {}, "monitor.wallboard.view": {}, "monitor.queue.view": {}, "monitor.call.view": {}}, Enabled: true,
	}); !errors.Is(err, ErrSessionInvalid) {
		t.Fatalf("Connect empty session error = %v", err)
	}
	client := testPrincipalClient(t, hub, identity.Principal{
		UserID: 1, Username: "a", Domain: "example.com", Permissions: map[string]struct{}{"monitor.agent.view": {}, "monitor.realtime.view": {}, "monitor.wallboard.view": {}, "monitor.queue.view": {}, "monitor.call.view": {}}, SessionID: "ok", Enabled: true,
	})
	select {
	case <-client.Done():
		t.Fatal("valid session client closed")
	case <-time.After(30 * time.Millisecond):
	}
	revoked.Store(true)
	select {
	case <-client.Done():
	case <-time.After(time.Second):
		t.Fatal("revoked session client not closed")
	}
	if code, _ := client.CloseInfo(); code != ClosePolicyViolation {
		t.Fatalf("close code = %d", code)
	}
}

func TestHubCloseClosesClients(t *testing.T) {
	hub := newTestPush(t, HubOptions{})
	client := testClient(t, hub, "example.com", 1)
	hub.Close()
	select {
	case <-client.Done():
	case <-time.After(time.Second):
		t.Fatal("client not closed by hub")
	}
	if code, _ := client.CloseInfo(); code != CloseGoingAway {
		t.Fatalf("close code = %d", code)
	}
}

func decodeRawList(t *testing.T, data json.RawMessage) []map[string]any {
	t.Helper()
	var items []map[string]any
	if err := json.Unmarshal(data, &items); err != nil {
		t.Fatalf("decode raw list %s: %v", data, err)
	}
	return items
}

func TestHubStartCloseConcurrent(t *testing.T) {
	for i := 0; i < 25; i++ {
		hub := NewHub(HubOptions{
			ValidateSession:      func(context.Context, string) bool { return true },
			SessionCheckInterval: time.Millisecond,
		})
		done := make(chan struct{})
		go func() {
			_ = hub.Start(context.Background())
			close(done)
		}()
		hub.Close()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("Start/Close deadlocked")
		}
	}
}
