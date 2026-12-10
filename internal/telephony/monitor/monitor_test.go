package monitor

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/esl/fake"
)

type monitorHarness struct {
	server   *fake.Server
	nodes    *esl.NodeManager
	calls    *Manager
	monitors *MonitorManager
	ctx      context.Context
	cancel   context.CancelFunc

	mutex    sync.Mutex
	apiCmds  []string
	bgapiCmd string
}

func newMonitorHarness(t *testing.T) *monitorHarness {
	t.Helper()
	server, err := fake.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	h := &monitorHarness{server: server}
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
		return "job-monitor-1", nil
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
	h.monitors = NewMonitorManager(h.calls, nodes,
		NewDomainRouter("ssa.dialme.cn", nil, []string{"fs1"}), testLogger())
	h.calls.SetEventSink(h.monitors)
	return h
}

func (h *monitorHarness) bgapi() string {
	h.mutex.Lock()
	defer h.mutex.Unlock()
	return h.bgapiCmd
}

func (h *monitorHarness) apiCommands() []string {
	h.mutex.Lock()
	defer h.mutex.Unlock()
	return append([]string(nil), h.apiCmds...)
}

func (h *monitorHarness) createBridgedCall(t *testing.T, callID, agent string) {
	t.Helper()
	callerLeg := "leg-" + callID + "-caller"
	agentLeg := "leg-" + callID + "-agent"

	a := eventOnNode("CHANNEL_CREATE", callerLeg, callID, "fs1")
	a.Set("variable_cc_call_id", callID)
	a.Set("variable_cc_domain", "ssa.dialme.cn")
	a.Set("variable_cc_device_number", "2000")
	a.Set("variable_cc_leg_role", "caller")
	a.Set("variable_cc_primary", "true")
	a.Set("Call-Direction", "inbound")
	a.Set("Caller-Caller-ID-Number", "2000")
	a.Set("Caller-Destination-Number", "queue")
	h.calls.HandleEvent(a)

	b := eventOnNode("CHANNEL_CREATE", agentLeg, callID, "fs1")
	b.Set("variable_cc_call_id", callID)
	b.Set("variable_cc_domain", "ssa.dialme.cn")
	b.Set("variable_cc_device_number", agent)
	b.Set("variable_cc_leg_role", "agent")
	b.Set("Call-Direction", "outbound")
	b.Set("Caller-Caller-ID-Number", "2000")
	b.Set("Caller-Destination-Number", agent)
	h.calls.HandleEvent(b)

	answer := eventOnNode("CHANNEL_ANSWER", agentLeg, callID, "fs1")
	answer.Set("variable_cc_call_id", callID)
	answer.Set("variable_cc_domain", "ssa.dialme.cn")
	answer.Set("variable_cc_device_number", agent)
	answer.Set("variable_cc_leg_role", "agent")
	h.calls.HandleEvent(answer)

	bridge := bridgeEvent(callerLeg, callID, callerLeg, agentLeg)
	bridge.Node = "fs1"
	bridge.Set("variable_cc_call_id", callID)
	bridge.Set("variable_cc_domain", "ssa.dialme.cn")
	h.calls.HandleEvent(bridge)

	waitFor(t, time.Second, func() bool {
		call, ok := h.calls.Get(CallKey{Node: "fs1", ID: callID})
		return ok && call.Snapshot().State == StateBridged.String()
	})
}

func (h *monitorHarness) createUnbridgedCall(t *testing.T, callID string) {
	t.Helper()
	e := eventOnNode("CHANNEL_CREATE", "leg-"+callID, callID, "fs1")
	e.Set("variable_cc_call_id", callID)
	e.Set("variable_cc_domain", "ssa.dialme.cn")
	e.Set("variable_cc_primary", "true")
	h.calls.HandleEvent(e)
	waitFor(t, time.Second, func() bool {
		call, ok := h.calls.Get(CallKey{Node: "fs1", ID: callID})
		return ok && call.Snapshot().State == StateRinging.String()
	})
}

