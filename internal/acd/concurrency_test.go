package acd

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/telephony"
)

func (h *queueHarness) createCallerWithExtension(t *testing.T, callID, leg, extension string) {
	t.Helper()
	e := esl.NewEvent()
	e.Node = "fs1"
	e.Set("Event-Name", "CHANNEL_CREATE")
	e.Set("Unique-ID", leg)
	e.Set("variable_cc_call_id", callID)
	e.Set("variable_cc_call_id", callID)
	e.Set("variable_cc_domain", "ssa.dialme.cn")
	e.Set("variable_cc_device_number", extension)
	e.Set("variable_cc_primary_leg", "true")
	e.Set("Caller-Caller-ID-Number", extension)
	e.Set("Caller-Destination-Number", "9999")
	e.Set("Call-Direction", "inbound")
	h.calls.HandleEvent(e)
	waitFor(t, time.Second, func() bool {
		call, ok := h.calls.Get(telephony.CallKey{Node: "fs1", ID: callID})
		return ok && call.Snapshot().ActiveLegCount == 1
	})
}

func TestConcurrentQueueEnqueueRespectsAgentCapacity(t *testing.T) {
	const callers = 8

	h := newQueueHarness(t)
	h.setQueue(t, QueueDefinition{
		MaxWait:     2 * time.Second,
		RingTimeout: time.Second,
		Members:     enabledMembers("1001", "1002"),
	})
	h.login(t, "1001", "1002")

	for i := range callers {
		h.createCallerWithExtension(t,
			fmt.Sprintf("queue-concurrent-call-%d", i),
			fmt.Sprintf("queue-concurrent-leg-%d", i),
			fmt.Sprintf("30%02d", i),
		)
	}

	type enqueueResult struct {
		handle Handle
		err    error
	}
	results := make(chan enqueueResult, callers)
	var wg sync.WaitGroup
	for i := range callers {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			handle, err := h.acd.Enqueue(h.ctx, Request{
				CallKey:     telephony.CallKey{Node: "fs1", ID: fmt.Sprintf("queue-concurrent-call-%d", i)},
				CallerLegID: fmt.Sprintf("queue-concurrent-leg-%d", i),
				Domain:      "ssa.dialme.cn",
				QueueName:   "support",
				OnDone:      func(error) {},
			})
			results <- enqueueResult{handle: handle, err: err}
		}(i)
	}
	wg.Wait()
	close(results)

	handles := make([]Handle, 0, callers)
	for result := range results {
		if result.err != nil {
			t.Fatalf("concurrent enqueue failed: %v", result.err)
		}
		handles = append(handles, result.handle)
	}

	waitFor(t, 2*time.Second, func() bool {
		state, err := h.acd.QueueState(h.ctx, "ssa.dialme.cn", "support")
		return err == nil && state.AssignedAgents == 2 && state.WaitingCalls == callers-2 && state.Agents.Busy == 2
	})

	state, err := h.acd.QueueState(h.ctx, "ssa.dialme.cn", "support")
	if err != nil {
		t.Fatal(err)
	}
	if state.AssignedAgents != 2 || state.WaitingCalls != callers-2 {
		t.Fatalf("unexpected queue state: %+v", state)
	}
	if state.Agents.Available != 0 || state.Agents.Busy != 2 {
		t.Fatalf("unexpected agent counts: %+v", state.Agents)
	}

	for _, handle := range handles {
		if handle != nil {
			handle.Cancel(CancelByFlow)
		}
	}
	waitFor(t, 2*time.Second, func() bool {
		state, err := h.acd.QueueState(h.ctx, "ssa.dialme.cn", "support")
		return err == nil && state.WaitingCalls == 0 && state.AssignedAgents == 0
	})

	for _, extension := range []string{"1001", "1002"} {
		if info, ok := h.calls.Devices().AgentInfo("ssa.dialme.cn", userIDFor(extension)); ok && info.Assignment != nil {
			t.Fatalf("agent %s leaked assignment: %+v", extension, info.Assignment)
		}
	}
}

// TestActorConcurrentMessages hammers the actor mailbox with concurrent
// enqueues, caller-hangup events and cancels, then asserts every waiter
// finished and no assignment leaked. Run with -race.
func TestActorConcurrentMessages(t *testing.T) {
	const callers = 6

	h := newQueueHarness(t)
	h.setQueue(t, QueueDefinition{
		MaxWait:     5 * time.Second,
		RingTimeout: time.Second,
		Members:     enabledMembers("1001", "1002"),
	})
	h.login(t, "1001", "1002")

	for i := range callers {
		h.createCallerWithExtension(t,
			fmt.Sprintf("actor-call-%d", i),
			fmt.Sprintf("actor-leg-%d", i),
			fmt.Sprintf("31%02d", i),
		)
	}

	dones := make([]chan error, callers)
	handles := make([]Handle, callers)
	var wg sync.WaitGroup
	for i := range callers {
		dones[i] = make(chan error, 1)
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			handle, err := h.acd.Enqueue(h.ctx, Request{
				CallKey:     telephony.CallKey{Node: "fs1", ID: fmt.Sprintf("actor-call-%d", i)},
				CallerLegID: fmt.Sprintf("actor-leg-%d", i),
				Domain:      "ssa.dialme.cn",
				QueueName:   "support",
				OnDone:      func(err error) { dones[i] <- err },
			})
			if err == nil {
				handles[i] = handle
			}
		}(i)
	}
	// Concurrent endings: half by hangup event, half by handle cancel.
	for i := range callers {
		if i%2 == 0 {
			h.hangupCaller(t, fmt.Sprintf("actor-call-%d", i), fmt.Sprintf("actor-leg-%d", i))
		}
	}
	wg.Wait()
	for i := range callers {
		if i%2 == 1 && handles[i] != nil {
			handles[i].Cancel(CancelCallerHangup)
		}
	}
	for i := range callers {
		select {
		case <-dones[i]:
		case <-time.After(3 * time.Second):
			t.Fatalf("caller %d OnDone not delivered", i)
		}
	}

	waitFor(t, 2*time.Second, func() bool {
		state, err := h.acd.QueueState(h.ctx, "ssa.dialme.cn", "support")
		return err == nil && state.WaitingCalls == 0 && state.AssignedAgents == 0
	})
	for _, extension := range []string{"1001", "1002"} {
		if info, ok := h.calls.Devices().AgentInfo("ssa.dialme.cn", userIDFor(extension)); ok && info.Assignment != nil {
			t.Fatalf("agent %s leaked assignment: %+v", extension, info.Assignment)
		}
	}
}
