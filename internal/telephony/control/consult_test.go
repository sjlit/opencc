package control

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/esl"
)

func TestConsultStartAndComplete(t *testing.T) {
	h := newConnectHarness(t)
	consult := NewConsultManager(h.calls, h.nodes, h.connect, testLogger())
	t.Cleanup(consult.Close)
	h.calls.AddEventSink(consult)

	const callID = "call-consult"
	key := CallKey{Node: "fs1", ID: callID}
	create := func(name, leg, role string) *esl.Event {
		e := eventOnNode(name, leg, callID, "fs1")
		e.Set("variable_cc_domain", "test.local")
		e.Set("variable_domain_name", "test.local")
		e.Set("variable_cc_leg_role", role)
		return e
	}
	customer := create("CHANNEL_CREATE", "leg-cust", "caller")
	customer.Set("Caller-Caller-ID-Number", "1000")
	h.calls.HandleEvent(customer)
	agent := create("CHANNEL_CREATE", "leg-a", "agent")
	agent.Set("variable_cc_device_number", "1001")
	agent.Set("Caller-Caller-ID-Number", "1001")
	h.calls.HandleEvent(agent)
	h.calls.HandleEvent(create("CHANNEL_ANSWER", "leg-cust", "caller"))
	h.calls.HandleEvent(create("CHANNEL_ANSWER", "leg-a", "agent"))
	waitFor(t, time.Second, func() bool {
		call, ok := h.calls.Get(key)
		return ok && call.Snapshot().ActiveLegCount == 2
	})
	initialBridge := bridgeEvent("leg-a", callID, "leg-a", "leg-cust")
	initialBridge.Node = "fs1"
	initialBridge.Set("variable_cc_domain", "test.local")
	h.calls.HandleEvent(initialBridge)
	waitFor(t, time.Second, func() bool {
		call, ok := h.calls.Get(key)
		if !ok {
			return false
		}
		peer, ok := call.Snapshot().BridgePeer("leg-a")
		return ok && peer.LegID == "leg-cust"
	})

	view, err := consult.Start(context.Background(), ConsultStartRequest{
		CallKey: key, Domain: "test.local", DeviceNumber: "1001",
		AgentLegID: "leg-a", CustomerLegID: "leg-cust", Target: "1002", Timeout: time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	if view.ConnectID == "" || view.State != ConsultRinging {
		t.Fatalf("start view = %+v", view)
	}
	if !slices.ContainsFunc(h.apiCommands(), func(c string) bool {
		return c == "uuid_setvar leg-cust cc_consult_hold true"
	}) {
		t.Fatalf("consult hold variable not set before originate: %q", h.apiCommands())
	}
	if !strings.Contains(h.bgapi(), "user/1002@test.local") {
		t.Fatalf("originate command = %q", h.bgapi())
	}

	target := create("CHANNEL_CREATE", "leg-t", "callee")
	target.Set("variable_cc_device_number", "1002")
	target.Set("variable_cc_connect_id", view.ConnectID)
	h.calls.HandleEvent(target)
	answer := create("CHANNEL_ANSWER", "leg-t", "callee")
	answer.Set("variable_cc_device_number", "1002")
	answer.Set("variable_cc_connect_id", view.ConnectID)
	h.calls.HandleEvent(answer)
	waitFor(t, 2*time.Second, func() bool {
		return slices.Contains(h.apiCommands(), "uuid_bridge leg-a leg-t")
	})
	consultBridge := bridgeEvent("leg-a", callID, "leg-a", "leg-t")
	consultBridge.Node = "fs1"
	consultBridge.Set("variable_cc_domain", "test.local")
	h.calls.HandleEvent(consultBridge)
	waitFor(t, time.Second, func() bool {
		current, ok := consult.Get(key)
		return ok && current.State == ConsultTalking && current.TargetLegID == "leg-t"
	})

	if _, err := consult.Complete(context.Background(), key); err != nil {
		t.Fatal(err)
	}
	waitFor(t, time.Second, func() bool {
		return slices.Contains(h.apiCommands(), "uuid_bridge leg-cust leg-t")
	})
	completeBridge := bridgeEvent("leg-cust", callID, "leg-cust", "leg-t")
	completeBridge.Node = "fs1"
	completeBridge.Set("variable_cc_domain", "test.local")
	h.calls.HandleEvent(completeBridge)
	waitFor(t, 2*time.Second, func() bool {
		_, ok := consult.Get(key)
		return !ok && slices.Contains(h.apiCommands(), "uuid_setvar leg-cust cc_consult_hold")
	})
}

func TestConnectPureBridgeSkipsOriginate(t *testing.T) {
	h := newConnectHarness(t)
	h.createSource(t, "call-pure")
	// Add a second existing active leg.
	second := eventOnNode("CHANNEL_CREATE", "leg-b", "call-pure", "fs1")
	second.Set("variable_cc_call_id", "call-pure")
	second.Set("variable_cc_domain", "test.local")
	second.Set("variable_cc_leg_role", "agent")
	second.Set("variable_cc_device_number", "1002")
	h.calls.HandleEvent(second)
	waitFor(t, time.Second, func() bool {
		call, ok := h.calls.Get(CallKey{Node: "fs1", ID: "call-pure"})
		return ok && call.Snapshot().ActiveLegCount == 2
	})
	result, err := h.connect.Connect(context.Background(), ConnectRequest{
		CallKey:     CallKey{Node: "fs1", ID: "call-pure"},
		SourceLegID: "leg-a",
		TargetLegID: "leg-b",
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.TargetLegID != "leg-b" {
		t.Fatalf("result = %+v", result)
	}
	if strings.TrimSpace(h.bgapi()) != "" {
		t.Fatalf("pure bridge originated a call: %q", h.bgapi())
	}
	waitFor(t, time.Second, func() bool {
		return slices.Contains(h.apiCommands(), "uuid_bridge leg-a leg-b")
	})
}

func TestConsultCancelWhileRingingCleansUpSession(t *testing.T) {
	h := newConnectHarness(t)
	consult := NewConsultManager(h.calls, h.nodes, h.connect, testLogger())
	t.Cleanup(consult.Close)
	h.calls.AddEventSink(consult)

	const callID = "call-consult-cancel"
	key := CallKey{Node: "fs1", ID: callID}
	create := func(name, leg, role string) *esl.Event {
		e := eventOnNode(name, leg, callID, "fs1")
		e.Set("variable_cc_domain", "test.local")
		e.Set("variable_domain_name", "test.local")
		e.Set("variable_cc_leg_role", role)
		return e
	}
	customer := create("CHANNEL_CREATE", "leg-cust", "caller")
	h.calls.HandleEvent(customer)
	agent := create("CHANNEL_CREATE", "leg-a", "agent")
	agent.Set("variable_cc_device_number", "1001")
	h.calls.HandleEvent(agent)
	h.calls.HandleEvent(create("CHANNEL_ANSWER", "leg-cust", "caller"))
	h.calls.HandleEvent(create("CHANNEL_ANSWER", "leg-a", "agent"))
	waitFor(t, time.Second, func() bool {
		call, ok := h.calls.Get(key)
		return ok && call.Snapshot().ActiveLegCount == 2
	})
	initialBridge := bridgeEvent("leg-a", callID, "leg-a", "leg-cust")
	initialBridge.Node = "fs1"
	initialBridge.Set("variable_cc_domain", "test.local")
	h.calls.HandleEvent(initialBridge)
	waitFor(t, time.Second, func() bool {
		call, ok := h.calls.Get(key)
		if !ok {
			return false
		}
		peer, ok := call.Snapshot().BridgePeer("leg-a")
		return ok && peer.LegID == "leg-cust"
	})

	if _, err := consult.Start(context.Background(), ConsultStartRequest{
		CallKey: key, Domain: "test.local", DeviceNumber: "1001",
		AgentLegID: "leg-a", CustomerLegID: "leg-cust", Target: "1002", Timeout: time.Second,
	}); err != nil {
		t.Fatal(err)
	}
	canceled, err := consult.Cancel(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	if canceled.State != ConsultCanceling {
		t.Fatalf("cancel view = %+v", canceled)
	}
	waitFor(t, 2*time.Second, func() bool {
		_, ok := consult.Get(key)
		return !ok && slices.Contains(h.apiCommands(), "uuid_setvar leg-cust cc_consult_hold")
	})
}