func (h *monitorHarness) activateMonitor(t *testing.T, state MonitorState) {
	t.Helper()
	leg := "monitor-leg-" + state.ID
	create := eventOnNode("CHANNEL_CREATE", leg, state.ID, "fs1")
	create.Set("variable_cc_call_id", state.ID)
	create.Set("variable_cc_domain", state.Domain)
	create.Set("variable_cc_device_number", state.SupervisorDeviceNumber)
	create.Set("variable_cc_leg_role", "supervisor")
	create.Set("variable_cc_primary", "true")
	create.Set("Call-Direction", "outbound")
	h.calls.HandleEvent(create)

	answer := eventOnNode("CHANNEL_ANSWER", leg, state.ID, "fs1")
	answer.Set("variable_cc_call_id", state.ID)
	answer.Set("variable_cc_domain", state.Domain)
	answer.Set("variable_cc_device_number", state.SupervisorDeviceNumber)
	answer.Set("variable_cc_leg_role", "supervisor")
	h.calls.HandleEvent(answer)
	waitFor(t, time.Second, func() bool {
		current, err := h.monitors.Get(h.ctx, state.Domain, state.ID)
		return err == nil && current.State == monitorStateActive && current.SupervisorLegID == leg
	})
}

func testMonitorRequest(agent string) MonitorRequest {
	return MonitorRequest{
		Domain:                 "ssa.dialme.cn",
		SupervisorDeviceNumber: "1001",
		TargetDeviceNumber:     agent,
		Mode:                   MonitorWhisper,
		WhisperTo:              WhisperTargetTarget,
		DTMFControl:            true,
		Timeout:                10 * time.Second,
	}
}

func TestMonitorOriginateWhisperTarget(t *testing.T) {
	h := newMonitorHarness(t)
	h.createBridgedCall(t, "target-call", "1002")

	state, err := h.monitors.Start(h.ctx, testMonitorRequest("1002"))
	if err != nil {
		t.Fatal(err)
	}
	if state.State != monitorStateOriginating {
		t.Fatalf("state = %q", state.State)
	}
	if state.TargetLegID != "leg-target-call-agent" || state.TargetDeviceNumber != "1002" {
		t.Fatalf("unexpected target: %+v", state)
	}
	command := h.bgapi()
	for _, want := range []string{
		"originate {",
		"origination_uuid=" + state.ID,
		"cc_leg_role=supervisor",
		"cc_monitor_call_id=target-call",
		"cc_monitor_leg_id=leg-target-call-agent",
		"eavesdrop_enable_dtmf=true",
		"eavesdrop_bridge_aleg=true",
		"eavesdrop_bridge_bleg=true",
		"eavesdrop_whisper_aleg=false",
		"eavesdrop_whisper_bleg=true",
		"}user/1001@ssa.dialme.cn &eavesdrop(leg-target-call-agent)",
	} {
		if !strings.Contains(command, want) {
			t.Fatalf("command missing %q:\n%s", want, command)
		}
	}

	h.activateMonitor(t, state)
	current, err := h.monitors.Get(h.ctx, "ssa.dialme.cn", state.ID)
	if err != nil {
		t.Fatal(err)
	}
	if current.State != monitorStateActive || current.AnsweredAt == nil {
		t.Fatalf("unexpected active state: %+v", current)
	}

	updated, err := h.monitors.SetMode(h.ctx, "ssa.dialme.cn", state.ID, MonitorBarge, "")
	if err != nil {
		t.Fatal(err)
	}
	if updated.Mode != MonitorBarge {
		t.Fatalf("mode = %q", updated.Mode)
	}
	cmds := h.apiCommands()
	if len(cmds) != 1 || !strings.Contains(cmds[0], "uuid_recv_dtmf "+current.SupervisorLegID+" 3") {
		t.Fatalf("unexpected api commands: %v", cmds)
	}

	if err := h.monitors.Stop(h.ctx, "ssa.dialme.cn", state.ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, time.Second, func() bool {
		for _, command := range h.apiCommands() {
			if strings.Contains(command, "uuid_kill "+current.SupervisorLegID) {
				return true
			}
		}
		return false
	})
	current, _ = h.monitors.Get(h.ctx, "ssa.dialme.cn", state.ID)
	if current.State != monitorStateEnding {
		t.Fatalf("state after stop = %q", current.State)
	}

	hangup := eventOnNode("CHANNEL_HANGUP_COMPLETE", current.SupervisorLegID, state.ID, "fs1")
	hangup.Set("Hangup-Cause", "NORMAL_CLEARING")
	h.calls.HandleEvent(hangup)
	waitFor(t, time.Second, func() bool {
		current, err := h.monitors.Get(h.ctx, "ssa.dialme.cn", state.ID)
		return err == nil && current.State == monitorStateEnded && current.EndReason == "stopped"
	})
}

