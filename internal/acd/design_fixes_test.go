package acd

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/telephony"
)

func TestFlowCancelIsNotCountedAsAbandoned(t *testing.T) {
	h := newQueueHarness(t)
	h.setQueue(t, QueueDefinition{MaxWait: time.Minute, MOH: "none", Members: enabledMembers()})
	h.createCaller(t, "call-cancel-stat", "caller-cancel-stat")
	handle, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:     telephony.CallKey{Node: "fs1", ID: "call-cancel-stat"},
		CallerLegID: "caller-cancel-stat",
		Domain:      "ssa.dialme.cn",
		QueueName:   "support",
		OnDone:      func(error) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	handle.Cancel(CancelByFlow)
	waitFor(t, 2*time.Second, func() bool {
		state, err := h.acd.QueueState(context.Background(), "ssa.dialme.cn", "support")
		return err == nil && state.Stats.Canceled == 1
	})
	state, err := h.acd.QueueState(context.Background(), "ssa.dialme.cn", "support")
	if err != nil {
		t.Fatal(err)
	}
	if state.Stats.Abandoned != 0 || state.Stats.Canceled != 1 {
		t.Fatalf("stats = %+v, want canceled=1 abandoned=0", state.Stats)
	}
}

func TestRequeueKeepsArrivalOrder(t *testing.T) {
	s := newActorState(&manager{})
	qs := s.queue(queueKey{Domain: "ssa.dialme.cn", Name: "support"})
	older := &waiter{id: 1, seq: 1}
	newer := &waiter{id: 2, seq: 2}
	s.attach(older, qs)
	s.attach(newer, qs)

	// Both were offered concurrently, so both left the waiting list. They
	// fail out of order; reinsertion must restore arrival order, not failure
	// order.
	qs.waiters.Remove(older.element)
	older.element = nil
	qs.waiters.Remove(newer.element)
	newer.element = nil
	s.insertOrdered(newer, qs)
	s.insertOrdered(older, qs)

	if front := qs.waiters.Front().Value.(*waiter); front.id != older.id {
		t.Fatalf("front waiter = %d, want older waiter %d", front.id, older.id)
	}
}

func TestSharedAgentGoesToQueueWithOldestWaitingCaller(t *testing.T) {
	h := newQueueHarness(t)
	for _, name := range []string{"sales", "support"} {
		h.provider.set(t, QueueDefinition{
			Name:    name,
			Enabled: true,
			Members: enabledMembers("1001"),
		})
		if err := h.acd.ReloadQueue(h.ctx, "ssa.dialme.cn", name); err != nil {
			t.Fatal(err)
		}
	}
	h.login(t, "1001")
	if _, err := h.calls.Devices().AgentPause("ssa.dialme.cn", userIDFor("1001"), "test"); err != nil {
		t.Fatal(err)
	}

	// Caller B waits first (in support); caller A waits later (in sales).
	// Both queues share agent 1001.
	h.createCaller(t, "call-oldest", "caller-oldest")
	h.createCaller(t, "call-newer", "caller-newer")
	for _, req := range []Request{
		{
			CallKey: telephony.CallKey{Node: "fs1", ID: "call-oldest"}, CallerLegID: "caller-oldest",
			Domain: "ssa.dialme.cn", QueueName: "support", OnDone: func(error) {},
		},
		{
			CallKey: telephony.CallKey{Node: "fs1", ID: "call-newer"}, CallerLegID: "caller-newer",
			Domain: "ssa.dialme.cn", QueueName: "sales", OnDone: func(error) {},
		},
	} {
		if _, err := h.acd.Enqueue(h.ctx, req); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h.calls.Devices().AgentResume("ssa.dialme.cn", userIDFor("1001")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 2*time.Second, func() bool { return h.bgapi() != "" })
	if command := h.bgapi(); !strings.Contains(command, "cc_call_id=call-oldest") {
		t.Fatalf("shared agent offered to newer caller first: %s", command)
	}
}

func TestSharedAgentsGlobalFIFOAcrossQueues(t *testing.T) {
	h := newQueueHarness(t)
	for _, name := range []string{"sales", "support"} {
		h.provider.set(t, QueueDefinition{
			Name:    name,
			Enabled: true,
			Members: enabledMembers("1001", "1002"),
		})
		if err := h.acd.ReloadQueue(h.ctx, "ssa.dialme.cn", name); err != nil {
			t.Fatal(err)
		}
	}
	h.login(t, "1001", "1002")
	for _, ext := range []string{"1001", "1002"} {
		if _, err := h.calls.Devices().AgentPause("ssa.dialme.cn", userIDFor(ext), "test"); err != nil {
			t.Fatal(err)
		}
	}
	// support: old (seq 1), newest (seq 3). sales: middle (seq 2).
	// With two shared agents, support must not take both for its own callers.
	callers := []struct {
		id, queue string
	}{
		{"call-a", "support"},
		{"call-b", "sales"},
		{"call-c", "support"},
	}
	for _, c := range callers {
		h.createCaller(t, c.id, "caller-"+c.id)
	}
	for _, c := range callers {
		if _, err := h.acd.Enqueue(h.ctx, Request{
			CallKey:     telephony.CallKey{Node: "fs1", ID: c.id},
			CallerLegID: "caller-" + c.id,
			Domain:      "ssa.dialme.cn",
			QueueName:   c.queue,
			OnDone:      func(error) {},
		}); err != nil {
			t.Fatal(err)
		}
	}
	for _, ext := range []string{"1001", "1002"} {
		if _, err := h.calls.Devices().AgentResume("ssa.dialme.cn", userIDFor(ext)); err != nil {
			t.Fatal(err)
		}
	}
	assigned := func() map[string]bool {
		out := make(map[string]bool)
		for _, ext := range []string{"1001", "1002"} {
			info, ok := h.calls.Devices().AgentInfo("ssa.dialme.cn", userIDFor(ext))
			if ok && info.Assignment != nil {
				out[info.Assignment.CallID] = true
			}
		}
		return out
	}
	waitFor(t, 2*time.Second, func() bool { return len(assigned()) == 2 })
	got := assigned()
	if !got["call-a"] || !got["call-b"] || got["call-c"] {
		t.Fatalf("shared agents assigned = %v, want oldest call-a and call-b, not newer call-c", got)
	}
}

func TestBlockedOnDoneDoesNotStallActor(t *testing.T) {
	h := newQueueHarness(t)
	h.setQueue(t, QueueDefinition{
		MaxWait: 50 * time.Millisecond,
		MOH:     "none",
		Members: enabledMembers("1001"),
	})
	h.createCaller(t, "call-blocked-done", "caller-blocked-done")
	started := make(chan struct{})
	release := make(chan struct{})
	if _, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:     telephony.CallKey{Node: "fs1", ID: "call-blocked-done"},
		CallerLegID: "caller-blocked-done",
		Domain:      "ssa.dialme.cn",
		QueueName:   "support",
		OnDone: func(error) {
			close(started)
			<-release
		},
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("OnDone did not start")
	}
	result := make(chan error, 1)
	go func() {
		_, err := h.acd.QueueState(context.Background(), "ssa.dialme.cn", "support")
		result <- err
	}()
	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("QueueState failed while OnDone blocked: %v", err)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("actor stalled behind a blocked OnDone callback")
	}
	close(release)
}

