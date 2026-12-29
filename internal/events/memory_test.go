package events

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/realtime/schema"
)

func TestMatchType(t *testing.T) {
	cases := []struct {
		pattern string
		event   string
		want    bool
	}{
		{"call.answered", "call.answered", true},
		{"call.answered", "call.hungup", false},
		{"call.*", "call.assigned", true},
		{"call.*", "device.state.changed", false},
		{"*", "call.answered", true},
		{"device.state.*", "device.state.changed", true},
		{"", "call.answered", false},
	}
	for _, tc := range cases {
		if got := MatchType(tc.pattern, tc.event); got != tc.want {
			t.Fatalf("MatchType(%q,%q)=%v want %v", tc.pattern, tc.event, got, tc.want)
		}
	}
}

func TestFilterMatching(t *testing.T) {
	f := schema.Filter{UserIDs: []uint64{1, 2}, QueueNames: []string{"sales"}}
	if !f.MatchCall(1, "1001", "sales", "c1") {
		t.Fatal("expected call match")
	}
	if f.MatchCall(3, "1003", "sales", "c1") {
		t.Fatal("unexpected user match")
	}
	if f.MatchCall(1, "1001", "support", "c1") {
		t.Fatal("unexpected queue match")
	}
	if !f.MatchAgent(2, "any") {
		t.Fatal("expected agent match")
	}
	if !f.MatchQueue("sales") || f.MatchQueue("support") {
		t.Fatal("unexpected queue filter result")
	}
	empty := schema.Filter{}
	if !empty.MatchCall(9, "9", "q", "c") || !empty.MatchAgent(9, "9") || !empty.MatchQueue("q") {
		t.Fatal("empty filter must match everything")
	}
}

func TestNewEvent(t *testing.T) {
	event, err := NewEvent(schema.TypeCallAssigned, " Example.COM ", schema.CallAssigned{CallID: "c1", UserID: 7})
	if err != nil {
		t.Fatal(err)
	}
	if event.ID == "" || event.Type != schema.TypeCallAssigned || event.Domain != "example.com" {
		t.Fatalf("unexpected envelope: %+v", event)
	}
	if event.Time.IsZero() || event.Time.Location() != time.UTC {
		t.Fatalf("unexpected time: %v", event.Time)
	}
	var payload schema.CallAssigned
	if err := json.Unmarshal(event.Data, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.CallID != "c1" || payload.UserID != 7 {
		t.Fatalf("unexpected payload: %+v", payload)
	}
}

func TestMemoryBrokerDispatchOrderAndFilter(t *testing.T) {
	broker := NewMemoryBroker(8)
	defer broker.Close()

	var mu sync.Mutex
	var matched []string
	sub, err := broker.Subscribe(context.Background(), Selector{
		Domain: "example.com",
		Types:  []string{"call.*"},
	}, func(event Event) {
		mu.Lock()
		matched = append(matched, event.ID)
		mu.Unlock()
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	for _, event := range []Event{
		{ID: "1", Type: schema.TypeCallAssigned, Domain: "example.com"},
		{ID: "2", Type: schema.TypeDeviceState, Domain: "example.com"},
		{ID: "3", Type: schema.TypeCallAnswered, Domain: "other.com"},
		{ID: "4", Type: schema.TypeCallHungup, Domain: "example.com"},
	} {
		if err := broker.Publish(context.Background(), event); err != nil {
			t.Fatal(err)
		}
	}
	deadline := time.Now().Add(time.Second)
	for {
		mu.Lock()
		n := len(matched)
		mu.Unlock()
		if n == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for events: %v", matched)
		}
		time.Sleep(time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if matched[0] != "1" || matched[1] != "4" {
		t.Fatalf("unexpected matched events: %v", matched)
	}
}

func TestMemoryBrokerPublishNeverBlocks(t *testing.T) {
	broker := NewMemoryBroker(1)
	defer broker.Close()

	block := make(chan struct{})
	entered := make(chan struct{}, 1)
	if _, err := broker.Subscribe(context.Background(), Selector{}, func(Event) {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-block
	}); err != nil {
		t.Fatal(err)
	}
	if err := broker.Publish(context.Background(), Event{ID: "a"}); err != nil {
		t.Fatal(err)
	}
	<-entered // dispatch goroutine is now blocked in the handler
	// Fill the queue, then verify further publishes return immediately and
	// are counted as dropped.
	if err := broker.Publish(context.Background(), Event{ID: "b"}); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	for i := 0; i < 10; i++ {
		if err := broker.Publish(context.Background(), Event{ID: "drop"}); err != nil {
			t.Fatal(err)
		}
	}
	if time.Since(start) > time.Second {
		t.Fatal("Publish blocked")
	}
	if broker.Dropped() == 0 {
		t.Fatal("expected dropped events")
	}
	close(block)
	_ = broker.Close()
	if err := broker.Publish(context.Background(), Event{}); err != ErrBrokerClosed {
		t.Fatalf("publish after close = %v", err)
	}
}

func TestMemoryBrokerCloseUnsubscribes(t *testing.T) {
	broker := NewMemoryBroker(4)
	sub, err := broker.Subscribe(context.Background(), Selector{}, func(Event) {})
	if err != nil {
		t.Fatal(err)
	}
	if err := sub.Close(); err != nil {
		t.Fatal(err)
	}
	if err := sub.Close(); err != nil {
		t.Fatalf("idempotent close: %v", err)
	}
	if err := broker.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := broker.Subscribe(context.Background(), Selector{}, func(Event) {}); err != ErrBrokerClosed {
		t.Fatalf("subscribe after close = %v", err)
	}
}