func TestMonitorOriginateListenAndPeer(t *testing.T) {
	for _, tc := range []struct {
		name     string
		mode     MonitorMode
		whisper  WhisperTarget
		wantAleg string
		wantBleg string
		wantMode MonitorMode
	}{
		{name: "listen", mode: MonitorListen, wantAleg: "false", wantBleg: "false", wantMode: MonitorListen},
		{name: "peer", mode: MonitorWhisper, whisper: WhisperTargetPeer, wantAleg: "true", wantBleg: "false", wantMode: MonitorWhisper},
		{name: "barge", mode: MonitorBarge, wantAleg: "true", wantBleg: "true", wantMode: MonitorBarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newMonitorHarness(t)
			h.createBridgedCall(t, "target-call", "1002")
			req := testMonitorRequest("1002")
			req.Mode = tc.mode
			req.WhisperTo = tc.whisper
			state, err := h.monitors.Start(h.ctx, req)
			if err != nil {
				t.Fatal(err)
			}
			if state.Mode != tc.wantMode {
				t.Fatalf("mode = %q", state.Mode)
			}
			command := h.bgapi()
			if !strings.Contains(command, "eavesdrop_whisper_aleg="+tc.wantAleg) ||
				!strings.Contains(command, "eavesdrop_whisper_bleg="+tc.wantBleg) {
				t.Fatalf("unexpected command:\n%s", command)
			}
		})
	}
}

func TestMonitorTargetHangupStopsSupervisor(t *testing.T) {
	h := newMonitorHarness(t)
	h.createBridgedCall(t, "target-call", "1002")
	state, err := h.monitors.Start(h.ctx, testMonitorRequest("1002"))
	if err != nil {
		t.Fatal(err)
	}
	h.activateMonitor(t, state)
	current, _ := h.monitors.Get(h.ctx, "ssa.dialme.cn", state.ID)

	hangup := eventOnNode("CHANNEL_HANGUP_COMPLETE", "leg-target-call-agent", "target-call", "fs1")
	hangup.Set("Hangup-Cause", "NORMAL_CLEARING")
	h.calls.HandleEvent(hangup)
	waitFor(t, time.Second, func() bool {
		for _, command := range h.apiCommands() {
			if strings.Contains(command, "uuid_kill "+current.SupervisorLegID) {
				return true
			}
		}
		return false
	})
	waitFor(t, time.Second, func() bool {
		current, err := h.monitors.Get(h.ctx, "ssa.dialme.cn", state.ID)
		return err == nil && current.State == monitorStateEnding && current.EndReason == "target_ended"
	})
}

