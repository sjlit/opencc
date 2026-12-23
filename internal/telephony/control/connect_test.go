package control

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/esl/fake"
	"github.com/sjlit/opencc/internal/telephony/edge"
)

type connectHarness struct {
	server  *fake.Server
	nodes   *esl.NodeManager
	calls   *Manager
	connect *ConnectManager
	ctx     context.Context
	cancel  context.CancelFunc

	mutex    sync.Mutex
	apiCmds  []string
	bgapiCmd string
}

func newConnectHarness(t *testing.T) *connectHarness {
	t.Helper()
	server, err := fake.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	h := &connectHarness{server: server}
	server.APIHandler = func(command string) (string, error) {
		h.mutex.Lock()
		h.apiCmds = append(h.apiCmds, command)
		h.mutex.Unlock()
		return "+OK", nil
	}
	server.BGAPIHandler = func(command string) (string, error) {
		h.mutex.Lock()
		h.bgapiCmd = command
		h.mutex.Unlock()
		return "job-connect-1", nil
	}
	h.ctx, h.cancel = context.WithCancel(context.Background())
	client := esl.NewClient(esl.Options{
		Name: "fs1", Addr: server.Addr(), Password: "test",
		EventBuffer: 32, WriterPool: 1, CommandTimeout: time.Second, Logger: testLogger(),
	})
	nodes := esl.NewNodeManager(32, client)
	if err := nodes.Start(h.ctx); err != nil {
		t.Fatal(err)
	}
	h.nodes = nodes
	t.Cleanup(func() {
		h.cancel()
		nodes.Close()
		server.Close()
	})
	h.calls = NewManager(h.ctx, testLogger(), ManagerOptions{DefaultDomain: "ssa.dialme.cn"})
	t.Cleanup(h.calls.Close)
	h.connect = NewConnectManager(h.ctx, h.calls, nodes, NewDomainRouter("ssa.dialme.cn", nil, []string{"fs1"}), testLogger())
	t.Cleanup(h.connect.Close)
	h.calls.SetEventSink(h.connect)
	return h
}

func (h *connectHarness) apiCommands() []string {
	h.mutex.Lock()
	defer h.mutex.Unlock()
	return append([]string(nil), h.apiCmds...)
}

func (h *connectHarness) bgapi() string {
	h.mutex.Lock()
	defer h.mutex.Unlock()
	return h.bgapiCmd
}

func (h *connectHarness) pendingCount() int {
	h.connect.mutex.Lock()
	defer h.connect.mutex.Unlock()
	return len(h.connect.pending)
}

func (h *connectHarness) createSource(t *testing.T, callID string) {
	t.Helper()
	e := eventOnNode("CHANNEL_CREATE", "leg-a", callID, "fs1")
	e.Set("variable_cc_domain", "ssa.dialme.cn")
	e.Set("variable_cc_device_number", "1001")
	e.Set("variable_cc_leg_role", "caller")
	e.Set("variable_cc_primary_leg", "true")
	h.calls.HandleEvent(e)
	waitFor(t, time.Second, func() bool {
		call, ok := h.calls.Get(CallKey{Node: "fs1", ID: callID})
		return ok && call.Snapshot().ActiveLegCount == 1
	})
}

