package telephony

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/esl"
)

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func event(name, leg, callID string) *esl.Event {
	e := esl.NewEvent()
	e.Set("Event-Name", name)
	e.Set("Unique-ID", leg)
	e.Set("variable_cc_call_id", callID)
	e.Set("Caller-Caller-ID-Number", "1000")
	e.Set("Caller-Destination-Number", "2000")
	e.Set("variable_domain_name", "example.com")
	e.Set("Call-Direction", "inbound")
	return e
}

func bridgeEvent(leg, callID, aLeg, bLeg string) *esl.Event {
	e := event("CHANNEL_BRIDGE", leg, callID)
	e.Set("Bridge-A-Unique-ID", aLeg)
	e.Set("Bridge-B-Unique-ID", bLeg)
	return e
}

func waitFor(t *testing.T, d time.Duration, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("timeout waiting for condition")
}

func TestManagerGroupsLegsByCallID(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mgr := NewManager(ctx, testLogger())

	mgr.HandleEvent(event("CHANNEL_CREATE", "leg-a", "call-1"))
	mgr.HandleEvent(event("CHANNEL_CREATE", "leg-b", "call-1"))
	mgr.HandleEvent(event("CHANNEL_ANSWER", "leg-a", "call-1"))
	mgr.HandleEvent(bridgeEvent("leg-b", "call-1", "leg-a", "leg-b"))

	waitFor(t, time.Second, func() bool { return mgr.Count() == 1 })
	call, ok := mgr.Get("call-1")
	if !ok {
		t.Fatal("call not found")
	}
	waitFor(t, time.Second, func() bool {
		info := call.Snapshot()
		return info.State == StateBridged.String() && info.Legs == 2
	})

	// A-leg 是 primary leg。它挂断后 Call 进入 hangup，但 B-leg 还存在，
	// 不能直接关闭整个 Call。
	mgr.HandleEvent(event("CHANNEL_HANGUP_COMPLETE", "leg-a", "call-1"))
	waitFor(t, time.Second, func() bool {
		info := call.Snapshot()
		return info.State == StateHangup.String() && info.Legs == 2
	})
	mgr.HandleEvent(event("CHANNEL_DESTROY", "leg-a", "call-1"))
	waitFor(t, time.Second, func() bool {
		return mgr.Count() == 1 && call.Snapshot().Legs == 1
	})

	mgr.HandleEvent(event("CHANNEL_HANGUP_COMPLETE", "leg-b", "call-1"))
	mgr.HandleEvent(event("CHANNEL_DESTROY", "leg-b", "call-1"))
	waitFor(t, time.Second, func() bool { return mgr.Count() == 0 })
}

func TestManagerDestroyOneLegKeepsCall(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mgr := NewManager(ctx, testLogger())

	mgr.HandleEvent(event("CHANNEL_CREATE", "leg-a", "call-2"))
	mgr.HandleEvent(event("CHANNEL_CREATE", "leg-b", "call-2"))
	waitFor(t, time.Second, func() bool { return mgr.Count() == 1 })

	mgr.HandleEvent(event("CHANNEL_DESTROY", "leg-b", "call-2"))
	waitFor(t, time.Second, func() bool {
		call, ok := mgr.Get("call-2")
		return ok && call.Snapshot().Legs == 1
	})

	mgr.HandleEvent(event("CHANNEL_DESTROY", "leg-a", "call-2"))
	waitFor(t, time.Second, func() bool { return mgr.Count() == 0 })
}

func TestManagerLateEventAfterCloseDoesNotCreateCall(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mgr := NewManager(ctx, testLogger())

	mgr.HandleEvent(event("CHANNEL_CREATE", "leg-a", "call-3"))
	mgr.HandleEvent(event("CHANNEL_CREATE", "leg-b", "call-3"))
	mgr.HandleEvent(event("CHANNEL_DESTROY", "leg-a", "call-3"))
	mgr.HandleEvent(event("CHANNEL_DESTROY", "leg-b", "call-3"))
	waitFor(t, time.Second, func() bool { return mgr.Count() == 0 })

	mgr.mutex.RLock()
	legMappings := len(mgr.legToCall)
	mgr.mutex.RUnlock()
	if legMappings != 0 {
		t.Fatalf("leg mappings leaked after close: %d", legMappings)
	}

	// A/B 都 DESTROY 之后，迟到的 B-leg HANGUP 不能重新创建 Call。
	mgr.HandleEvent(event("CHANNEL_HANGUP_COMPLETE", "leg-b", "call-3"))
	time.Sleep(30 * time.Millisecond)
	if got := mgr.Count(); got != 0 {
		t.Fatalf("late event created %d call(s)", got)
	}
}

func TestManagerBridgeHeaderMapsBothLegs(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mgr := NewManager(ctx, testLogger())

	mgr.HandleEvent(event("CHANNEL_CREATE", "leg-a", "call-4"))
	// 只通过 CHANNEL_BRIDGE 的 Bridge-A/B header 引入 B-leg。
	mgr.HandleEvent(bridgeEvent("leg-a", "call-4", "leg-a", "leg-b"))

	waitFor(t, time.Second, func() bool {
		call, ok := mgr.Get("call-4")
		return ok && call.Snapshot().Legs == 2
	})

	// B-leg 的后续事件应通过 bridge mapping 回到 call-4，而不是新建 Call。
	mgr.HandleEvent(event("CHANNEL_HANGUP_COMPLETE", "leg-b", "call-4"))
	time.Sleep(20 * time.Millisecond)
	if got := mgr.Count(); got != 1 {
		t.Fatalf("expected one call, got %d", got)
	}
	mgr.HandleEvent(event("CHANNEL_DESTROY", "leg-b", "call-4"))
	mgr.HandleEvent(event("CHANNEL_HANGUP_COMPLETE", "leg-a", "call-4"))
	mgr.HandleEvent(event("CHANNEL_DESTROY", "leg-a", "call-4"))
	waitFor(t, time.Second, func() bool { return mgr.Count() == 0 })
}

func TestManagerDoesNotCreateCallWithoutID(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mgr := NewManager(ctx, testLogger())

	e := esl.NewEvent()
	e.Set("Event-Name", "CHANNEL_CREATE")
	mgr.HandleEvent(e)
	if mgr.Count() != 0 {
		t.Fatalf("unexpected call count %d", mgr.Count())
	}
}
