package push

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/auth"
	"github.com/sjlit/opencc/internal/events"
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

type fakeSnapshotProvider struct {
	mu         sync.Mutex
	snapshot   Snapshot
	err        error
	lastType   string
	lastDomain string
	lastFilter events.Filter
}

func (p *fakeSnapshotProvider) Snapshot(_ context.Context, domain, eventType string, filter events.Filter) (Snapshot, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.lastType = eventType
	p.lastDomain = domain
	p.lastFilter = filter
	if p.err != nil {
		return Snapshot{}, p.err
	}
	return p.snapshot, nil
}

func newTestPush(t *testing.T, opts HubOptions) (*events.MemoryBroker, *Hub, context.Context) {
	t.Helper()
	broker := events.NewMemoryBroker(64)
	if opts.Broker == nil {
		opts.Broker = broker
	}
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
		_ = broker.Close()
		cancel()
	})
	return broker, hub, ctx
}

func testClient(t *testing.T, hub *Hub, domain string, userID uint64) *Client {
	t.Helper()
	client, err := hub.Connect(context.Background(), auth.Principal{
		UserID: userID, Username: "tester", Domain: domain, Role: "agent", Enabled: true,
	})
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

func publishJSON(t *testing.T, broker events.Broker, eventType, domain string, payload any) events.Event {
	t.Helper()
	event, err := events.NewEvent(eventType, domain, payload)
	if err != nil {
		t.Fatal(err)
	}
	if err := broker.Publish(context.Background(), event); err != nil {
		t.Fatal(err)
	}
	return event
}

func TestHubCallEventDedupeAndUnsubscribe(t *testing.T) {
	broker, hub, _ := newTestPush(t, HubOptions{})
	client := testClient(t, hub, "example.com", 1)

	sendFrame(t, client, `{"op":"subscribe","id":"s1","types":["call.*"],"filter":{"user_ids":[1]}}`)
	if frame := readTestFrame(t, client); frame.Op != opAck || frame.ID != "s1" {
		t.Fatalf("unexpected ack: %+v", frame)
	}
	sendFrame(t, client, `{"op":"subscribe","id":"s2","types":["call.answered"],"filter":{"user_ids":[1]}}`)
	if frame := readTestFrame(t, client); frame.Op != opAck || frame.ID != "s2" {
		t.Fatalf("unexpected ack: %+v", frame)
	}

	publishJSON(t, broker, events.TypeCallAnswered, "example.com", map[string]any{
		"call_id": "c1", "user_id": 1, "device_number": "1001", "queue_name": "sales",
	})
	frame := readTestFrame(t, client)
	if frame.Op != opEvent || frame.Type != events.TypeCallAnswered || frame.ID == "" {
		t.Fatalf("unexpected event frame: %+v", frame)
	}
	// Both subscriptions match the event but it must be delivered once.
	expectNoFrame(t, client, 50*time.Millisecond)

	// Different agent, different domain and non-subscribed type are not sent.
	publishJSON(t, broker, events.TypeCallAssigned, "example.com", map[string]any{
		"call_id": "c2", "user_id": 2, "device_number": "1002", "queue_name": "sales",
	})
	publishJSON(t, broker, events.TypeCallHungup, "other.com", map[string]any{
		"call_id": "c1", "user_id": 1, "device_number": "1001", "queue_name": "sales",
	})
	publishJSON(t, broker, events.TypeDeviceState, "example.com", events.AgentStateChange{
		Action: events.ActionUpsert, Key: "1", UserID: 1, Revision: 1,
		State: &events.AgentState{UserID: 1, Domain: "example.com", ACDState: "available"},
	})
	expectNoFrame(t, client, 100*time.Millisecond)

	// Unsubscribe s1: call.assigned is no longer delivered, call.answered via
	// s2 still is.
	sendFrame(t, client, `{"op":"unsubscribe","id":"s1"}`)
	if frame := readTestFrame(t, client); frame.Op != opUnsubscribed || frame.ID != "s1" {
		t.Fatalf("unexpected unsubscribe frame: %+v", frame)
	}
	publishJSON(t, broker, events.TypeCallAssigned, "example.com", map[string]any{
		"call_id": "c3", "user_id": 1, "device_number": "1001", "queue_name": "sales",
	})
	expectNoFrame(t, client, 50*time.Millisecond)
	publishJSON(t, broker, events.TypeCallAnswered, "example.com", map[string]any{
		"call_id": "c3", "user_id": 1, "device_number": "1001", "queue_name": "sales",
	})
	if frame := readTestFrame(t, client); frame.Op != opEvent || frame.Type != events.TypeCallAnswered {
		t.Fatalf("unexpected event after unsubscribe: %+v", frame)
	}
}

func TestHubStateSnapshotBatchDeltasAndStaleDiscard(t *testing.T) {
	provider := &fakeSnapshotProvider{snapshot: Snapshot{
		Items: []json.RawMessage{
			json.RawMessage(`{"user_id":1,"acd_state":"available","revision":10}`),
		},
		Revision: 10,
	}}
	broker, hub, _ := newTestPush(t, HubOptions{})
	hub.RegisterSnapshot(events.TypeDeviceState, provider)
	client := testClient(t, hub, "example.com", 1)

	sendFrame(t, client, `{"op":"subscribe","id":"mon","types":["device.state.changed"],"filter":{"user_ids":[1,2]},"interval_ms":40}`)
	if frame := readTestFrame(t, client); frame.Op != opAck || frame.ID != "mon" {
		t.Fatalf("unexpected ack: %+v", frame)
	}
	snapshot := readTestFrame(t, client)
	if snapshot.Op != opSnapshot || snapshot.Type != events.TypeDeviceState || snapshot.Revision != 10 {
		t.Fatalf("unexpected snapshot: %+v", snapshot)
	}
	var snapshotItems []map[string]any
	if err := json.Unmarshal(snapshot.Data, &snapshotItems); err != nil || len(snapshotItems) != 1 {
		t.Fatalf("unexpected snapshot data: %s err=%v", snapshot.Data, err)
	}
	provider.mu.Lock()
	if provider.lastType != events.TypeDeviceState || provider.lastDomain != "example.com" ||
		len(provider.lastFilter.UserIDs) != 2 {
		t.Fatalf("provider not called with subscription filter: %+v", provider)
	}
	provider.mu.Unlock()

	// Revision 10 is already covered by the snapshot and must be discarded.
	publishJSON(t, broker, events.TypeDeviceState, "example.com", events.AgentStateChange{
		Action: events.ActionUpsert, Key: "1", UserID: 1, Revision: 10,
		State: &events.AgentState{UserID: 1, Domain: "example.com", ACDState: "paused", Revision: 10},
	})
	// Multiple changes in the window collapse to the latest per key.
	publishJSON(t, broker, events.TypeDeviceState, "example.com", events.AgentStateChange{
		Action: events.ActionUpsert, Key: "1", UserID: 1, Revision: 11,
		State: &events.AgentState{UserID: 1, Domain: "example.com", ACDState: "paused", Revision: 11},
	})
	publishJSON(t, broker, events.TypeDeviceState, "example.com", events.AgentStateChange{
		Action: events.ActionUpsert, Key: "1", UserID: 1, Revision: 12,
		State: &events.AgentState{UserID: 1, Domain: "example.com", ACDState: "available", Revision: 12},
	})
	publishJSON(t, broker, events.TypeDeviceState, "example.com", events.AgentStateChange{
		Action: events.ActionUpsert, Key: "2", UserID: 2, Revision: 12,
		State: &events.AgentState{UserID: 2, Domain: "example.com", ACDState: "paused", Revision: 12},
	})
	// Filtered out (user 3).
	publishJSON(t, broker, events.TypeDeviceState, "example.com", events.AgentStateChange{
		Action: events.ActionUpsert, Key: "3", UserID: 3, Revision: 12,
		State: &events.AgentState{UserID: 3, Domain: "example.com", ACDState: "paused", Revision: 12},
	})
	delta := readTestFrame(t, client)
	if delta.Op != opDelta || delta.ID != "mon" || delta.Type != events.TypeDeviceState || delta.Revision != 12 {
		t.Fatalf("unexpected delta frame: %+v", delta)
	}
	var payload struct {
		Upsert []events.AgentState `json:"upsert"`
		Remove []string            `json:"remove"`
	}
	if err := json.Unmarshal(delta.Data, &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Upsert) != 2 || len(payload.Remove) != 0 {
		t.Fatalf("unexpected delta payload: %+v", payload)
	}
	if payload.Upsert[0].UserID != 1 || payload.Upsert[0].ACDState != "available" ||
		payload.Upsert[1].UserID != 2 {
		t.Fatalf("delta items not latest/sorted: %+v", payload.Upsert)
	}

	publishJSON(t, broker, events.TypeDeviceState, "example.com", events.AgentStateChange{
		Action: events.ActionRemove, Key: "2", UserID: 2, Revision: 13,
	})
	removeFrame := readTestFrame(t, client)
	if removeFrame.Op != opDelta || removeFrame.Revision != 13 {
		t.Fatalf("unexpected remove delta: %+v", removeFrame)
	}
	payload.Upsert, payload.Remove = nil, nil
	if err := json.Unmarshal(removeFrame.Data, &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Remove) != 1 || payload.Remove[0] != "2" {
		t.Fatalf("unexpected remove payload: %+v", payload)
	}

	// Unsubscribe stops further deltas.
	sendFrame(t, client, `{"op":"unsubscribe","id":"mon"}`)
	if frame := readTestFrame(t, client); frame.Op != opUnsubscribed {
		t.Fatalf("unexpected unsubscribe ack: %+v", frame)
	}
	publishJSON(t, broker, events.TypeDeviceState, "example.com", events.AgentStateChange{
		Action: events.ActionUpsert, Key: "1", UserID: 1, Revision: 14,
		State: &events.AgentState{UserID: 1, Domain: "example.com", ACDState: "paused", Revision: 14},
	})
	expectNoFrame(t, client, 80*time.Millisecond)
}

func TestHubImmediateStateDeltaAndQueueWaitingFilter(t *testing.T) {
	queueProvider := &fakeSnapshotProvider{snapshot: Snapshot{
		Items: []json.RawMessage{
			json.RawMessage(`{"call_id":"c1","queue_name":"sales","caller":"13800000000","enqueued_at":"2026-12-21T10:00:00Z","max_wait_seconds":120}`),
		},
		Revision: 3,
	}}
	broker, hub, _ := newTestPush(t, HubOptions{})
	hub.RegisterSnapshot(events.TypeQueueWaiting, queueProvider)
	client := testClient(t, hub, "example.com", 1)

	sendFrame(t, client, `{"op":"subscribe","id":"q","types":["queue.waiting.changed"],"filter":{"queue_names":["sales"]}}`)
	if frame := readTestFrame(t, client); frame.Op != opAck {
		t.Fatalf("unexpected ack: %+v", frame)
	}
	if snapshot := readTestFrame(t, client); snapshot.Op != opSnapshot || snapshot.Revision != 3 {
		t.Fatalf("unexpected snapshot: %+v", snapshot)
	}
	// Other queue is filtered out.
	publishJSON(t, broker, events.TypeQueueWaiting, "example.com", events.QueueWaitingChange{
		Action: events.ActionUpsert, Key: "c2", CallID: "c2", QueueName: "support", Revision: 4,
		Item: &events.QueueWaitingCall{CallID: "c2", QueueName: "support"},
	})
	expectNoFrame(t, client, 60*time.Millisecond)
	publishJSON(t, broker, events.TypeQueueWaiting, "example.com", events.QueueWaitingChange{
		Action: events.ActionUpsert, Key: "c3", CallID: "c3", QueueName: "sales", Revision: 4,
		Item: &events.QueueWaitingCall{CallID: "c3", QueueName: "sales", Caller: "138"},
	})
	frame := readTestFrame(t, client)
	if frame.Op != opDelta || frame.Type != events.TypeQueueWaiting || frame.Revision != 4 {
		t.Fatalf("unexpected queue delta: %+v", frame)
	}
	var payload struct {
		Upsert []events.QueueWaitingCall `json:"upsert"`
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
	broker, hub, _ := newTestPush(t, HubOptions{SendQueueSize: 1})
	slow := testClient(t, hub, "example.com", 1)
	fast := testClient(t, hub, "example.com", 2)
	for _, client := range []*Client{slow, fast} {
		sendFrame(t, client, `{"op":"subscribe","id":"s","types":["call.answered"]}`)
		if frame := readTestFrame(t, client); frame.Op != opAck {
			t.Fatalf("unexpected ack: %+v", frame)
		}
	}
	publishJSON(t, broker, events.TypeCallAnswered, "example.com", map[string]any{"call_id": "c1", "user_id": 1})
	if frame := readTestFrame(t, fast); frame.Op != opEvent {
		t.Fatalf("fast client frame: %+v", frame)
	}
	// slow's outbound queue now holds one event; the next event drops it.
	publishJSON(t, broker, events.TypeCallAnswered, "example.com", map[string]any{"call_id": "c2", "user_id": 1})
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
	// A third event still reaches the healthy client.
	publishJSON(t, broker, events.TypeCallAnswered, "example.com", map[string]any{"call_id": "c3", "user_id": 1})
	if frame := readTestFrame(t, fast); frame.Op != opEvent {
		t.Fatalf("fast client after slow close: %+v", frame)
	}
}

func TestHubProtocolErrors(t *testing.T) {
	provider := &fakeSnapshotProvider{snapshot: Snapshot{Revision: 0}}
	_, hub, _ := newTestPush(t, HubOptions{MaxSubscriptions: 1, MaxFilterValues: 1})
	hub.RegisterSnapshot(events.TypeDeviceState, provider)
	client := testClient(t, hub, "example.com", 1)

	expectError := func(raw, wantCode string) testFrame {
		t.Helper()
		sendFrame(t, client, raw)
		frame := readTestFrame(t, client)
		if frame.Op != opError || frame.Code != wantCode {
			t.Fatalf("frame = %+v, want error code %s", frame, wantCode)
		}
		return frame
	}
	expectError(`{"op":"subscribe","id":"bad-type","types":["unknown.event"]}`, CodeInvalidType)
	expectError(`{"op":"subscribe","id":"bad-json"`, CodeInvalidFrame)
	expectError(`{"op":"nope","id":"x"}`, CodeInvalidFrame)
	expectError(`{"op":"subscribe","id":"bad-interval","types":["call.*"],"interval_ms":1}`, CodeInvalidInterval)
	expectError(`{"op":"subscribe","id":"too-many-values","types":["call.*"],"filter":{"user_ids":[1,2]}}`, CodeLimitExceeded)
	expectError(`{"op":"subscribe","id":"wrong-filter-queue","types":["queue.waiting.changed"],"filter":{"user_ids":[1]}}`, CodeInvalidFilter)
	expectError(`{"op":"subscribe","id":"wrong-filter-agent","types":["device.state.changed"],"filter":{"queue_names":["sales"]}}`, CodeInvalidFilter)

	sendFrame(t, client, `{"op":"subscribe","id":"ok","types":["device.state.changed"]}`)
	if frame := readTestFrame(t, client); frame.Op != opAck {
		t.Fatalf("expected ack, got %+v", frame)
	}
	if frame := readTestFrame(t, client); frame.Op != opSnapshot {
		t.Fatalf("expected snapshot, got %+v", frame)
	}
	expectError(`{"op":"subscribe","id":"ok","types":["call.*"]}`, CodeDuplicate)
	expectError(`{"op":"subscribe","id":"second","types":["call.*"]}`, CodeTooManySubs)

	// Snapshot provider failure returns an error frame and does not register.
	provider.mu.Lock()
	provider.err = errors.New("snapshot failed")
	provider.mu.Unlock()
	other := testClient(t, hub, "example.com", 2)
	sendFrame(t, other, `{"op":"subscribe","id":"snap","types":["device.state.changed"]}`)
	frame := readTestFrame(t, other)
	if frame.Op != opError || frame.Code != CodeSnapshotUnavailable {
		t.Fatalf("frame = %+v", frame)
	}
}

func TestHubCloseClosesClients(t *testing.T) {
	_, hub, _ := newTestPush(t, HubOptions{})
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
