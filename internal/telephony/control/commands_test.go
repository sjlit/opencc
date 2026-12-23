package control

import (
	"errors"
	"slices"
	"testing"
	"time"
)

func TestPlanTransferLegsUsesBridgeTopology(t *testing.T) {
	info := CallInfo{Legs: []LegInfo{
		{LegID: "leg-a", State: string(LegBridged), BridgedToLegID: "leg-b", StartedAt: time.Unix(1, 0)},
		{LegID: "leg-b", State: string(LegBridged), BridgedToLegID: "leg-a", StartedAt: time.Unix(1, 0)},
		{LegID: "leg-c", State: string(LegAnswered), StartedAt: time.Unix(2, 0)},
	}}
	anchor, replace := planBridgeLegs(info, "leg-a")
	if anchor != "leg-b" || replace != "leg-a" {
		t.Fatalf("bridged bridge plan = %q/%q, want leg-b/leg-a", anchor, replace)
	}
	anchor, replace = planBridgeLegs(info, "leg-c")
	if anchor != "leg-c" || replace != "" {
		t.Fatalf("unbridged bridge plan = %q/%q, want leg-c/empty", anchor, replace)
	}
	source, dialplan := deviceBridgeLeg(info, LegInfo{LegID: "leg-a"})
	if source != "leg-a" || dialplan != "leg-b" {
		t.Fatalf("device bridge legs = %q/%q, want leg-a/leg-b", source, dialplan)
	}
	source, dialplan = deviceBridgeLeg(info, LegInfo{LegID: "leg-c"})
	if source != "leg-c" || dialplan != "leg-c" {
		t.Fatalf("unbridged device legs = %q/%q, want leg-c/leg-c", source, dialplan)
	}
}

func TestTransferRequestValidation(t *testing.T) {
	cases := []struct {
		name string
		req  TransferRequest
	}{
		{"missing mode", TransferRequest{Target: "2000", SourceLegID: "leg-a"}},
		{"bad mode", TransferRequest{Target: "2000", TransferMode: "blind", SourceLegID: "leg-a"}},
		{"device invalid target", TransferRequest{Target: "bad target", TransferMode: "device", SourceLegID: "leg-a"}},
		{"device with context", TransferRequest{Target: "2000", TransferMode: "device", Context: "default"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, _, err := validateTransferRequest(tc.req); !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("error = %v, want ErrInvalidArgument", err)
			}
		})
	}
	if _, _, mode, err := validateTransferRequest(TransferRequest{Target: "2000", TransferMode: "dialplan", Context: "default"}); err != nil || mode != "dialplan" {
		t.Fatalf("valid dialplan request rejected: mode=%q err=%v", mode, err)
	}
}

func TestServiceTransferValidationSourceAndMode(t *testing.T) {
	h := newConnectHarness(t)
	h.createSource(t, "call-validation")
	svc := NewService(h.calls, h.nodes, testLogger(), ServiceOptions{
		Domains: NewDomainRouter("ssa.dialme.cn", nil, []string{"fs1"}),
		Connect: h.connect,
	})
	key := CallKey{Node: "fs1", ID: "call-validation"}
	if _, err := svc.Transfer(h.ctx, key, TransferRequest{
		Target:       "2000",
		TransferMode: "dialplan",
	}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("missing source error = %v, want ErrInvalidArgument", err)
	}
	if _, err := svc.TransferDevice(h.ctx, "ssa.dialme.cn", "1001", TransferRequest{
		Target:       "2000",
		TransferMode: "dialplan",
		SourceLegID:  "leg-a",
	}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("device with source error = %v, want ErrInvalidArgument", err)
	}
}

func TestDeviceHoldRequiresBridgeAndTracksPeer(t *testing.T) {
	h := newConnectHarness(t)
	h.createSource(t, "call-hold")
	svc := NewService(h.calls, h.nodes, testLogger(), ServiceOptions{
		Domains: NewDomainRouter("ssa.dialme.cn", nil, []string{"fs1"}),
		Connect: h.connect,
	})

	if _, err := svc.HoldDevice(h.ctx, "ssa.dialme.cn", "1001"); !errors.Is(err, ErrCallNotBridged) {
		t.Fatalf("unbridged hold error = %v, want ErrCallNotBridged", err)
	}

	legB := eventOnNode("CHANNEL_CREATE", "leg-b", "call-hold", "fs1")
	legB.Set("variable_cc_domain", "ssa.dialme.cn")
	legB.Set("variable_cc_device_number", "1002")
	h.calls.HandleEvent(legB)
	bridge := bridgeEvent("leg-a", "call-hold", "leg-a", "leg-b")
	bridge.Node = "fs1"
	bridge.Set("variable_cc_domain", "ssa.dialme.cn")
	h.calls.HandleEvent(bridge)

	if _, err := svc.HoldDevice(h.ctx, "ssa.dialme.cn", "1001"); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(h.apiCommands(), "uuid_hold leg-b") {
		t.Fatalf("commands = %v, want hold on peer leg-b", h.apiCommands())
	}
	call, _ := h.calls.Get(CallKey{Node: "fs1", ID: "call-hold"})
	info := call.Snapshot()
	if legB, _ := info.Leg("leg-b"); !legB.Held {
		t.Fatal("peer leg not marked held")
	}
	if legA, _ := info.Leg("leg-a"); legA.Held {
		t.Fatal("device leg must not be marked held by device hold")
	}
	if snap := h.calls.DeviceSnapshot("ssa.dialme.cn", "1001"); snap.State != string(DeviceHeld) {
		t.Fatalf("device state = %q, want held", snap.State)
	}

	if _, err := svc.UnholdDevice(h.ctx, "ssa.dialme.cn", "1001"); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(h.apiCommands(), "uuid_hold off leg-b") {
		t.Fatalf("commands = %v, want unhold on peer leg-b", h.apiCommands())
	}
	if snap := h.calls.DeviceSnapshot("ssa.dialme.cn", "1001"); snap.State != string(DeviceTalking) {
		t.Fatalf("device state after unhold = %q, want talking", snap.State)
	}
}

