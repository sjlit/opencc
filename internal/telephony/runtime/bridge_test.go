package runtime

import (
	"testing"

	"github.com/sjlit/opencc/internal/esl"
)

func runtimeBridgeEvent(legID, callID, aLeg, bLeg string) *esl.Event {
	e := eventOnNode("CHANNEL_BRIDGE", legID, callID, "fs1")
	e.Set("Bridge-A-Unique-ID", aLeg)
	e.Set("Bridge-B-Unique-ID", bLeg)
	return e
}

func TestRuntimeBridgeTopologyTracksPairs(t *testing.T) {
	mgr := NewManager(t.Context(), testLogger(), ManagerOptions{DefaultDomain: "example.com"})
	defer mgr.Close()
	for _, leg := range []string{"leg-a", "leg-b", "leg-c"} {
		mgr.HandleEvent(eventOnNode("CHANNEL_CREATE", leg, "call-1", "fs1"))
	}
	mgr.HandleEvent(runtimeBridgeEvent("leg-a", "call-1", "leg-a", "leg-b"))
	call, ok := mgr.Get(CallKey{Node: "fs1", ID: "call-1"})
	if !ok {
		t.Fatal("call not found")
	}
	checkPair := func(a, b string) {
		t.Helper()
		info := call.Snapshot()
		legA, okA := info.Leg(a)
		legB, okB := info.Leg(b)
		if !okA || !okB || legA.BridgedToLegID != b || legB.BridgedToLegID != a {
			t.Fatalf("pair %s/%s not committed: %+v", a, b, info.Legs)
		}
	}
	checkPair("leg-a", "leg-b")

	// Re-bridge to a different peer must replace the old pair.
	mgr.HandleEvent(runtimeBridgeEvent("leg-a", "call-1", "leg-a", "leg-c"))
	info := call.Snapshot()
	if legA, _ := info.Leg("leg-a"); legA.BridgedToLegID != "leg-c" {
		t.Fatalf("leg-a peer = %q, want leg-c", legA.BridgedToLegID)
	}
	if legC, _ := info.Leg("leg-c"); legC.BridgedToLegID != "leg-a" {
		t.Fatalf("leg-c peer = %q, want leg-a", legC.BridgedToLegID)
	}
	if legB, _ := info.Leg("leg-b"); legB.BridgedToLegID != "" {
		t.Fatalf("leg-b stale peer = %q", legB.BridgedToLegID)
	}

	// A delayed unbridge for the old pair must not clear the current pair.
	stale := eventOnNode("CHANNEL_UNBRIDGE", "leg-a", "call-1", "fs1")
	stale.Set("Bridge-A-Unique-ID", "leg-a")
	stale.Set("Bridge-B-Unique-ID", "leg-b")
	mgr.HandleEvent(stale)
	checkPair("leg-a", "leg-c")

	// Current unbridge clears both directions.
	unbridge := eventOnNode("CHANNEL_UNBRIDGE", "leg-a", "call-1", "fs1")
	unbridge.Set("Bridge-A-Unique-ID", "leg-a")
	unbridge.Set("Bridge-B-Unique-ID", "leg-c")
	mgr.HandleEvent(unbridge)
	info = call.Snapshot()
	if legA, _ := info.Leg("leg-a"); legA.BridgedToLegID != "" {
		t.Fatalf("leg-a peer survived unbridge: %q", legA.BridgedToLegID)
	}
	if legC, _ := info.Leg("leg-c"); legC.BridgedToLegID != "" {
		t.Fatalf("leg-c peer survived unbridge: %q", legC.BridgedToLegID)
	}
}

func TestRuntimeBridgeEventWithoutPeerDoesNotGuess(t *testing.T) {
	mgr := NewManager(t.Context(), testLogger(), ManagerOptions{DefaultDomain: "example.com"})
	defer mgr.Close()
	mgr.HandleEvent(eventOnNode("CHANNEL_CREATE", "leg-a", "call-1", "fs1"))
	bridge := eventOnNode("CHANNEL_BRIDGE", "leg-a", "call-1", "fs1")
	bridge.Set("Bridge-A-Unique-ID", "leg-a")
	mgr.HandleEvent(bridge)
	call, _ := mgr.Get(CallKey{Node: "fs1", ID: "call-1"})
	if legA, _ := call.Snapshot().Leg("leg-a"); legA.BridgedToLegID != "" {
		t.Fatalf("bridge without peer established pairing: %+v", legA)
	}
}

