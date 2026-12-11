package ivr

import (
	"context"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/acd"
	"github.com/sjlit/opencc/internal/cdr"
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

func newTestActor(flow *Flow) *Actor {
	manager := &Manager{ctx: context.Background()}
	return newActor(manager, telephony.CallKey{ID: "call-1", Node: "fs1"},
		"example.com", "leg-1", nil, flow, testManagerLogger(), nil, nil, nil)
}

func TestSleepDrainsInboxAndStopsOnOwnHangup(t *testing.T) {
	actor := newTestActor(&Flow{ID: "flow-1"})
	node := &Node{ID: "sleep", Runnable: "sleep", Arguments: map[string]any{"seconds": 5}}

	result := make(chan string, 1)
	go func() {
		got, _ := actor.sleep(node)
		result <- got
	}()

	// Give sleep time to enter its select loop, then flood it with unrelated
	// events. A sleeping actor must keep draining so a long sleep cannot fill
	// the inbox.
	time.Sleep(20 * time.Millisecond)
	for range 100 {
		event := esl.NewEvent()
		event.Set("Event-Name", "PLAYBACK_STOP")
		actor.Send(event)
	}
	deadline := time.Now().Add(time.Second)
	for len(actor.inbox) != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("inbox still has %d events after sleep drained", len(actor.inbox))
		}
		time.Sleep(5 * time.Millisecond)
	}

	// Another leg hanging up must not end this leg's sleep.
	agentHangup := esl.NewEvent()
	agentHangup.Set("Event-Name", "CHANNEL_HANGUP_COMPLETE")
	agentHangup.Set("Unique-ID", "agent-leg")
	actor.Send(agentHangup)
	select {
	case got := <-result:
		t.Fatalf("sleep returned %q after another leg hung up", got)
	case <-time.After(100 * time.Millisecond):
	}

	hangup := esl.NewEvent()
	hangup.Set("Event-Name", "CHANNEL_HANGUP_COMPLETE")
	hangup.Set("Unique-ID", "leg-1")
	actor.Send(hangup)
	select {
	case got := <-result:
		if got != ResultHangup {
			t.Fatalf("sleep result = %q, want %q", got, ResultHangup)
		}
	case <-time.After(time.Second):
		t.Fatal("sleep did not stop after own hangup")
	}
}

