package acd

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/telephony"
)

type collectingAssignmentSink struct {
	mu     sync.Mutex
	calls  []AssignedCall
	endeds []EndedCall
}

func (s *collectingAssignmentSink) CallAssigned(info AssignedCall) {
	s.mu.Lock()
	s.calls = append(s.calls, info)
	s.mu.Unlock()
}

func (s *collectingAssignmentSink) CallEnded(info EndedCall) {
	s.mu.Lock()
	s.endeds = append(s.endeds, info)
	s.mu.Unlock()
}

func (s *collectingAssignmentSink) all() []AssignedCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]AssignedCall(nil), s.calls...)
}

func (s *collectingAssignmentSink) ended() []EndedCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]EndedCall(nil), s.endeds...)
}

func TestWaitingCallsReturnsQueuedDetails(t *testing.T) {
	h := newQueueHarness(t)
	// Member exists but is not logged in, so the caller stays queued.
	h.setQueue(t, QueueDefinition{
		MaxWait:     5 * time.Second,
		RingTimeout: time.Second,
		Members:     enabledMembers("1001"),
	})
	h.createCaller(t, "call-waiting", "caller-leg")
	if _, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:     telephony.CallKey{Node: "fs1", ID: "call-waiting"},
		CallerLegID: "caller-leg",
		Domain:      "ssa.dialme.cn",
		QueueName:   "support",
	}); err != nil {
		t.Fatal(err)
	}
	waiting, err := h.acd.WaitingCalls(context.Background(), "ssa.dialme.cn")
	if err != nil {
		t.Fatal(err)
	}
	if len(waiting) != 1 {
		t.Fatalf("waiting = %d: %+v", len(waiting), waiting)
	}
	got := waiting[0]
	if got.CallID != "call-waiting" || got.Node != "fs1" || got.QueueName != "support" ||
		got.QueueAttemptID == "" || got.Caller != "1000" || got.Callee != "9999" ||
		got.Direction != "inbound" || got.EnqueuedAt.IsZero() || got.MaxWait != 5*time.Second {
		t.Fatalf("unexpected waiting call: %+v", got)
	}
}

func TestOfferSuccessEmitsAssignedCall(t *testing.T) {
	sink := &collectingAssignmentSink{}
	h := newQueueHarness(t, WithAssignmentSink(sink))
	h.setQueue(t, QueueDefinition{
		MaxWait:     2 * time.Second,
		RingTimeout: time.Second,
		Members:     enabledMembers("1001"),
	})
	h.login(t, "1001")
	h.createCaller(t, "call-assigned", "caller-leg")
	if _, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:     telephony.CallKey{Node: "fs1", ID: "call-assigned"},
		CallerLegID: "caller-leg",
		Domain:      "ssa.dialme.cn",
		QueueName:   "support",
	}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 2*time.Second, func() bool { return len(sink.all()) == 1 })
	assigned := sink.all()[0]
	if assigned.CallID != "call-assigned" || assigned.Node != "fs1" ||
		assigned.Domain != "ssa.dialme.cn" || assigned.QueueName != "support" ||
		assigned.UserID != 1001 || assigned.DeviceNumber != "1001" ||
		assigned.QueueAttemptID == "" || assigned.ConnectID == "" ||
		assigned.Caller != "1000" || assigned.Callee != "9999" ||
		assigned.Direction != "inbound" || assigned.OfferedAt.IsZero() ||
		assigned.Attempt != 1 {
		t.Fatalf("unexpected assigned call: %+v", assigned)
	}
}

func TestOfferFailureEmitsAssignedThenEnded(t *testing.T) {
	sink := &collectingAssignmentSink{}
	h := newQueueHarness(t, WithAssignmentSink(sink))
	h.setQueue(t, QueueDefinition{
		MaxWait:     2 * time.Second,
		RingTimeout: time.Second,
		RetryDelay:  time.Hour,
		Members:     enabledMembers("1001"),
	})
	h.login(t, "1001")
	h.server.BGAPIHandler = func(string) (string, error) {
		return "", errors.New("originate failed")
	}
	h.createCaller(t, "call-fail", "caller-leg")
	if _, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:     telephony.CallKey{Node: "fs1", ID: "call-fail"},
		CallerLegID: "caller-leg",
		Domain:      "ssa.dialme.cn",
		QueueName:   "support",
	}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 2*time.Second, func() bool { return len(sink.all()) >= 1 && len(sink.ended()) >= 1 })
	assigned := sink.all()[0]
	ended := sink.ended()[0]
	if assigned.CallID != "call-fail" || assigned.UserID != 1001 || assigned.ConnectID == "" {
		t.Fatalf("unexpected assigned: %+v", assigned)
	}
	if ended.CallID != "call-fail" || ended.UserID != 1001 || ended.DeviceNumber != "1001" ||
		ended.Caller != "1000" || ended.Callee != "9999" || ended.Direction != "inbound" ||
		ended.AssignedAt.IsZero() || ended.HangupAt.IsZero() || ended.EndReason == "" {
		t.Fatalf("unexpected ended: %+v", ended)
	}
}
