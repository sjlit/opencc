package call

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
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

func eventOnNode(name, leg, callID, node string) *esl.Event {
	e := event(name, leg, callID)
	e.Node = node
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
	ctx := t.Context()
	mgr := NewManager(ctx, testLogger())

	mgr.HandleEvent(event("CHANNEL_CREATE", "leg-a", "call-1"))
	mgr.HandleEvent(event("CHANNEL_CREATE", "leg-b", "call-1"))
	mgr.HandleEvent(event("CHANNEL_ANSWER", "leg-a", "call-1"))
	mgr.HandleEvent(bridgeEvent("leg-b", "call-1", "leg-a", "leg-b"))

	waitFor(t, time.Second, func() bool { return mgr.Count() == 1 })
	call, ok := mgr.Get(CallKey{ID: "call-1"})
	if !ok {
		t.Fatal("call not found")
	}
	waitFor(t, time.Second, func() bool {
		info := call.Snapshot()
		return info.State == StateBridged.String() && info.ActiveLegCount == 2
	})

	// A-leg 是 primary leg。它挂断后 Call 进入 ending，但 B-leg 还存在，
	// 不能直接关闭整个 Call。
	mgr.HandleEvent(event("CHANNEL_HANGUP_COMPLETE", "leg-a", "call-1"))
	waitFor(t, time.Second, func() bool {
		info := call.Snapshot()
		return info.State == StateEnding.String() && info.LegCount == 2
	})
	mgr.HandleEvent(event("CHANNEL_DESTROY", "leg-a", "call-1"))
	waitFor(t, time.Second, func() bool {
		info := call.Snapshot()
		return mgr.Count() == 1 && info.LegCount == 2 && info.ActiveLegCount == 1
	})

	mgr.HandleEvent(event("CHANNEL_HANGUP_COMPLETE", "leg-b", "call-1"))
	mgr.HandleEvent(event("CHANNEL_DESTROY", "leg-b", "call-1"))
	waitFor(t, time.Second, func() bool { return mgr.Count() == 0 })
}

func TestManagerForceHangupCallback(t *testing.T) {
	ctx := t.Context()
	forced := make(chan CallInfo, 1)
	mgr := NewManager(ctx, testLogger(), ManagerOptions{
		PrimaryHangupGrace: 20 * time.Millisecond,
		ForceHangup: func(info CallInfo) {
			forced <- info
		},
	})
	defer mgr.Close()

	mgr.HandleEvent(event("CHANNEL_CREATE", "leg-a", "call-force"))
	mgr.HandleEvent(event("CHANNEL_CREATE", "leg-b", "call-force"))
	mgr.HandleEvent(event("CHANNEL_HANGUP_COMPLETE", "leg-a", "call-force"))

	select {
	case info := <-forced:
		if info.State != StateEnded.String() || info.ActiveLegCount != 0 || info.EndReason != "timeout" {
			t.Fatalf("unexpected forced close: %+v", info)
		}
		found := false
		for _, leg := range info.Legs {
			if leg.LegID == "leg-b" && leg.ForceClosed {
				found = true
			}
		}
		if !found {
			t.Fatalf("leg-b was not marked force_close: %+v", info.Legs)
		}
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for force hangup callback")
	}
}

func TestManagerDestroyOneLegKeepsCall(t *testing.T) {
	ctx := t.Context()
	mgr := NewManager(ctx, testLogger())

	mgr.HandleEvent(event("CHANNEL_CREATE", "leg-a", "call-2"))
	mgr.HandleEvent(event("CHANNEL_CREATE", "leg-b", "call-2"))
	waitFor(t, time.Second, func() bool { return mgr.Count() == 1 })

	mgr.HandleEvent(event("CHANNEL_DESTROY", "leg-b", "call-2"))
	waitFor(t, time.Second, func() bool {
		call, ok := mgr.Get(CallKey{ID: "call-2"})
		return ok && call.Snapshot().ActiveLegCount == 1
	})

	mgr.HandleEvent(event("CHANNEL_DESTROY", "leg-a", "call-2"))
	waitFor(t, time.Second, func() bool { return mgr.Count() == 0 })
}