func TestBuildDigitArgsValidation(t *testing.T) {
	actor := &Actor{vars: map[string]string{"prompt": "spec/welcome.wav"}}
	valid := &Node{ID: "menu", Runnable: "menu", Arguments: map[string]any{
		"sound":            "${prompt}",
		"min":              1,
		"max":              2,
		"tries":            2,
		"timeout_ms":       5000,
		"digit_timeout_ms": 3000,
		"terminator":       "#",
		"store_variable":   "choice",
		"regexp":           "[12]",
	}}
	args, err := actor.buildDigitArgs(valid)
	if err != nil {
		t.Fatal(err)
	}
	if args.Sound != "spec/welcome.wav" || args.StoreVariable != "choice" || args.Regexp != "[12]" {
		t.Fatalf("unexpected args: %+v", args)
	}
	if args.String() != "1 2 2 5000 # spec/welcome.wav silence_stream://250 choice [12] 3000 " {
		t.Fatalf("unexpected ESL args: %q", args.String())
	}

	cases := []struct {
		name  string
		patch map[string]any
	}{
		{"missing sound", map[string]any{"sound": ""}},
		{"sound with space", map[string]any{"sound": "spec/welcome.wav extra"}},
		{"bad store variable", map[string]any{"store_variable": "bad-name"}},
		{"bad regexp", map[string]any{"regexp": "("}},
		{"regexp with space", map[string]any{"regexp": "1 2"}},
		{"min out of range", map[string]any{"min": 0}},
		{"min above max", map[string]any{"min": 3, "max": 2}},
		{"tries out of range", map[string]any{"tries": 0}},
		{"timeout too small", map[string]any{"timeout_ms": 100}},
		{"digit timeout too large", map[string]any{"digit_timeout_ms": 70000}},
		{"bad terminator", map[string]any{"terminator": "abc"}},
		{"bad transfer target", map[string]any{"transfer_on_failure": "1001 1002"}},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			arguments := map[string]any{}
			for key, value := range valid.Arguments {
				arguments[key] = value
			}
			for key, value := range tt.patch {
				arguments[key] = value
			}
			if _, err := actor.buildDigitArgs(&Node{ID: "menu", Runnable: "menu", Arguments: arguments}); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}

func TestActorFallbackOnNoRoute(t *testing.T) {
	flow := &Flow{ID: "fallback-flow", Version: 3, Start: "start", Fallback: "fallback", Nodes: []Node{
		{ID: "start", Runnable: "start", Transitions: []Transition{{Result: ResultSuccess, Next: "work"}}},
		{ID: "work", Runnable: "assignment", Transitions: []Transition{{Result: ResultSuccess, Next: "hangup"}}},
		{ID: "fallback", Runnable: "hangup"},
		{ID: "hangup", Runnable: "hangup"},
	}}
	actor := newTestActor(flow)
	executed := make([]string, 0, 3)
	actor.execute = func(node *Node) (string, bool) {
		executed = append(executed, node.ID)
		switch node.ID {
		case "start":
			return ResultSuccess, false
		case "work":
			return ResultError, false
		case "fallback":
			return ResultHangup, true
		default:
			return ResultHangup, true
		}
	}
	actor.run()
	if len(executed) != 3 || executed[0] != "start" || executed[1] != "work" || executed[2] != "fallback" {
		t.Fatalf("executed = %v, want start, work, fallback", executed)
	}
}

func TestActorMaxStepsEntersFallback(t *testing.T) {
	flow := &Flow{ID: "loop-flow", Version: 1, Start: "loop", Fallback: "fallback", Nodes: []Node{
		{ID: "loop", Runnable: "assignment", Transitions: []Transition{{Result: ResultSuccess, Next: "loop"}}},
		{ID: "fallback", Runnable: "hangup"},
	}}
	actor := newTestActor(flow)
	executed := make([]string, 0, maxFlowSteps+1)
	actor.execute = func(node *Node) (string, bool) {
		executed = append(executed, node.ID)
		if node.ID == "fallback" {
			return ResultHangup, true
		}
		return ResultSuccess, false
	}
	actor.run()
	if len(executed) != maxFlowSteps+1 {
		t.Fatalf("executed %d nodes, want %d", len(executed), maxFlowSteps+1)
	}
	if executed[len(executed)-1] != "fallback" {
		t.Fatalf("last node = %q, want fallback", executed[len(executed)-1])
	}
}

func TestActorFallbackDoesNotLoop(t *testing.T) {
	flow := &Flow{ID: "fallback-fail", Version: 1, Start: "start", Fallback: "fallback", Nodes: []Node{
		{ID: "start", Runnable: "assignment"},
		{ID: "fallback", Runnable: "assignment"},
	}}
	actor := newTestActor(flow)
	executed := make([]string, 0, 2)
	actor.execute = func(node *Node) (string, bool) {
		executed = append(executed, node.ID)
		return ResultError, false
	}
	actor.run()
	if len(executed) != 2 || executed[0] != "start" || executed[1] != "fallback" {
		t.Fatalf("executed = %v, want start then fallback once", executed)
	}
}

type recordingFlowSink struct {
	records []cdr.FlowRecord
}

func (s *recordingFlowSink) Enqueue(record cdr.FlowRecord) {
	s.records = append(s.records, record)
}

func TestRecordNodeIncludesFlowMetadata(t *testing.T) {
	sink := &recordingFlowSink{}
	actor := newTestActor(&Flow{ID: "support", Version: 7})
	actor.sink = sink
	actor.recordNode(&Node{ID: "menu", Title: "menu", Runnable: "menu"}, ResultSuccess, time.Now())
	if len(sink.records) != 1 {
		t.Fatalf("records = %d, want 1", len(sink.records))
	}
	record := sink.records[0]
	if record.FlowID != "support" || record.FlowVersion != 7 {
		t.Fatalf("flow metadata = %s/%d, want support/7", record.FlowID, record.FlowVersion)
	}
	if record.FlowNodeID != "menu" || record.Runnable != "menu" || record.Result != ResultSuccess {
		t.Fatalf("unexpected record: %+v", record)
	}
}
