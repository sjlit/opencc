package ivr

import (
	"context"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/acd"
	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/telephony"
)

func TestNormalizeHangupCause(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"", "NORMAL_CLEARING"},
		{"NORMAL_CLEARING", "NORMAL_CLEARING"},
		{"USER_BUSY", "USER_BUSY"},
		{" NORMAL_CLEARING ", "NORMAL_CLEARING"},
		{"NORMAL CLEARING", "NORMAL_CLEARING"},
		{"NORMAL_CLEARING;uuid_kill x", "NORMAL_CLEARING"},
	}
	for _, tt := range tests {
		if got := normalizeHangupCause(tt.input); got != tt.want {
			t.Errorf("normalizeHangupCause(%q) = %q, want %q", tt.input, got, tt.want)
		}
	}
}

type fakeQueueHandle struct {
	canceled bool
}

func (h *fakeQueueHandle) Cancel() { h.canceled = true }

type fakeQueueService struct {
	handle   *fakeQueueHandle
	enqueued chan struct{}
}

func (q *fakeQueueService) Enqueue(context.Context, acd.Request) (acd.Handle, error) {
	close(q.enqueued)
	return q.handle, nil
}

func TestQueueCallDrainsEventsAndStopsOnHangup(t *testing.T) {
	queue := &fakeQueueService{
		handle:   &fakeQueueHandle{},
		enqueued: make(chan struct{}),
	}
	manager := &Manager{ctx: context.Background()}
	actor := newActor(manager, telephony.CallKey{ID: "call-1", Node: "fs1"},
		"example.com", "leg-1", nil, &Flow{ID: "flow-1"}, testManagerLogger(), nil, nil, queue)
	node := &Node{ID: "queue", Runnable: "queue", Arguments: map[string]any{"queue_name": "q"}}

	result := make(chan string, 1)
	go func() {
		got, _ := actor.queueCall(node)
		result <- got
	}()
	<-queue.enqueued

	// A playback event must be consumed without ending the wait.
	playback := esl.NewEvent()
	playback.Set("Event-Name", "PLAYBACK_STOP")
	actor.Send(playback)
	select {
	case got := <-result:
		t.Fatalf("queueCall returned %q after playback event", got)
	case <-time.After(50 * time.Millisecond):
	}

	// An agent leg hanging up must not cancel the caller's queue wait.
	agentHangup := esl.NewEvent()
	agentHangup.Set("Event-Name", "CHANNEL_HANGUP_COMPLETE")
	agentHangup.Set("Unique-ID", "agent-leg")
	actor.Send(agentHangup)
	select {
	case got := <-result:
		t.Fatalf("queueCall returned %q after agent hangup", got)
	case <-time.After(50 * time.Millisecond):
	}

	hangup := esl.NewEvent()
	hangup.Set("Event-Name", "CHANNEL_HANGUP_COMPLETE")
	hangup.Set("Unique-ID", "leg-1")
	actor.Send(hangup)
	select {
	case got := <-result:
		if got != ResultHangup {
			t.Fatalf("queueCall result = %q, want %q", got, ResultHangup)
		}
	case <-time.After(time.Second):
		t.Fatal("queueCall did not stop after hangup")
	}
	if !queue.handle.canceled {
		t.Fatal("queue handle was not canceled")
	}
}