func TestServiceTransferDeviceUsesConnect(t *testing.T) {
	h := newConnectHarness(t)
	h.createSource(t, "call-service-connect")
	svc := NewService(h.calls, h.nodes, testLogger(), ServiceOptions{
		Domains: NewDomainRouter("ssa.dialme.cn", nil, []string{"fs1"}),
		Connect: h.connect,
	})
	result, err := svc.TransferDevice(h.ctx, "ssa.dialme.cn", "1001", TransferRequest{
		Target:       "1002",
		TargetDomain: "ssa.dialme.cn",
		TransferMode: "device",
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.ConnectID == "" {
		t.Fatal("missing connect id")
	}
	if !strings.Contains(h.bgapi(), "user/1002@ssa.dialme.cn") {
		t.Fatalf("unexpected originate command: %s", h.bgapi())
	}
}

func TestConnectUsesEdgeGateway(t *testing.T) {
	h := newConnectHarness(t)
	h.connect.Close()
	h.connect = NewConnectManager(h.ctx, h.calls, h.nodes,
		NewDomainRouter("ssa.dialme.cn", nil, []string{"fs1"}), testLogger(),
		WithConnectEdge(edge.Config{Gateway: "edge"}))
	t.Cleanup(h.connect.Close)
	h.calls.SetEventSink(h.connect)
	h.createSource(t, "call-edge")

	if _, err := h.connect.Connect(h.ctx, ConnectRequest{
		CallKey:            CallKey{Node: "fs1", ID: "call-edge"},
		SourceLegID:        "leg-a",
		TargetDomain:       "ssa.dialme.cn",
		TargetDeviceNumber: "1002",
	}); err != nil {
		t.Fatal(err)
	}
	command := h.bgapi()
	for _, fragment := range []string{
		"sofia/gateway/edge/1002",
		"sip_invite_domain=ssa.dialme.cn",
		"sip_h_X-CC-Domain=ssa.dialme.cn",
		"sip_h_X-CC-Device-Number=1002",
		"sip_h_X-CC-Call-ID=call-edge",
	} {
		if !strings.Contains(command, fragment) {
			t.Fatalf("originate command missing %q:\n%s", fragment, command)
		}
	}
}

func TestConnectOriginateAnswerBridge(t *testing.T) {
	h := newConnectHarness(t)
	h.createSource(t, "call-connect")

	result, err := h.connect.Connect(h.ctx, ConnectRequest{
		CallKey:            CallKey{Node: "fs1", ID: "call-connect"},
		SourceLegID:        "leg-a",
		TargetDomain:       "ssa.dialme.cn",
		TargetDeviceNumber: "1002",
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.ConnectID == "" {
		t.Fatal("missing connect id")
	}
	command := h.bgapi()
	for _, fragment := range []string{
		"cc_call_id=call-connect",
		"cc_domain=ssa.dialme.cn",
		"cc_device_number=1002",
		"cc_connect_id=" + result.ConnectID,
		"user/1002@ssa.dialme.cn",
		"&park()",
	} {
		if !strings.Contains(command, fragment) {
			t.Fatalf("originate command missing %q:\n%s", fragment, command)
		}
	}

	target := eventOnNode("CHANNEL_CREATE", "leg-b", "call-connect", "fs1")
	target.Set("variable_cc_call_id", "call-connect")
	target.Set("variable_cc_domain", "ssa.dialme.cn")
	target.Set("variable_cc_device_number", "1002")
	target.Set("variable_cc_leg_role", "callee")
	target.Set("variable_cc_connect_id", result.ConnectID)
	h.calls.HandleEvent(target)
	answer := eventOnNode("CHANNEL_ANSWER", "leg-b", "call-connect", "fs1")
	answer.Set("variable_cc_call_id", "call-connect")
	answer.Set("variable_cc_domain", "ssa.dialme.cn")
	answer.Set("variable_cc_device_number", "1002")
	answer.Set("variable_cc_leg_role", "callee")
	answer.Set("variable_cc_connect_id", result.ConnectID)
	h.calls.HandleEvent(answer)

	waitFor(t, time.Second, func() bool {
		return slices.Contains(h.apiCommands(), "uuid_bridge leg-a leg-b")
	})

	bridge := bridgeEvent("leg-a", "call-connect", "leg-a", "leg-b")
	bridge.Node = "fs1"
	bridge.Set("variable_cc_domain", "ssa.dialme.cn")
	h.calls.HandleEvent(bridge)
	waitFor(t, time.Second, func() bool { return h.pendingCount() == 0 })

	binding, ok := h.calls.DeviceBinding("ssa.dialme.cn", "1002")
	if !ok || binding.LegID != "leg-b" || binding.CallKey.ID != "call-connect" {
		t.Fatalf("target extension binding = %+v, ok=%v", binding, ok)
	}
}

func TestConnectTimeoutReleasesReservation(t *testing.T) {
	h := newConnectHarness(t)
	h.createSource(t, "call-timeout")

	_, err := h.connect.Connect(h.ctx, ConnectRequest{
		CallKey:            CallKey{Node: "fs1", ID: "call-timeout"},
		SourceLegID:        "leg-a",
		TargetDomain:       "ssa.dialme.cn",
		TargetDeviceNumber: "1003",
		Timeout:            50 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !h.calls.IsDeviceBusy("ssa.dialme.cn", "1003") {
		t.Fatal("target should be reserved")
	}
	waitFor(t, time.Second, func() bool {
		return h.pendingCount() == 0 && !h.calls.IsDeviceBusy("ssa.dialme.cn", "1003")
	})
}

func TestConnectBridgeTimeoutUsesCallSnapshot(t *testing.T) {
	// Bridge confirmation now runs on answerBridgeTimeout (post-answer), not
	// the ring timer; shorten it so this test stays fast.
	oldTimeout := answerBridgeTimeout
	answerBridgeTimeout = 250 * time.Millisecond
	defer func() { answerBridgeTimeout = oldTimeout }()
	h := newConnectHarness(t)
	h.createSource(t, "call-bridge-timeout")
	done := make(chan error, 1)
	result, err := h.connect.Connect(h.ctx, ConnectRequest{
		CallKey:            CallKey{Node: "fs1", ID: "call-bridge-timeout"},
		SourceLegID:        "leg-a",
		TargetDomain:       "ssa.dialme.cn",
		TargetDeviceNumber: "1006",
		Timeout:            200 * time.Millisecond,
		OnComplete:         func(_ ConnectResult, err error) { done <- err },
	})
	if err != nil {
		t.Fatal(err)
	}
	target := eventOnNode("CHANNEL_CREATE", "leg-b", "call-bridge-timeout", "fs1")
	target.Set("variable_cc_call_id", "call-bridge-timeout")
	target.Set("variable_cc_domain", "ssa.dialme.cn")
	target.Set("variable_cc_device_number", "1006")
	target.Set("variable_cc_leg_role", "callee")
	target.Set("variable_cc_connect_id", result.ConnectID)
	h.calls.HandleEvent(target)
	answer := eventOnNode("CHANNEL_ANSWER", "leg-b", "call-bridge-timeout", "fs1")
	answer.Set("variable_cc_call_id", "call-bridge-timeout")
	answer.Set("variable_cc_domain", "ssa.dialme.cn")
	answer.Set("variable_cc_device_number", "1006")
	answer.Set("variable_cc_leg_role", "callee")
	answer.Set("variable_cc_connect_id", result.ConnectID)
	h.calls.HandleEvent(answer)
	waitFor(t, time.Second, func() bool {
		return slices.Contains(h.apiCommands(), "uuid_bridge leg-a leg-b")
	})

	// Remove ConnectManager from the event sinks so the bridge confirmation
	// event cannot reach it, but still update the Call snapshot.
	h.calls.SetEventSink(nil)
	bridge := bridgeEvent("leg-a", "call-bridge-timeout", "leg-a", "leg-b")
	bridge.Node = "fs1"
	bridge.Set("variable_cc_domain", "ssa.dialme.cn")
	h.calls.HandleEvent(bridge)

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("bridge snapshot confirmation failed: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("connect callback was not delivered")
	}
	waitFor(t, time.Second, func() bool { return h.pendingCount() == 0 })
}

func TestConnectRejectsSecondPendingForCall(t *testing.T) {
	h := newConnectHarness(t)
	h.createSource(t, "call-busy")

	request := ConnectRequest{
		CallKey:            CallKey{Node: "fs1", ID: "call-busy"},
		SourceLegID:        "leg-a",
		TargetDomain:       "ssa.dialme.cn",
		TargetDeviceNumber: "1004",
	}
	if _, err := h.connect.Connect(h.ctx, request); err != nil {
		t.Fatal(err)
	}
	request.TargetDeviceNumber = "1005"
	if _, err := h.connect.Connect(h.ctx, request); !errors.Is(err, ErrConnectBusy) {
		t.Fatalf("expected ErrConnectBusy, got %v", err)
	}
	if h.calls.IsDeviceBusy("ssa.dialme.cn", "1005") {
		t.Fatal("rejected connect must not reserve the second target")
	}
}

func TestConnectTimeoutDoesNotTrustExistingCallBridge(t *testing.T) {
	oldTimeout := answerBridgeTimeout
	answerBridgeTimeout = 200 * time.Millisecond
	defer func() { answerBridgeTimeout = oldTimeout }()
	h := newConnectHarness(t)
	createA := eventOnNode("CHANNEL_CREATE", "leg-a", "call-two-leg", "fs1")
	createA.Set("variable_cc_domain", "ssa.dialme.cn")
	createA.Set("variable_cc_device_number", "1000")
	createA.Set("variable_cc_primary_leg", "true")
	h.calls.HandleEvent(createA)
	createB := eventOnNode("CHANNEL_CREATE", "leg-b", "call-two-leg", "fs1")
	createB.Set("variable_cc_domain", "ssa.dialme.cn")
	createB.Set("variable_cc_device_number", "1001")
	h.calls.HandleEvent(createB)
	bridge := bridgeEvent("leg-a", "call-two-leg", "leg-a", "leg-b")
	bridge.Node = "fs1"
	bridge.Set("variable_cc_domain", "ssa.dialme.cn")
	h.calls.HandleEvent(bridge)
	waitFor(t, time.Second, func() bool {
		call, ok := h.calls.Get(CallKey{Node: "fs1", ID: "call-two-leg"})
		return ok && call.Snapshot().State == StateBridged.String()
	})

	done := make(chan error, 1)
	result, err := h.connect.Connect(h.ctx, ConnectRequest{
		CallKey:            CallKey{Node: "fs1", ID: "call-two-leg"},
		SourceLegID:        "leg-a",
		TargetDomain:       "ssa.dialme.cn",
		TargetDeviceNumber: "1006",
		Timeout:            200 * time.Millisecond,
		OnComplete:         func(_ ConnectResult, err error) { done <- err },
	})
	if err != nil {
		t.Fatal(err)
	}
	target := eventOnNode("CHANNEL_CREATE", "leg-c", "call-two-leg", "fs1")
	target.Set("variable_cc_call_id", "call-two-leg")
	target.Set("variable_cc_domain", "ssa.dialme.cn")
	target.Set("variable_cc_device_number", "1006")
	target.Set("variable_cc_connect_id", result.ConnectID)
	h.calls.HandleEvent(target)
	answer := eventOnNode("CHANNEL_ANSWER", "leg-c", "call-two-leg", "fs1")
	answer.Set("variable_cc_call_id", "call-two-leg")
	answer.Set("variable_cc_domain", "ssa.dialme.cn")
	answer.Set("variable_cc_device_number", "1006")
	answer.Set("variable_cc_connect_id", result.ConnectID)
	h.calls.HandleEvent(answer)
	waitFor(t, time.Second, func() bool {
		return slices.Contains(h.apiCommands(), "uuid_bridge leg-a leg-c")
	})

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("existing A/B bridge must not confirm the new target")
		}
	case <-time.After(time.Second):
		t.Fatal("connect timeout callback was not delivered")
	}
}

func TestConnectWaitsForTargetParkBeforeBridge(t *testing.T) {
	h := newConnectHarness(t)
	h.createSource(t, "call-park")

	result, err := h.connect.Connect(h.ctx, ConnectRequest{
		CallKey:            CallKey{Node: "fs1", ID: "call-park"},
		SourceLegID:        "leg-a",
		TargetDomain:       "ssa.dialme.cn",
		TargetDeviceNumber: "1002",
		Timeout:            time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}

	target := eventOnNode("CHANNEL_CREATE", "leg-b", "call-park", "fs1")
	target.Set("variable_cc_call_id", "call-park")
	target.Set("variable_cc_domain", "ssa.dialme.cn")
	target.Set("variable_cc_device_number", "1002")
	target.Set("variable_cc_leg_role", "callee")
	target.Set("variable_cc_connect_id", result.ConnectID)
	h.calls.HandleEvent(target)

	answer := eventOnNode("CHANNEL_ANSWER", "leg-b", "call-park", "fs1")
	answer.Set("variable_cc_call_id", "call-park")
	answer.Set("variable_cc_domain", "ssa.dialme.cn")
	answer.Set("variable_cc_device_number", "1002")
	answer.Set("variable_cc_leg_role", "callee")
	answer.Set("variable_cc_connect_id", result.ConnectID)
	h.calls.HandleEvent(answer)

	// The fallback timer is 100ms; before the target parks the bridge must not
	// have been submitted.
	time.Sleep(30 * time.Millisecond)
	if slices.Contains(h.apiCommands(), "uuid_bridge leg-a leg-b") {
		t.Fatal("uuid_bridge was submitted before target parked")
	}

	park := eventOnNode("CHANNEL_PARK", "leg-b", "call-park", "fs1")
	park.Set("variable_cc_call_id", "call-park")
	park.Set("variable_cc_domain", "ssa.dialme.cn")
	park.Set("variable_cc_connect_id", result.ConnectID)
	h.calls.HandleEvent(park)

	waitFor(t, time.Second, func() bool {
		return slices.Contains(h.apiCommands(), "uuid_bridge leg-a leg-b")
	})
}

func targetLegEvent(name, leg, callID, target, connectID string) *esl.Event {
	e := eventOnNode(name, leg, callID, "fs1")
	e.Set("variable_cc_call_id", callID)
	e.Set("variable_cc_domain", "ssa.dialme.cn")
	e.Set("variable_cc_device_number", target)
	e.Set("variable_cc_leg_role", "callee")
	e.Set("variable_cc_connect_id", connectID)
	return e
}

func TestPrepareBridgeFailureStillBridges(t *testing.T) {
	h := newConnectHarness(t)
	h.createSource(t, "call-prepare")
	done := make(chan error, 1)
	result, err := h.connect.Connect(h.ctx, ConnectRequest{
		CallKey:            CallKey{Node: "fs1", ID: "call-prepare"},
		SourceLegID:        "leg-a",
		TargetDomain:       "ssa.dialme.cn",
		TargetDeviceNumber: "1004",
		Timeout:            2 * time.Second,
		PrepareBridge: func(context.Context, ConnectResult) error {
			return errors.New("stop queue media failed")
		},
		OnComplete: func(_ ConnectResult, err error) { done <- err },
	})
	if err != nil {
		t.Fatal(err)
	}
	h.calls.HandleEvent(targetLegEvent("CHANNEL_CREATE", "leg-b", "call-prepare", "1004", result.ConnectID))
	h.calls.HandleEvent(targetLegEvent("CHANNEL_ANSWER", "leg-b", "call-prepare", "1004", result.ConnectID))
	h.calls.HandleEvent(targetLegEvent("CHANNEL_PARK", "leg-b", "call-prepare", "1004", result.ConnectID))

	waitFor(t, time.Second, func() bool {
		return slices.Contains(h.apiCommands(), "uuid_bridge leg-a leg-b")
	})
	bridge := bridgeEvent("leg-a", "call-prepare", "leg-a", "leg-b")
	bridge.Node = "fs1"
	bridge.Set("variable_cc_domain", "ssa.dialme.cn")
	h.calls.HandleEvent(bridge)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("prepare failure must not fail the connect: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("connect callback was not delivered")
	}
}

func TestAnswerNearRingDeadlineIsNotTornDown(t *testing.T) {
	h := newConnectHarness(t)
	h.createSource(t, "call-late-answer")
	done := make(chan error, 1)
	result, err := h.connect.Connect(h.ctx, ConnectRequest{
		CallKey:            CallKey{Node: "fs1", ID: "call-late-answer"},
		SourceLegID:        "leg-a",
		TargetDomain:       "ssa.dialme.cn",
		TargetDeviceNumber: "1005",
		Timeout:            300 * time.Millisecond,
		OnComplete:         func(_ ConnectResult, err error) { done <- err },
	})
	if err != nil {
		t.Fatal(err)
	}
	h.calls.HandleEvent(targetLegEvent("CHANNEL_CREATE", "leg-b", "call-late-answer", "1005", result.ConnectID))
	time.Sleep(200 * time.Millisecond)
	h.calls.HandleEvent(targetLegEvent("CHANNEL_ANSWER", "leg-b", "call-late-answer", "1005", result.ConnectID))
	h.calls.HandleEvent(targetLegEvent("CHANNEL_PARK", "leg-b", "call-late-answer", "1005", result.ConnectID))
	waitFor(t, time.Second, func() bool {
		return slices.Contains(h.apiCommands(), "uuid_bridge leg-a leg-b")
	})
	// Let the original 300ms ring deadline pass: the answered leg must survive.
	time.Sleep(250 * time.Millisecond)
	if got := h.pendingCount(); got != 1 {
		t.Fatalf("pending after ring deadline = %d, want 1 (answered leg torn down)", got)
	}
	select {
	case err := <-done:
		t.Fatalf("connect completed early with %v, want bridge confirmation first", err)
	default:
	}
	bridge := bridgeEvent("leg-a", "call-late-answer", "leg-a", "leg-b")
	bridge.Node = "fs1"
	bridge.Set("variable_cc_domain", "ssa.dialme.cn")
	h.calls.HandleEvent(bridge)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("late answer connect failed: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("connect callback was not delivered")
	}
}

// TestHandleTimeoutAfterAnswerWaitsForBridgeConfirmation covers the race where
// the ring-timer callback was already running (blocked on m.mutex) when the
// ANSWER handler stopped its timer: Timer.Stop reports false, so handleTimeout
// still runs after answered=true. It must defer to the bridge-confirmation
// deadline instead of tearing the answered leg down immediately.
func TestHandleTimeoutAfterAnswerWaitsForBridgeConfirmation(t *testing.T) {
	oldTimeout := answerBridgeTimeout
	answerBridgeTimeout = 5 * time.Second
	defer func() { answerBridgeTimeout = oldTimeout }()

	h := newConnectHarness(t)
	h.createSource(t, "call-handle-timeout-race")
	done := make(chan error, 1)
	result, err := h.connect.Connect(h.ctx, ConnectRequest{
		CallKey:            CallKey{Node: "fs1", ID: "call-handle-timeout-race"},
		SourceLegID:        "leg-a",
		TargetDomain:       "ssa.dialme.cn",
		TargetDeviceNumber: "1006",
		Timeout:            2 * time.Second,
		OnComplete:         func(_ ConnectResult, err error) { done <- err },
	})
	if err != nil {
		t.Fatal(err)
	}
	h.calls.HandleEvent(targetLegEvent("CHANNEL_CREATE", "leg-b", "call-handle-timeout-race", "1006", result.ConnectID))
	h.calls.HandleEvent(targetLegEvent("CHANNEL_ANSWER", "leg-b", "call-handle-timeout-race", "1006", result.ConnectID))

	// The already-fired ring timer callback now runs.
	h.connect.handleTimeout(result.ConnectID)

	select {
	case err := <-done:
		t.Fatalf("connect completed immediately after answer with %v, want bridge confirmation first", err)
	case <-time.After(300 * time.Millisecond):
	}
	if got := h.pendingCount(); got != 1 {
		t.Fatalf("pending after raced ring timeout = %d, want 1 (answered leg torn down)", got)
	}

	h.calls.HandleEvent(targetLegEvent("CHANNEL_PARK", "leg-b", "call-handle-timeout-race", "1006", result.ConnectID))
	waitFor(t, time.Second, func() bool {
		return slices.Contains(h.apiCommands(), "uuid_bridge leg-a leg-b")
	})
	bridge := bridgeEvent("leg-a", "call-handle-timeout-race", "leg-a", "leg-b")
	bridge.Node = "fs1"
	bridge.Set("variable_cc_domain", "ssa.dialme.cn")
	h.calls.HandleEvent(bridge)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("raced answer connect failed: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("connect callback was not delivered")
	}
}

func TestOriginateTimeoutRoundsUp(t *testing.T) {
	for _, tc := range []struct {
		timeout time.Duration
		want    string
	}{
		{timeout: 1200 * time.Millisecond, want: "originate_timeout=2"},
		{timeout: 400 * time.Millisecond, want: "originate_timeout=1"},
	} {
		h := newConnectHarness(t)
		h.createSource(t, "call-timeout-var")
		if _, err := h.connect.Connect(h.ctx, ConnectRequest{
			CallKey:            CallKey{Node: "fs1", ID: "call-timeout-var"},
			SourceLegID:        "leg-a",
			TargetDomain:       "ssa.dialme.cn",
			TargetDeviceNumber: "1007",
			Timeout:            tc.timeout,
		}); err != nil {
			t.Fatal(err)
		}
		if cmd := h.bgapi(); !strings.Contains(cmd, tc.want) {
			t.Fatalf("timeout %s: originate command missing %q:\n%s", tc.timeout, tc.want, cmd)
		}
	}
}

func TestAnswerBeforeBGAPIReturnArmsAnswerTimer(t *testing.T) {
	h := newConnectHarness(t)
	releaseBGAPI := make(chan struct{})
	h.server.BGAPIHandler = func(command string) (string, error) {
		h.mutex.Lock()
		h.bgapiCmd = command
		h.mutex.Unlock()
		<-releaseBGAPI
		return "job-delayed", nil
	}
	h.createSource(t, "call-fast-answer")
	done := make(chan error, 1)
	type connectOutcome struct {
		result ConnectResult
		err    error
	}
	outcome := make(chan connectOutcome, 1)
	go func() {
		result, err := h.connect.Connect(h.ctx, ConnectRequest{
			CallKey:            CallKey{Node: "fs1", ID: "call-fast-answer"},
			SourceLegID:        "leg-a",
			TargetDomain:       "ssa.dialme.cn",
			TargetDeviceNumber: "1008",
			Timeout:            5 * time.Second,
			OnComplete:         func(_ ConnectResult, err error) { done <- err },
		})
		outcome <- connectOutcome{result: result, err: err}
	}()
	waitFor(t, time.Second, func() bool { return h.pendingCount() == 1 })
	h.connect.mutex.Lock()
	var pending *pendingConnect
	for _, p := range h.connect.pending {
		pending = p
	}
	connectID := pending.result.ConnectID
	h.connect.mutex.Unlock()

	// Answer arrives while Connect is still blocked in BGAPI.
	h.calls.HandleEvent(targetLegEvent("CHANNEL_CREATE", "leg-b", "call-fast-answer", "1008", connectID))
	h.calls.HandleEvent(targetLegEvent("CHANNEL_ANSWER", "leg-b", "call-fast-answer", "1008", connectID))
	close(releaseBGAPI)
	out := <-outcome
	if out.err != nil {
		t.Fatal(out.err)
	}
	h.connect.mutex.Lock()
	ringTimer := pending.timer
	answerTimer := pending.answerTimer
	h.connect.mutex.Unlock()
	if ringTimer != nil {
		t.Fatal("ring timer armed after answer, want answer timer only")
	}
	if answerTimer == nil {
		t.Fatal("answer timer not armed")
	}
	h.calls.HandleEvent(targetLegEvent("CHANNEL_PARK", "leg-b", "call-fast-answer", "1008", connectID))
	waitFor(t, time.Second, func() bool {
		return slices.Contains(h.apiCommands(), "uuid_bridge leg-a leg-b")
	})
	bridge := bridgeEvent("leg-a", "call-fast-answer", "leg-a", "leg-b")
	bridge.Node = "fs1"
	bridge.Set("variable_cc_domain", "ssa.dialme.cn")
	h.calls.HandleEvent(bridge)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("fast-answer connect failed: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("connect callback was not delivered")
	}
}