func TestRuntimeHeldMutedAndLegEndCleanup(t *testing.T) {
	mgr := NewManager(t.Context(), testLogger(), ManagerOptions{DefaultDomain: "example.com"})
	defer mgr.Close()
	for _, leg := range []string{"leg-a", "leg-b"} {
		mgr.HandleEvent(eventOnNode("CHANNEL_CREATE", leg, "call-1", "fs1"))
	}
	mgr.HandleEvent(runtimeBridgeEvent("leg-a", "call-1", "leg-a", "leg-b"))
	call, _ := mgr.Get(CallKey{Node: "fs1", ID: "call-1"})
	if err := call.SetHeld("leg-a", true); err != nil {
		t.Fatal(err)
	}
	if err := call.SetMuted("leg-a", true); err != nil {
		t.Fatal(err)
	}
	info := call.Snapshot()
	if legA, _ := info.Leg("leg-a"); !legA.Held || !legA.Muted {
		t.Fatal("held/muted state not visible")
	}
	unbridge := eventOnNode("CHANNEL_UNBRIDGE", "leg-a", "call-1", "fs1")
	unbridge.Set("Bridge-A-Unique-ID", "leg-a")
	unbridge.Set("Bridge-B-Unique-ID", "leg-b")
	mgr.HandleEvent(unbridge)
	info = call.Snapshot()
	if legA, _ := info.Leg("leg-a"); !legA.Held || legA.BridgedToLegID != "" {
		t.Fatalf("unbridge changed leg state unexpectedly: %+v", legA)
	}
	if legB, _ := info.Leg("leg-b"); legB.BridgedToLegID != "" {
		t.Fatalf("unbridge left peer link: %+v", legB)
	}

	// Ending one leg clears its flags.
	destroy := eventOnNode("CHANNEL_DESTROY", "leg-a", "call-1", "fs1")
	mgr.HandleEvent(destroy)
	info = call.Snapshot()
	if legA, _ := info.Leg("leg-a"); legA.Held || legA.Muted || legA.BridgedToLegID != "" {
		t.Fatalf("ended leg kept state: %+v", legA)
	}
	if legB, _ := info.Leg("leg-b"); legB.BridgedToLegID != "" {
		t.Fatalf("peer kept bridge state: %+v", legB)
	}
}

func TestRuntimeDeviceSnapshotUsesOwnOrPeerHeld(t *testing.T) {
	mgr := NewManager(t.Context(), testLogger(), ManagerOptions{DefaultDomain: "example.com"})
	defer mgr.Close()
	createA := eventOnNode("CHANNEL_CREATE", "leg-a", "call-1", "fs1")
	createA.Set("variable_cc_device_number", "1001")
	createA.Set("variable_cc_leg_role", "agent")
	mgr.HandleEvent(createA)
	mgr.HandleEvent(eventOnNode("CHANNEL_CREATE", "leg-b", "call-1", "fs1"))
	mgr.HandleEvent(eventOnNode("CHANNEL_CREATE", "leg-c", "call-1", "fs1"))
	mgr.HandleEvent(runtimeBridgeEvent("leg-a", "call-1", "leg-a", "leg-b"))

	call, _ := mgr.Get(CallKey{Node: "fs1", ID: "call-1"})
	if snap := mgr.DeviceSnapshot("example.com", "1001"); snap.State != string(DeviceTalking) || snap.Call == nil || snap.Call.LegID != "leg-a" {
		t.Fatalf("baseline device = %+v", snap)
	}
	// Peer held marks the device held.
	if err := call.SetHeld("leg-b", true); err != nil {
		t.Fatal(err)
	}
	if snap := mgr.DeviceSnapshot("example.com", "1001"); snap.State != string(DeviceHeld) {
		t.Fatalf("peer held device state = %q", snap.State)
	}
	// Own leg held also marks the device held.
	if err := call.SetHeld("leg-b", false); err != nil {
		t.Fatal(err)
	}
	if err := call.SetHeld("leg-a", true); err != nil {
		t.Fatal(err)
	}
	if snap := mgr.DeviceSnapshot("example.com", "1001"); snap.State != string(DeviceHeld) {
		t.Fatalf("own held device state = %q", snap.State)
	}
	// An unrelated leg held must not mark the device held.
	if err := call.SetHeld("leg-a", false); err != nil {
		t.Fatal(err)
	}
	if err := call.SetHeld("leg-c", true); err != nil {
		t.Fatal(err)
	}
	if snap := mgr.DeviceSnapshot("example.com", "1001"); snap.State != string(DeviceTalking) {
		t.Fatalf("unrelated held device state = %q", snap.State)
	}
}

func TestRuntimeDeviceActiveLegIsDeterministic(t *testing.T) {
	mgr := NewManager(t.Context(), testLogger(), ManagerOptions{DefaultDomain: "example.com"})
	defer mgr.Close()
	e1 := eventOnNode("CHANNEL_CREATE", "leg-z", "call-1", "fs1")
	e1.Set("variable_cc_device_number", "1001")
	e1.Set("Event-Date-Timestamp", "1700000000000000")
	mgr.HandleEvent(e1)
	e2 := eventOnNode("CHANNEL_CREATE", "leg-a", "call-1", "fs1")
	e2.Set("variable_cc_device_number", "1001")
	e2.Set("Event-Date-Timestamp", "1700000001000000")
	mgr.HandleEvent(e2)
	if snap := mgr.DeviceSnapshot("example.com", "1001"); snap.Call == nil || snap.Call.LegID != "leg-z" {
		t.Fatalf("first active leg = %+v, want leg-z", snap.Call)
	}
	// Ending the earliest leg moves to the remaining bound leg even though
	// binding anchor metadata may still point at the ended leg.
	mgr.HandleEvent(eventOnNode("CHANNEL_DESTROY", "leg-z", "call-1", "fs1"))
	if snap := mgr.DeviceSnapshot("example.com", "1001"); snap.Call == nil || snap.Call.LegID != "leg-a" {
		t.Fatalf("fallback active leg = %+v, want leg-a", snap.Call)
	}
}
