package acd

import (
	"testing"
	"time"

	tptypes "github.com/sjlit/opencc/internal/telephony/types"
)

func TestQueueAttemptsCarryCallStartedAt(t *testing.T) {
	callStarted := time.Date(2026, 1, 31, 23, 59, 30, 0, time.Local)
	enqueued := time.Date(2026, 2, 1, 0, 0, 10, 0, time.Local)
	req := &Request{
		CallKey:       tptypes.CallKey{Node: "fs1", ID: "call-1"},
		Domain:        "example.com",
		QueueName:     "support",
		CallStartedAt: callStarted,
	}
	started := startedAttempt(&waiter{attemptID: "a1", req: *req, enqueuedAt: enqueued})
	if !started.CallStartedAt.Equal(callStarted) {
		t.Fatalf("started attempt call_started_at = %v, want %v", started.CallStartedAt, callStarted)
	}
	finished := finishedAttempt(&waiter{
		attemptID: "a1", req: *req, enqueuedAt: enqueued, dequeuedAt: enqueued.Add(time.Second),
		result: QueueAttemptAnswered,
	})
	if !finished.CallStartedAt.Equal(callStarted) {
		t.Fatalf("finished attempt call_started_at = %v, want %v", finished.CallStartedAt, callStarted)
	}
	overflow := overflowAttempt(req, time.Minute, time.Second)
	if !overflow.CallStartedAt.Equal(callStarted) {
		t.Fatalf("overflow attempt call_started_at = %v, want %v", overflow.CallStartedAt, callStarted)
	}
}