func TestManagerLateEventAfterCloseDoesNotCreateCall(t *testing.T) {
	ctx := t.Context()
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
	ctx := t.Context()
	mgr := NewManager(ctx, testLogger())

	mgr.HandleEvent(event("CHANNEL_CREATE", "leg-a", "call-4"))
	// 只通过 CHANNEL_BRIDGE 的 Bridge-A/B header 引入 B-leg。
	mgr.HandleEvent(bridgeEvent("leg-a", "call-4", "leg-a", "leg-b"))

	waitFor(t, time.Second, func() bool {
		call, ok := mgr.Get(CallKey{ID: "call-4"})
		return ok && call.Snapshot().ActiveLegCount == 2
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

func TestBridgeDoesNotCopyLegMetadata(t *testing.T) {
	ctx := t.Context()
	mgr := NewManager(ctx, testLogger())
	defer mgr.Close()

	createA := eventOnNode("CHANNEL_CREATE", "leg-a", "call-bridge-meta", "fs1")
	createA.Set("variable_cc_device_number", "1001")
	createA.Set("variable_cc_domain", "a.example.com")
	mgr.HandleEvent(createA)
	waitFor(t, time.Second, func() bool {
		call, ok := mgr.Get(CallKey{Node: "fs1", ID: "call-bridge-meta"})
		return ok && call.Snapshot().ActiveLegCount == 1
	})

	bridge := bridgeEvent("leg-a", "call-bridge-meta", "leg-a", "leg-b")
	bridge.Node = "fs1"
	bridge.Set("variable_cc_device_number", "1001")
	bridge.Set("variable_cc_domain", "a.example.com")
	mgr.HandleEvent(bridge)
	waitFor(t, time.Second, func() bool {
		call, ok := mgr.Get(CallKey{Node: "fs1", ID: "call-bridge-meta"})
		return ok && call.Snapshot().ActiveLegCount == 2
	})

	call, ok := mgr.Get(CallKey{Node: "fs1", ID: "call-bridge-meta"})
	if !ok {
		t.Fatal("call not found")
	}
	if leg := snapshotLeg(call.Snapshot(), "leg-b"); leg == nil {
		t.Fatal("bridge leg not found")
	} else if leg.DeviceNumber != "" {
		t.Fatalf("bridge copied extension %q onto the other leg", leg.DeviceNumber)
	}

	answerB := eventOnNode("CHANNEL_ANSWER", "leg-b", "call-bridge-meta", "fs1")
	answerB.Set("variable_cc_device_number", "1002")
	answerB.Set("variable_cc_domain", "b.example.com")
	mgr.HandleEvent(answerB)
	waitFor(t, time.Second, func() bool {
		call, ok := mgr.Get(CallKey{Node: "fs1", ID: "call-bridge-meta"})
		if !ok {
			return false
		}
		leg := snapshotLeg(call.Snapshot(), "leg-b")
		return leg != nil && leg.DeviceNumber == "1002" && leg.Domain == "b.example.com"
	})

	binding, ok := mgr.DeviceBinding("b.example.com", "1002")
	if !ok || binding.LegID != "leg-b" || binding.CallKey.ID != "call-bridge-meta" {
		t.Fatalf("target extension binding = %+v, ok=%v", binding, ok)
	}
}

func snapshotLeg(info CallInfo, id string) *LegInfo {
	for i := range info.Legs {
		if info.Legs[i].LegID == id {
			return &info.Legs[i]
		}
	}
	return nil
}

func TestCallSendReturnsErrInboxFull(t *testing.T) {
	c := &Call{
		ctx:   context.Background(),
		inbox: make(chan *esl.Event),
	}
	if err := c.Send(event("CHANNEL_CREATE", "leg-a", "call-1")); !errors.Is(err, ErrInboxFull) {
		t.Fatalf("expected ErrInboxFull, got %v", err)
	}
}

func TestCallSendAfterClose(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c := &Call{
		ctx:   ctx,
		inbox: make(chan *esl.Event, 1),
	}
	if err := c.Send(event("CHANNEL_CREATE", "leg-a", "call-1")); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestRecoverCallSwallowsPanic(t *testing.T) {
	func() {
		defer recoverCall(testLogger(), "call-1")
		panic("boom")
	}()
}

func TestCallKeepsLegHistoryAfterClose(t *testing.T) {
	ctx := t.Context()

	closed := make(chan CallInfo, 1)
	call := newCall(ctx, CallKey{Node: "fs1", ID: "call-history"}, testDomain, time.Now(), testLogger(), func(_ *Call, info CallInfo) {
		closed <- info
	}, nil, 30*time.Second, 0)
	call.start()

	bridge := bridgeEvent("leg-a", "call-history", "leg-a", "leg-b")
	bridge.Node = "fs1"
	events := []*esl.Event{
		eventOnNode("CHANNEL_CREATE", "leg-a", "call-history", "fs1"),
		eventOnNode("CHANNEL_CREATE", "leg-b", "call-history", "fs1"),
		eventOnNode("CHANNEL_ANSWER", "leg-a", "call-history", "fs1"),
		bridge,
		eventOnNode("CHANNEL_HANGUP_COMPLETE", "leg-a", "call-history", "fs1"),
		eventOnNode("CHANNEL_DESTROY", "leg-a", "call-history", "fs1"),
		eventOnNode("CHANNEL_HANGUP_COMPLETE", "leg-b", "call-history", "fs1"),
		eventOnNode("CHANNEL_DESTROY", "leg-b", "call-history", "fs1"),
	}
	for _, event := range events {
		if err := call.Send(event); err != nil {
			t.Fatalf("send event %s: %v", event.Name(), err)
		}
	}

	var info CallInfo
	select {
	case info = <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting for call to close")
	}

	if info.State != StateEnded.String() {
		t.Fatalf("unexpected state %q", info.State)
	}
	if info.EndReason != "normal" {
		t.Fatalf("unexpected end reason %q", info.EndReason)
	}
	if info.Node != "fs1" || info.CallID != "call-history" {
		t.Fatalf("unexpected identity node=%q id=%q", info.Node, info.CallID)
	}
	if info.LegCount != 2 || info.ActiveLegCount != 0 {
		t.Fatalf("unexpected leg counts legs=%d active=%d", info.LegCount, info.ActiveLegCount)
	}
	if len(info.Legs) != 2 {
		t.Fatalf("expected 2 leg details, got %d", len(info.Legs))
	}
	for _, leg := range info.Legs {
		if leg.State != string(LegEnded) {
			t.Fatalf("leg %s state %q, want ended", leg.LegID, leg.State)
		}
		if leg.DestroyedAt == nil || leg.HangupAt == nil {
			t.Fatalf("leg %s missing timestamps: hangup=%v destroyed=%v", leg.LegID, leg.HangupAt, leg.DestroyedAt)
		}
		if leg.LegID == "leg-a" && !leg.Primary {
			t.Fatal("leg-a should be primary")
		}
	}
}

func TestCallMaxLifetimeEndReason(t *testing.T) {
	ctx := t.Context()

	closed := make(chan CallInfo, 1)
	call := newCall(ctx, CallKey{Node: "fs1", ID: "call-max"}, testDomain, time.Now(), testLogger(), func(_ *Call, info CallInfo) {
		closed <- info
	}, nil, time.Second, 20*time.Millisecond)
	call.start()

	select {
	case info := <-closed:
		if info.EndReason != "max_duration" {
			t.Fatalf("unexpected end reason %q", info.EndReason)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting for max lifetime close")
	}
}

func TestCallShutdownEndReason(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	closed := make(chan CallInfo, 1)
	call := newCall(ctx, CallKey{Node: "fs1", ID: "call-shutdown"}, testDomain, time.Now(), testLogger(), func(_ *Call, info CallInfo) {
		closed <- info
	}, nil, time.Second, 0)
	call.start()
	cancel()

	select {
	case info := <-closed:
		if info.EndReason != "shutdown" {
			t.Fatalf("unexpected end reason %q", info.EndReason)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting for shutdown close")
	}
}

func TestCallExplicitPrimaryOverridesFirstSeen(t *testing.T) {
	ctx := t.Context()
	mgr := NewManager(ctx, testLogger())

	mgr.HandleEvent(event("CHANNEL_CREATE", "leg-b", "call-primary"))
	primary := event("CHANNEL_CREATE", "leg-a", "call-primary")
	primary.Set("variable_cc_primary_leg", "true")
	mgr.HandleEvent(primary)

	waitFor(t, time.Second, func() bool { return mgr.Count() == 1 })
	call, ok := mgr.Get(CallKey{ID: "call-primary"})
	if !ok {
		t.Fatal("call not found")
	}
	waitFor(t, time.Second, func() bool { return len(call.Snapshot().Legs) == 2 })

	info := call.Snapshot()
	for _, leg := range info.Legs {
		want := leg.LegID == "leg-a"
		if leg.Primary != want {
			t.Fatalf("leg %s primary=%v, want %v", leg.LegID, leg.Primary, want)
		}
	}
}

func TestManagerKeepsSameCallIDOnDifferentNodes(t *testing.T) {
	ctx := t.Context()
	mgr := NewManager(ctx, testLogger())

	mgr.HandleEvent(eventOnNode("CHANNEL_CREATE", "leg-a1", "shared", "fs1"))
	mgr.HandleEvent(eventOnNode("CHANNEL_CREATE", "leg-a2", "shared", "fs2"))
	waitFor(t, time.Second, func() bool { return mgr.Count() == 2 })

	if _, ok := mgr.Get(CallKey{Node: "fs1", ID: "shared"}); !ok {
		t.Fatal("call on fs1 not found")
	}
	if _, ok := mgr.Get(CallKey{Node: "fs2", ID: "shared"}); !ok {
		t.Fatal("call on fs2 not found")
	}
	if got := len(mgr.FindByID("", "shared")); got != 2 {
		t.Fatalf("FindByID returned %d calls, want 2", got)
	}
	if got := len(mgr.Snapshots("", "fs1")); got != 1 {
		t.Fatalf("fs1 snapshots = %d, want 1", got)
	}
	if got := len(mgr.Snapshots("", "")); got != 2 {
		t.Fatalf("all snapshots = %d, want 2", got)
	}

	mgr.HandleEvent(eventOnNode("CHANNEL_DESTROY", "leg-a1", "shared", "fs1"))
	waitFor(t, time.Second, func() bool { return mgr.Count() == 1 })
	mgr.HandleEvent(eventOnNode("CHANNEL_DESTROY", "leg-a2", "shared", "fs2"))
	waitFor(t, time.Second, func() bool { return mgr.Count() == 0 })
}

func TestManagerReconcileRemovesGhostCall(t *testing.T) {
	ctx := t.Context()
	mgr := NewManager(ctx, testLogger(), ManagerOptions{
		ReconcileGrace: time.Nanosecond,
	})

	mgr.HandleEvent(event("CHANNEL_CREATE", "leg-a", "call-reconcile"))
	waitFor(t, time.Second, func() bool { return mgr.Count() == 1 })
	time.Sleep(2 * time.Millisecond)

	if got := mgr.ReconcileNode("", map[string]struct{}{"leg-a": {}}); got != 0 {
		t.Fatalf("reconciled live call: %d", got)
	}
	if mgr.Count() != 1 {
		t.Fatal("live call was closed")
	}

	if got := mgr.ReconcileNode("", map[string]struct{}{}); got != 1 {
		t.Fatalf("reconciled calls = %d, want 1", got)
	}
	waitFor(t, time.Second, func() bool { return mgr.Count() == 0 })
}

func TestManagerReconcileRespectsGrace(t *testing.T) {
	ctx := t.Context()
	mgr := NewManager(ctx, testLogger())

	mgr.HandleEvent(event("CHANNEL_CREATE", "leg-a", "call-reconcile-grace"))
	waitFor(t, time.Second, func() bool { return mgr.Count() == 1 })

	if got := mgr.ReconcileNode("", map[string]struct{}{}); got != 0 {
		t.Fatalf("reconciled a fresh call: %d", got)
	}
	if mgr.Count() != 1 {
		t.Fatal("fresh call was closed")
	}
}

func TestManagerReconcileNowClosesStaleCallWithoutForceHangup(t *testing.T) {
	ctx := t.Context()
	forced := make(chan CallInfo, 1)
	sink := &recordingSink{}
	mgr := NewManager(ctx, testLogger(), ManagerOptions{
		ReconcileGrace: time.Hour,
		Sink:           sink,
		ForceHangup: func(info CallInfo) {
			for _, leg := range info.Legs {
				if leg.ForceClosed {
					forced <- info
					return
				}
			}
		},
	})
	defer mgr.Close()

	mgr.HandleEvent(event("CHANNEL_CREATE", "leg-a", "call-reconnect"))
	waitFor(t, time.Second, func() bool { return mgr.Count() == 1 })
	call, ok := mgr.Get(CallKey{ID: "call-reconnect"})
	if !ok {
		t.Fatal("call not found")
	}
	if call.CreatedAt().IsZero() {
		t.Fatal("call createdAt is zero")
	}
	waitFor(t, time.Second, func() bool { return call.Snapshot().LegCount == 1 })

	endedAt := time.Now()
	removed := mgr.ReconcileNodeWithOptions("", map[string]struct{}{}, ReconcileOptions{
		Cause:         "NODE_RECONNECT",
		Force:         true,
		CreatedBefore: time.Now().Add(time.Second),
		EndedAt:       endedAt,
	})
	if removed != 1 {
		t.Fatalf("reconciled calls = %d, want 1", removed)
	}
	waitFor(t, time.Second, func() bool { return mgr.Count() == 0 })

	select {
	case info := <-forced:
		t.Fatalf("force hangup should be skipped on node reconnect: %+v", info)
	default:
	}
	waitFor(t, time.Second, func() bool {
		_, closed := sink.stats()
		return closed > 0
	})
	sink.mutex.Lock()
	final := sink.closed[len(sink.closed)-1]
	sink.mutex.Unlock()
	if final.EndReason != "node_reconnect" {
		t.Fatalf("end reason = %q, want node_reconnect", final.EndReason)
	}
	if final.HangupCause != "NODE_RECONNECT" {
		t.Fatalf("hangup cause = %q, want NODE_RECONNECT", final.HangupCause)
	}
	for _, leg := range final.Legs {
		if leg.LegID == "leg-a" && leg.ForceClosed {
			t.Fatalf("stale leg was marked force-closed: %+v", leg)
		}
	}
}

func TestManagerReconcileNowKeepsCallsCreatedAfterCutoff(t *testing.T) {
	ctx := t.Context()
	mgr := NewManager(ctx, testLogger(), ManagerOptions{ReconcileGrace: time.Hour})
	defer mgr.Close()

	mgr.HandleEvent(event("CHANNEL_CREATE", "leg-a", "call-new"))
	waitFor(t, time.Second, func() bool { return mgr.Count() == 1 })
	call, ok := mgr.Get(CallKey{ID: "call-new"})
	if !ok {
		t.Fatal("call not found")
	}

	removed := mgr.ReconcileNodeWithOptions("", map[string]struct{}{}, ReconcileOptions{
		Cause:         "NODE_RECONNECT",
		Force:         true,
		CreatedBefore: call.CreatedAt(),
		EndedAt:       time.Now(),
	})
	if removed != 0 {
		t.Fatalf("reconciled calls = %d, want 0", removed)
	}
	if mgr.Count() != 1 {
		t.Fatal("call created at the cutoff was closed")
	}
}

func TestManagerMaxCallDuration(t *testing.T) {
	ctx := t.Context()
	mgr := NewManager(ctx, testLogger(), ManagerOptions{
		MaxCallDuration: 30 * time.Millisecond,
	})

	mgr.HandleEvent(event("CHANNEL_CREATE", "leg-a", "call-max-lifetime"))
	waitFor(t, 2*time.Second, func() bool { return mgr.Count() == 0 })
}

type recordingSink struct {
	mutex   sync.Mutex
	updates []CallInfo
	closed  []CallInfo
}

func (s *recordingSink) CallUpdated(info CallInfo) {
	s.mutex.Lock()
	s.updates = append(s.updates, info)
	s.mutex.Unlock()
}

func (s *recordingSink) CallClosed(info CallInfo) {
	s.mutex.Lock()
	s.closed = append(s.closed, info)
	s.mutex.Unlock()
}

func (s *recordingSink) stats() (int, int) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return len(s.updates), len(s.closed)
}

func TestManagerEmitsSnapshotsToSink(t *testing.T) {
	ctx := t.Context()
	sink := &recordingSink{}
	mgr := NewManager(ctx, testLogger(), ManagerOptions{Sink: sink})

	mgr.HandleEvent(event("CHANNEL_CREATE", "leg-a", "call-sink"))
	waitFor(t, time.Second, func() bool { return mgr.Count() == 1 })
	mgr.HandleEvent(event("CHANNEL_DESTROY", "leg-a", "call-sink"))
	waitFor(t, time.Second, func() bool { return mgr.Count() == 0 })

	waitFor(t, time.Second, func() bool {
		updates, closed := sink.stats()
		return updates > 0 && closed > 0
	})
	_, closed := sink.stats()
	sink.mutex.Lock()
	final := sink.closed[len(sink.closed)-1]
	sink.mutex.Unlock()
	if final.State != StateEnded.String() || closed != 1 {
		t.Fatalf("unexpected sink close: state=%q count=%d", final.State, closed)
	}
}

func TestManagerDoesNotCreateCallWithoutID(t *testing.T) {
	ctx := t.Context()
	mgr := NewManager(ctx, testLogger())

	e := esl.NewEvent()
	e.Set("Event-Name", "CHANNEL_CREATE")
	mgr.HandleEvent(e)
	if mgr.Count() != 0 {
		t.Fatalf("unexpected call count %d", mgr.Count())
	}
}

func TestManagerCloseWaitsForForceHangup(t *testing.T) {
	started := make(chan struct{})
	finished := make(chan struct{})
	mgr := NewManager(t.Context(), testLogger(), ManagerOptions{
		ForceHangup: func(info CallInfo) {
			close(started)
			time.Sleep(50 * time.Millisecond)
			close(finished)
		},
	})
	mgr.HandleEvent(event("CHANNEL_CREATE", "leg-a", "call-close"))
	waitFor(t, time.Second, func() bool { return mgr.Count() == 1 })

	mgr.Close()
	select {
	case <-started:
	default:
		t.Fatal("force hangup was not called")
	}
	select {
	case <-finished:
	default:
		t.Fatal("Close returned before force hangup finished")
	}
}

func TestCallForceCloseReason(t *testing.T) {
	call := newCall(t.Context(), CallKey{Node: "fs1", ID: "call-force"}, "example.com",
		time.Now(), testLogger(), nil, nil, time.Second, 0)
	call.start()
	call.ForceClose("inbox_full")
	waitFor(t, time.Second, func() bool { return call.Snapshot().State == StateEnded.String() })
	if reason := call.Snapshot().EndReason; reason != "inbox_full" {
		t.Fatalf("end reason = %q", reason)
	}
}

func TestCallUsesBusinessDirectionFromDialplan(t *testing.T) {
	mgr := NewManager(t.Context(), testLogger())
	mgr.HandleEvent(event("CHANNEL_CREATE", "leg-a", "call-direction"))
	answer := event("CHANNEL_ANSWER", "leg-a", "call-direction")
	answer.Set("variable_cc_direction", "outbound")
	mgr.HandleEvent(answer)

	waitFor(t, time.Second, func() bool {
		call, ok := mgr.Get(CallKey{Node: "", ID: "call-direction"})
		return ok && call.Snapshot().Direction == "outbound"
	})
}

func TestCallUsesDirectionFromLateDialplanVariable(t *testing.T) {
	closed := make(chan CallInfo, 1)
	call := newCall(t.Context(), CallKey{Node: "fs1", ID: "call-late-direction"}, testDomain,
		time.Now(), testLogger(), func(_ *Call, info CallInfo) { closed <- info }, nil, time.Second, 0)
	call.start()

	if err := call.Send(eventOnNode("CHANNEL_CREATE", "leg-a", "call-late-direction", "fs1")); err != nil {
		t.Fatal(err)
	}
	hangup := eventOnNode("CHANNEL_HANGUP_COMPLETE", "leg-a", "call-late-direction", "fs1")
	hangup.Set("variable_cc_direction", "outbound")
	if err := call.Send(hangup); err != nil {
		t.Fatal(err)
	}
	if err := call.Send(eventOnNode("CHANNEL_DESTROY", "leg-a", "call-late-direction", "fs1")); err != nil {
		t.Fatal(err)
	}

	select {
	case info := <-closed:
		if info.Direction != "outbound" {
			t.Fatalf("direction = %q, want outbound", info.Direction)
		}
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for close")
	}
}

func TestCallerDeviceBindingKeepsFirstActiveCall(t *testing.T) {
	mgr := NewManager(t.Context(), testLogger())
	first := event("CHANNEL_CREATE", "leg-a", "call-binding-a")
	first.Set("variable_cc_device_number", "2000")
	first.Set("variable_cc_leg_role", "caller")
	mgr.HandleEvent(first)

	second := event("CHANNEL_CREATE", "leg-b", "call-binding-b")
	second.Set("variable_cc_device_number", "2000")
	second.Set("variable_cc_leg_role", "caller")
	mgr.HandleEvent(second)

	binding, ok := mgr.DeviceBinding(testDomain, "2000")
	if !ok || binding.CallKey.ID != "call-binding-a" {
		t.Fatalf("caller binding = %+v, ok=%v", binding, ok)
	}
}

type closeOrderSink struct {
	order chan<- string
	name  string
}

func (s closeOrderSink) CallEvent(CallKey, *esl.Event) {}
func (s closeOrderSink) CallClosed(CallKey) {
	s.order <- s.name + "-base"
}

type closeOrderReasonSink struct {
	closeOrderSink
}

func (s closeOrderReasonSink) CallClosedWithReason(CallKey, string) {
	s.order <- s.name + "-reason"
}

func TestManagerNotifiesReasonSinkBeforeBaseSinks(t *testing.T) {
	ctx := t.Context()
	order := make(chan string, 2)
	mgr := NewManager(ctx, testLogger())
	defer mgr.Close()
	mgr.SetEventSink(closeOrderSink{order: order, name: "flow"})
	mgr.AddEventSink(closeOrderReasonSink{closeOrderSink{order: order, name: "acd"}})

	mgr.HandleEvent(event("CHANNEL_CREATE", "leg-order", "call-order"))
	waitFor(t, time.Second, func() bool { return mgr.Count() == 1 })
	mgr.HandleEvent(event("CHANNEL_DESTROY", "leg-order", "call-order"))

	first := <-order
	second := <-order
	if first != "acd-reason" || second != "flow-base" {
		t.Fatalf("close order = [%s %s], want [acd-reason flow-base]", first, second)
	}
}