func TestMonitorRejectsInvalidTargets(t *testing.T) {
	t.Run("not bridged", func(t *testing.T) {
		h := newMonitorHarness(t)
		h.createUnbridgedCall(t, "ringing-call")
		_, err := h.monitors.Start(h.ctx, testMonitorRequest("1002"))
		if !errors.Is(err, ErrMonitorTargetNotActive) {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("same extension", func(t *testing.T) {
		h := newMonitorHarness(t)
		h.createBridgedCall(t, "target-call", "1002")
		req := testMonitorRequest("1002")
		req.SupervisorDeviceNumber = "1002"
		_, err := h.monitors.Start(h.ctx, req)
		if !errors.Is(err, ErrMonitorSupervisorTarget) {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("duplicate", func(t *testing.T) {
		h := newMonitorHarness(t)
		h.createBridgedCall(t, "target-call", "1002")
		if _, err := h.monitors.Start(h.ctx, testMonitorRequest("1002")); err != nil {
			t.Fatal(err)
		}
		req := testMonitorRequest("1002")
		req.SupervisorDeviceNumber = "1003"
		_, err := h.monitors.Start(h.ctx, req)
		if !errors.Is(err, ErrMonitorAlreadyActive) {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("target not active", func(t *testing.T) {
		h := newMonitorHarness(t)
		_, err := h.monitors.Start(h.ctx, testMonitorRequest("1002"))
		if !errors.Is(err, ErrMonitorTargetNotActive) {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("dtmf disabled", func(t *testing.T) {
		h := newMonitorHarness(t)
		h.createBridgedCall(t, "target-call", "1002")
		req := testMonitorRequest("1002")
		req.DTMFControl = false
		state, err := h.monitors.Start(h.ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		h.activateMonitor(t, state)
		_, err = h.monitors.SetMode(h.ctx, "ssa.dialme.cn", state.ID, MonitorBarge, "")
		if !errors.Is(err, ErrMonitorDTMFDisabled) {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestMonitorSupervisorBusy(t *testing.T) {
	h := newMonitorHarness(t)
	h.createBridgedCall(t, "target-call", "1002")

	busy := eventOnNode("CHANNEL_CREATE", "leg-supervisor", "supervisor-call", "fs1")
	busy.Set("variable_cc_call_id", "supervisor-call")
	busy.Set("variable_cc_domain", "ssa.dialme.cn")
	busy.Set("variable_cc_device_number", "1001")
	busy.Set("variable_cc_leg_role", "callee")
	busy.Set("Call-Direction", "outbound")
	h.calls.HandleEvent(busy)
	waitFor(t, time.Second, func() bool {
		binding, ok := h.calls.DeviceBinding("ssa.dialme.cn", "1001")
		return ok && binding.CallKey.ID == "supervisor-call"
	})

	if _, err := h.monitors.Start(h.ctx, testMonitorRequest("1002")); !errors.Is(err, ErrMonitorSupervisorBusy) {
		t.Fatalf("err = %v", err)
	}
}

func TestMonitorCrossNodeRejected(t *testing.T) {
	h := newMonitorHarness(t)
	h.createBridgedCall(t, "target-call", "1002")
	h.monitors.domains = NewDomainRouter("ssa.dialme.cn", []DomainRoute{
		{Name: "ssa.dialme.cn", Nodes: []string{"fs2"}},
	}, []string{"fs1", "fs2"})

	if _, err := h.monitors.Start(h.ctx, testMonitorRequest("1002")); !errors.Is(err, ErrMonitorCrossNode) {
		t.Fatalf("err = %v", err)
	}
}

func TestMonitorStarDTMFEndsNormally(t *testing.T) {
	h := newMonitorHarness(t)
	h.createBridgedCall(t, "target-call", "1002")
	state, err := h.monitors.Start(h.ctx, testMonitorRequest("1002"))
	if err != nil {
		t.Fatal(err)
	}
	h.activateMonitor(t, state)
	current, _ := h.monitors.Get(h.ctx, "ssa.dialme.cn", state.ID)

	dtmf := esl.NewEvent()
	dtmf.Node = "fs1"
	dtmf.Set("Event-Name", "DTMF")
	dtmf.Set("Unique-ID", current.SupervisorLegID)
	dtmf.Set("DTMF-Digit", "*")
	h.calls.HandleEvent(dtmf)

	waitFor(t, time.Second, func() bool {
		current, err := h.monitors.Get(h.ctx, "ssa.dialme.cn", state.ID)
		return err == nil && current.State == monitorStateEnding && current.EndReason == "supervisor_ended"
	})

	hangup := eventOnNode("CHANNEL_HANGUP_COMPLETE", current.SupervisorLegID, state.ID, "fs1")
	hangup.Set("Hangup-Cause", "NORMAL_CLEARING")
	h.calls.HandleEvent(hangup)
	waitFor(t, time.Second, func() bool {
		current, err := h.monitors.Get(h.ctx, "ssa.dialme.cn", state.ID)
		return err == nil && current.State == monitorStateEnded && current.EndReason == "supervisor_ended"
	})
}

func TestMonitorSupervisorRegisteredOnAnotherRegistrar(t *testing.T) {
	h := newMonitorHarness(t)
	h.createBridgedCall(t, "target-call", "1002")
	// With an external registrar the registration source is not a FreeSWITCH
	// node. Monitoring only requires the supervisor leg to be created on the
	// target's node, which checkNode already enforces.
	h.calls.Devices().SetRegistration("ssa.dialme.cn", "1001", Registration{Registrar: "kamailio-1"})

	state, err := h.monitors.Start(h.ctx, testMonitorRequest("1002"))
	if err != nil {
		t.Fatalf("monitor should not reject a remote registrar: %v", err)
	}
	if state.SupervisorDeviceNumber != "1001" || state.TargetCallID != "target-call" {
		t.Fatalf("unexpected monitor state: %+v", state)
	}
}

func TestMonitorPeerUnbridgeStopsSupervisor(t *testing.T) {
	h := newMonitorHarness(t)
	h.createBridgedCall(t, "target-call", "1002")
	state, err := h.monitors.Start(h.ctx, testMonitorRequest("1002"))
	if err != nil {
		t.Fatal(err)
	}
	h.activateMonitor(t, state)
	current, _ := h.monitors.Get(h.ctx, "ssa.dialme.cn", state.ID)

	unbridge := eventOnNode("CHANNEL_UNBRIDGE", "leg-target-call-caller", "target-call", "fs1")
	unbridge.Set("variable_cc_call_id", "target-call")
	h.calls.HandleEvent(unbridge)
	waitFor(t, time.Second, func() bool {
		for _, command := range h.apiCommands() {
			if strings.Contains(command, "uuid_kill "+current.SupervisorLegID) {
				return true
			}
		}
		return false
	})
	waitFor(t, time.Second, func() bool {
		current, err := h.monitors.Get(h.ctx, "ssa.dialme.cn", state.ID)
		return err == nil && current.State == monitorStateEnding && current.EndReason == "target_unbridged"
	})
}

func TestMonitorCloseFinalizesAndHangsUp(t *testing.T) {
	h := newMonitorHarness(t)
	h.createBridgedCall(t, "close-call", "1002")
	state, err := h.monitors.Start(h.ctx, testMonitorRequest("1002"))
	if err != nil {
		t.Fatal(err)
	}

	h.monitors.Close()

	got, err := h.monitors.Get(context.Background(), "ssa.dialme.cn", state.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != monitorStateEnded || got.EndReason != "shutdown" {
		t.Fatalf("unexpected monitor state: %+v", got)
	}
	found := false
	for _, command := range h.apiCommands() {
		if strings.Contains(command, "uuid_kill "+state.ID) {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("supervisor was not hung up: %v", h.apiCommands())
	}
	if h.calls.IsDeviceBusy("ssa.dialme.cn", "1001") {
		t.Fatal("supervisor reservation was not released")
	}
}