func TestCallLegCommandsUseExplicitLeg(t *testing.T) {
	h := newConnectHarness(t)
	h.createSource(t, "call-leg")
	svc := NewService(h.calls, h.nodes, testLogger(), ServiceOptions{
		Domains: NewDomainRouter("ssa.dialme.cn", nil, []string{"fs1"}),
		Connect: h.connect,
	})
	key := CallKey{Node: "fs1", ID: "call-leg"}
	if err := svc.HoldLeg(h.ctx, key, "missing-leg"); !errors.Is(err, ErrLegNotFound) {
		t.Fatalf("missing leg error = %v, want ErrLegNotFound", err)
	}
	if err := svc.MuteLeg(h.ctx, key, "leg-a"); err != nil {
		t.Fatal(err)
	}
	// Repeating the same desired state must not send a duplicate command.
	if err := svc.MuteLeg(h.ctx, key, "leg-a"); err != nil {
		t.Fatal(err)
	}
	call, _ := h.calls.Get(key)
	if leg, _ := call.Snapshot().Leg("leg-a"); !leg.Muted {
		t.Fatal("leg-a not marked muted")
	}
	count := 0
	for _, command := range h.apiCommands() {
		if command == "uuid_audio leg-a start read mute" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("mute command count = %d, want 1 (%v)", count, h.apiCommands())
	}
}

func TestCallTransferBridgeReplacesSourceAndDialplanUsesExactLeg(t *testing.T) {
	t.Run("bridge mode uses bridge peer as anchor and source as replace", func(t *testing.T) {
		h := newConnectHarness(t)
		h.createSource(t, "call-transfer")
		legB := eventOnNode("CHANNEL_CREATE", "leg-b", "call-transfer", "fs1")
		legB.Set("variable_cc_domain", "ssa.dialme.cn")
		legB.Set("variable_cc_device_number", "1002")
		h.calls.HandleEvent(legB)
		bridge := bridgeEvent("leg-a", "call-transfer", "leg-a", "leg-b")
		bridge.Node = "fs1"
		bridge.Set("variable_cc_domain", "ssa.dialme.cn")
		h.calls.HandleEvent(bridge)
		svc := NewService(h.calls, h.nodes, testLogger(), ServiceOptions{
			Domains: NewDomainRouter("ssa.dialme.cn", nil, []string{"fs1"}),
			Connect: h.connect,
		})
		key := CallKey{Node: "fs1", ID: "call-transfer"}
		result, err := svc.Transfer(h.ctx, key, TransferRequest{
			Target:       "1003",
			TransferMode: "device",
			SourceLegID:  "leg-a",
		})
		if err != nil {
			t.Fatal(err)
		}
		if result.AnchorLegID != "leg-b" || result.ReplaceLegID != "leg-a" || result.ConnectID == "" {
			t.Fatalf("transfer result = %+v", result)
		}
		h.connect.mutex.Lock()
		pending := h.connect.pending[result.ConnectID]
		sourceLeg, releaseLeg := "", ""
		if pending != nil {
			sourceLeg, releaseLeg = pending.sourceLeg, pending.releaseLeg
		}
		h.connect.mutex.Unlock()
		if sourceLeg != "leg-b" || releaseLeg != "leg-a" {
			t.Fatalf("connect legs = source=%q release=%q, want leg-b/leg-a", sourceLeg, releaseLeg)
		}
	})

	t.Run("dialplan mode transfers the exact source leg", func(t *testing.T) {
		h := newConnectHarness(t)
		h.createSource(t, "call-dialplan")
		legB := eventOnNode("CHANNEL_CREATE", "leg-b", "call-dialplan", "fs1")
		legB.Set("variable_cc_domain", "ssa.dialme.cn")
		legB.Set("variable_cc_device_number", "1002")
		h.calls.HandleEvent(legB)
		bridge := bridgeEvent("leg-a", "call-dialplan", "leg-a", "leg-b")
		bridge.Node = "fs1"
		bridge.Set("variable_cc_domain", "ssa.dialme.cn")
		h.calls.HandleEvent(bridge)
		svc := NewService(h.calls, h.nodes, testLogger(), ServiceOptions{
			Domains: NewDomainRouter("ssa.dialme.cn", nil, []string{"fs1"}),
			Connect: h.connect,
		})
		key := CallKey{Node: "fs1", ID: "call-dialplan"}
		result, err := svc.Transfer(h.ctx, key, TransferRequest{
			Target:       "2000",
			Context:      "default",
			TransferMode: "dialplan",
			SourceLegID:  "leg-a",
		})
		if err != nil {
			t.Fatal(err)
		}
		if result.TargetLegID != "leg-a" {
			t.Fatalf("target leg = %q, want leg-a", result.TargetLegID)
		}
		if !slices.Contains(h.apiCommands(), "uuid_transfer leg-a 2000 XML default") {
			t.Fatalf("commands = %v, want exact source leg transfer", h.apiCommands())
		}
	})

}
