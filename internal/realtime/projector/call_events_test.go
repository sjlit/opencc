package projector

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/realtime/schema"

	"github.com/sjlit/opencc/internal/acd"
	"github.com/sjlit/opencc/internal/events"
	"github.com/sjlit/opencc/internal/telephony"
)

type capturePublisher struct {
	mu     sync.Mutex
	events []events.Event
}

func (p *capturePublisher) Publish(_ context.Context, event events.Event) error {
	p.mu.Lock()
	p.events = append(p.events, event)
	p.mu.Unlock()
	return nil
}

func (p *capturePublisher) take() []events.Event {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := append([]events.Event(nil), p.events...)
	p.events = nil
	return out
}

func TestAssignedSinkPublishesCallAssigned(t *testing.T) {
	pub := &capturePublisher{}
	sink := NewAssignedSink(pub, nil)
	now := time.Now().UTC()
	sink.CallAssigned(acd.AssignedCall{
		Domain: "example.com", QueueName: "sales", QueueAttemptID: "attempt-1",
		ConnectID: "connect-1", CallID: "call-1", Node: "fs1", UserID: 7,
		DeviceNumber: "1007", Caller: "13800000000", Callee: "400",
		Direction: "inbound", OfferedAt: now, Attempt: 2,
	})
	got := pub.take()
	if len(got) != 1 || got[0].Type != schema.TypeCallAssigned || got[0].Domain != "example.com" {
		t.Fatalf("unexpected events: %+v", got)
	}
	var payload schema.CallAssigned
	if err := json.Unmarshal(got[0].Data, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.CallID != "call-1" || payload.UserID != 7 ||
		payload.QueueAttemptID != "attempt-1" || payload.Attempt != 2 {
		t.Fatalf("unexpected payload: %+v", payload)
	}
}

func TestCallEventSinkLifecycle(t *testing.T) {
	pub := &capturePublisher{}
	sink := NewCallEventSink(pub, nil)
	start := time.Now().Add(-10 * time.Second).UTC()
	answered := start.Add(2 * time.Second)
	hangup := start.Add(12 * time.Second)
	info := telephony.CallInfo{
		CallID: "call-1", Node: "fs1", Domain: "example.com",
		Caller: "13800000000", Callee: "400", Direction: "inbound",
		EndReason: "caller_hangup",
		Legs: []telephony.LegInfo{{
			LegID: "leg-agent", State: string(telephony.LegEnded),
			UserID: 7, DeviceNumber: "1007", Username: "agent7",
			QueueName: "sales", QueueAttemptID: "attempt-1",
			StartedAt: start, AnsweredAt: &answered, HangupAt: &hangup,
			HangupCause: "NORMAL_CLEARING", Direction: "inbound",
		}},
	}
	sink.CallUpdated(info)
	sink.CallUpdated(info) // duplicate update must not duplicate events
	sink.CallClosed(info)
	got := pub.take()
	if len(got) != 2 {
		t.Fatalf("event count = %d: %+v", len(got), got)
	}
	if got[0].Type != schema.TypeCallAnswered {
		t.Fatalf("first event = %s", got[0].Type)
	}
	if got[1].Type != schema.TypeCallHungup {
		t.Fatalf("second event = %s", got[1].Type)
	}
	var answeredPayload schema.CallAnswered
	if err := json.Unmarshal(got[0].Data, &answeredPayload); err != nil {
		t.Fatal(err)
	}
	if answeredPayload.LegID != "leg-agent" || answeredPayload.UserID != 7 || !answeredPayload.AnsweredAt.Equal(answered) {
		t.Fatalf("unexpected answered payload: %+v", answeredPayload)
	}
	var hungupPayload schema.CallHungup
	if err := json.Unmarshal(got[1].Data, &hungupPayload); err != nil {
		t.Fatal(err)
	}
	if !hungupPayload.Answered || hungupPayload.TalkSeconds != 10 || hungupPayload.HangupCause != "NORMAL_CLEARING" {
		t.Fatalf("unexpected hungup payload: %+v", hungupPayload)
	}
}

func TestCallEventSinkSkipsUnansweredLegHangup(t *testing.T) {
	pub := &capturePublisher{}
	sink := NewCallEventSink(pub, nil)
	start := time.Now().UTC()
	hangup := start.Add(time.Second)
	info := telephony.CallInfo{
		CallID: "call-2", Node: "fs1", Domain: "example.com", EndReason: "no_answer",
		Legs: []telephony.LegInfo{
			{LegID: "leg-a", State: string(telephony.LegEnded), UserID: 1, DeviceNumber: "1001", StartedAt: start, HangupAt: &hangup},
			{LegID: "leg-b", State: string(telephony.LegEnded), UserID: 2, DeviceNumber: "1002", StartedAt: start, HangupAt: &hangup},
		},
	}
	// Unanswered offers are finalized by the ACD assignment sink; the call
	// snapshot sink must not emit duplicate hangups for them.
	sink.CallUpdated(info)
	sink.CallClosed(info)
	if got := pub.take(); len(got) != 0 {
		t.Fatalf("unexpected unanswered events: %+v", got)
	}
}

func TestAssignedSinkCallEndedPublishesUnansweredHungup(t *testing.T) {
	pub := &capturePublisher{}
	sink := NewAssignedSink(pub, nil)
	assignedAt := time.Now().Add(-2 * time.Second).UTC()
	hangupAt := time.Now().UTC()
	sink.CallEnded(acd.EndedCall{
		Domain: "example.com", QueueName: "sales", QueueAttemptID: "attempt-1",
		CallID: "call-9", Node: "fs1", UserID: 7, DeviceNumber: "1007",
		Caller: "13800000000", Callee: "400", Direction: "inbound",
		AssignedAt: assignedAt, HangupAt: hangupAt, EndReason: "agent",
	})
	got := pub.take()
	if len(got) != 1 || got[0].Type != schema.TypeCallHungup {
		t.Fatalf("unexpected events: %+v", got)
	}
	var payload schema.CallHungup
	if err := json.Unmarshal(got[0].Data, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.CallID != "call-9" || payload.UserID != 7 || payload.Answered ||
		payload.AssignedAt == nil || payload.HangupAt == nil || payload.EndReason != "agent" {
		t.Fatalf("unexpected payload: %+v", payload)
	}
}