type serialReloadProvider struct {
	mu       sync.Mutex
	started  chan struct{}
	release  chan struct{}
	calls    int
	old      QueueDefinition
	started1 sync.Once
}

func (p *serialReloadProvider) LoadQueue(_ context.Context, domain, name string) (*QueueDefinition, error) {
	p.mu.Lock()
	p.calls++
	call := p.calls
	p.mu.Unlock()
	if call == 1 {
		p.started1.Do(func() { close(p.started) })
		<-p.release
		def := p.old
		return &def, nil
	}
	return nil, ErrQueueNotFound
}

func TestReloadQueueSerializesStaleLoadWithDelete(t *testing.T) {
	p := &serialReloadProvider{started: make(chan struct{}), release: make(chan struct{})}
	p.old = QueueDefinition{
		Domain: "ssa.dialme.cn", Name: "support", Enabled: true,
		Strategy: StrategyLongestIdle, Members: []QueueMember{},
	}
	if err := NormalizeQueueDefinition(&p.old); err != nil {
		t.Fatal(err)
	}
	h := newQueueHarness(t, WithQueueProvider(p))

	first := make(chan error, 1)
	go func() { first <- h.acd.ReloadQueue(context.Background(), "ssa.dialme.cn", "support") }()
	select {
	case <-p.started:
	case <-time.After(time.Second):
		t.Fatal("first reload did not load")
	}

	second := make(chan error, 1)
	go func() { second <- h.acd.ReloadQueue(context.Background(), "ssa.dialme.cn", "support") }()
	time.Sleep(30 * time.Millisecond)
	p.mu.Lock()
	callsWhileFirstBlocked := p.calls
	p.mu.Unlock()
	if callsWhileFirstBlocked != 1 {
		t.Fatalf("second reload loaded concurrently: calls = %d", callsWhileFirstBlocked)
	}
	close(p.release)
	for i, ch := range []chan error{first, second} {
		if err := <-ch; err != nil {
			t.Fatalf("reload %d: %v", i+1, err)
		}
	}
	if _, err := h.acd.QueueState(context.Background(), "ssa.dialme.cn", "support"); !errors.Is(err, ErrQueueNotFound) {
		t.Fatalf("deleted queue resurrected: %v", err)
	}
}
