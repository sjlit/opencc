package runtime

import (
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

func TestRuntimeCallAndDeviceBindingAreOneTransaction(t *testing.T) {
	ctx := t.Context()
	mgr := NewManager(ctx, testLogger(), ManagerOptions{DefaultDomain: "example.com"})
	defer mgr.Close()

	create := eventOnNode("CHANNEL_CREATE", "leg-a", "call-1", "fs1")
	create.Set("variable_cc_domain", "example.com")
	create.Set("variable_cc_device_number", "1001")
	create.Set("variable_cc_leg_role", "agent")
	mgr.HandleEvent(create)

	call, ok := mgr.Get(CallKey{Node: "fs1", ID: "call-1"})
	if !ok {
		t.Fatal("call not found")
	}
	if info := call.Snapshot(); len(info.Legs) != 1 || info.Legs[0].DeviceNumber != "1001" {
		t.Fatalf("unexpected call snapshot: %+v", info)
	}
	binding, ok := mgr.DeviceBinding("example.com", "1001")
	if !ok || binding.CallKey.ID != "call-1" {
		t.Fatalf("device binding not committed with call: %+v ok=%v", binding, ok)
	}

	hangup := eventOnNode("CHANNEL_HANGUP_COMPLETE", "leg-a", "call-1", "fs1")
	hangup.Set("variable_cc_domain", "example.com")
	hangup.Set("variable_cc_device_number", "1001")
	mgr.HandleEvent(hangup)
	destroy := eventOnNode("CHANNEL_DESTROY", "leg-a", "call-1", "fs1")
	destroy.Set("variable_cc_domain", "example.com")
	destroy.Set("variable_cc_device_number", "1001")
	mgr.HandleEvent(destroy)

	if mgr.Count() != 0 {
		t.Fatalf("calls after destroy = %d, want 0", mgr.Count())
	}
	if _, ok := mgr.DeviceBinding("example.com", "1001"); ok {
		t.Fatal("device binding survived call close")
	}
}

func TestRuntimeCallCloseReleasesAgentAssignment(t *testing.T) {
	ctx := t.Context()
	mgr := NewManager(ctx, testLogger(), ManagerOptions{DefaultDomain: "example.com"})
	defer mgr.Close()
	devices := mgr.Devices()
	if _, err := devices.AgentLogin("example.com", 101, "1001"); err != nil {
		t.Fatal(err)
	}
	devices.SetRegistration("example.com", "1001", Registration{Registrar: "fs1"})

	callKey := CallKey{Node: "fs1", ID: "call-acd"}
	create := eventOnNode("CHANNEL_CREATE", "caller-leg", callKey.ID, "fs1")
	create.Set("variable_cc_domain", "example.com")
	create.Set("variable_cc_leg_role", "caller")
	mgr.HandleEvent(create)

	if _, err := devices.TryAcquireForACD("example.com", 101, AcquireRequest{
		QueueName: "support", CallKey: callKey, RetryDelay: time.Second,
	}); err != nil {
		t.Fatalf("TryAcquireForACD: %v", err)
	}
	agentLeg := eventOnNode("CHANNEL_CREATE", "agent-leg", callKey.ID, "fs1")
	agentLeg.Set("variable_cc_domain", "example.com")
	agentLeg.Set("variable_cc_device_number", "1001")
	agentLeg.Set("variable_cc_leg_role", "agent")
	agentLeg.Set("variable_cc_user_id", "101")
	mgr.HandleEvent(agentLeg)
	answer := eventOnNode("CHANNEL_ANSWER", "agent-leg", callKey.ID, "fs1")
	answer.Set("variable_cc_domain", "example.com")
	answer.Set("variable_cc_device_number", "1001")
	answer.Set("variable_cc_leg_role", "agent")
	mgr.HandleEvent(answer)
	bridge := eventOnNode("CHANNEL_BRIDGE", "agent-leg", callKey.ID, "fs1")
	bridge.Set("variable_cc_domain", "example.com")
	bridge.Set("variable_cc_device_number", "1001")
	bridge.Set("variable_cc_leg_role", "agent")
	bridge.Set("Bridge-A-Unique-ID", "caller-leg")
	bridge.Set("Bridge-B-Unique-ID", "agent-leg")
	mgr.HandleEvent(bridge)

	info, ok := devices.AgentInfo("example.com", 101)
	if !ok || info.Assignment == nil || info.Assignment.ConnectedAt == nil {
		t.Fatalf("assignment not connected: %+v ok=%v", info, ok)
	}

	// CloseNode must release the call, device binding and assignment together.
	if err := mgr.CloseNode(ctx, "fs1", "node_reconnect"); err != nil {
		t.Fatalf("CloseNode: %v", err)
	}
	if mgr.Count() != 0 {
		t.Fatalf("calls after CloseNode = %d, want 0", mgr.Count())
	}
	if _, ok := mgr.DeviceBinding("example.com", "1001"); ok {
		t.Fatal("device binding survived CloseNode")
	}
	info, ok = devices.AgentInfo("example.com", 101)
	if !ok || info.Assignment != nil {
		t.Fatalf("assignment survived CloseNode: %+v ok=%v", info, ok)
	}
}

func TestRuntimeSetHeldAndRecordingAreImmediate(t *testing.T) {
	ctx := t.Context()
	mgr := NewManager(ctx, testLogger(), ManagerOptions{DefaultDomain: "example.com"})
	defer mgr.Close()
	mgr.HandleEvent(eventOnNode("CHANNEL_CREATE", "leg-a", "call-1", "fs1"))
	call, ok := mgr.Get(CallKey{Node: "fs1", ID: "call-1"})
	if !ok {
		t.Fatal("call not found")
	}
	if err := call.SetHeld("leg-a", true); err != nil {
		t.Fatal(err)
	}
	if !call.Snapshot().Legs[0].Held {
		t.Fatal("hold not visible immediately")
	}
	if err := call.SetRecording("leg-a", "rec-1"); err != nil {
		t.Fatal(err)
	}
	if call.Snapshot().Legs[0].RecordingID != "rec-1" {
		t.Fatal("recording id not visible immediately")
	}
}

func TestRuntimeNodeGateAndCloseNode(t *testing.T) {
	ctx := t.Context()
	mgr := NewManager(ctx, testLogger(), ManagerOptions{DefaultDomain: "example.com"})
	defer mgr.Close()
	mgr.SetNodeReady("fs1", false)
	mgr.HandleEvent(eventOnNode("CHANNEL_CREATE", "leg-a", "call-1", "fs1"))
	if mgr.Count() != 0 {
		t.Fatal("event accepted while node not ready")
	}
	mgr.SetNodeReady("fs1", true)
	mgr.HandleEvent(eventOnNode("CHANNEL_CREATE", "leg-a", "call-1", "fs1"))
	if mgr.Count() != 1 {
		t.Fatal("event not accepted after node ready")
	}
	if err := mgr.CloseNode(ctx, "fs1", "node_reconnect"); err != nil {
		t.Fatal(err)
	}
	if mgr.Count() != 0 {
		t.Fatal("CloseNode did not close call")
	}
}

func TestRuntimeConcurrentEventsAndDeviceQueries(t *testing.T) {
	ctx := t.Context()
	mgr := NewManager(ctx, testLogger(), ManagerOptions{DefaultDomain: "example.com"})
	defer mgr.Close()
	devices := mgr.Devices()
	if _, err := devices.AgentLogin("example.com", 101, "1001"); err != nil {
		t.Fatal(err)
	}
	devices.SetRegistration("example.com", "1001", Registration{Registrar: "fs1"})

	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			callID := "call-" + string(rune('a'+i))
			create := eventOnNode("CHANNEL_CREATE", "leg-"+callID, callID, "fs1")
			create.Set("variable_cc_domain", "example.com")
			create.Set("variable_cc_device_number", "1001")
			create.Set("variable_cc_leg_role", "agent")
			mgr.HandleEvent(create)
			_, _ = devices.AgentInfo("example.com", 101)
			_ = mgr.Snapshots("example.com", "fs1")
			destroy := eventOnNode("CHANNEL_DESTROY", "leg-"+callID, callID, "fs1")
			destroy.Set("variable_cc_domain", "example.com")
			destroy.Set("variable_cc_device_number", "1001")
			mgr.HandleEvent(destroy)
		}()
	}
	wg.Wait()
	waitFor(t, time.Second, func() bool { return mgr.Count() == 0 })
}

type captureSink struct {
	mu     sync.Mutex
	closed []CallInfo
}

func (s *captureSink) CallUpdated(CallInfo) {}
func (s *captureSink) CallClosed(info CallInfo) {
	s.mu.Lock()
	s.closed = append(s.closed, info)
	s.mu.Unlock()
}
func (s *captureSink) lastClosed() (CallInfo, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.closed) == 0 {
		return CallInfo{}, false
	}
	return s.closed[len(s.closed)-1], true
}

func TestRuntimeGraceCloseForcesRemainingLegsEnded(t *testing.T) {
	ctx := t.Context()
	sink := &captureSink{}
	mgr := NewManager(ctx, testLogger(), ManagerOptions{
		DefaultDomain:      "example.com",
		PrimaryHangupGrace: 20 * time.Millisecond,
		Sink:               sink,
	})
	defer mgr.Close()
	mgr.HandleEvent(eventOnNode("CHANNEL_CREATE", "leg-a", "call-grace", "fs1"))
	mgr.HandleEvent(eventOnNode("CHANNEL_CREATE", "leg-b", "call-grace", "fs1"))
	mgr.HandleEvent(eventOnNode("CHANNEL_HANGUP_COMPLETE", "leg-a", "call-grace", "fs1"))
	waitFor(t, time.Second, func() bool {
		_, ok := sink.lastClosed()
		return ok
	})
	info, _ := sink.lastClosed()
	if info.State != StateEnded.String() || info.EndReason != "timeout" {
		t.Fatalf("unexpected final state: %+v", info)
	}
	for _, leg := range info.Legs {
		if leg.LegID == "leg-b" && (!leg.ForceClosed || leg.HangupCause != "FORCED_CLOSE") {
			t.Fatalf("leg-b not force closed: %+v", leg)
		}
	}
}

func TestRuntimeMaxCallDuration(t *testing.T) {
	ctx := t.Context()
	sink := &captureSink{}
	mgr := NewManager(ctx, testLogger(), ManagerOptions{
		DefaultDomain:   "example.com",
		MaxCallDuration: 30 * time.Millisecond,
		Sink:            sink,
	})
	defer mgr.Close()
	mgr.HandleEvent(eventOnNode("CHANNEL_CREATE", "leg-a", "call-max", "fs1"))
	waitFor(t, 2*time.Second, func() bool {
		_, ok := sink.lastClosed()
		return ok
	})
	info, _ := sink.lastClosed()
	if info.EndReason != "max_duration" || info.HangupCause != "MAX_LIFETIME" {
		t.Fatalf("unexpected max duration close: %+v", info)
	}
}

func TestRuntimeLateDirectionAndRegistrationEvents(t *testing.T) {
	ctx := t.Context()
	mgr := NewManager(ctx, testLogger(), ManagerOptions{DefaultDomain: "example.com"})
	defer mgr.Close()
	create := eventOnNode("CHANNEL_CREATE", "leg-a", "call-dir", "fs1")
	create.Set("Call-Direction", "")
	mgr.HandleEvent(create)
	late := eventOnNode("CHANNEL_ANSWER", "leg-a", "call-dir", "fs1")
	late.Set("variable_cc_direction", "outbound")
	mgr.HandleEvent(late)
	call, ok := mgr.Get(CallKey{Node: "fs1", ID: "call-dir"})
	if !ok || call.Snapshot().Direction != "outbound" {
		t.Fatalf("late direction not applied: %+v ok=%v", call.Snapshot(), ok)
	}

	reg := esl.NewEvent()
	reg.Node = "fs1"
	reg.Set("Event-Name", "CUSTOM")
	reg.Set("Event-Subclass", "sofia::register")
	reg.Set("from-user", "1001")
	reg.Set("from-host", "example.com")
	reg.Set("contact", "sip:1001@192.0.2.1:5060")
	reg.Set("expires", "3600")
	mgr.HandleEvent(reg)
	if _, ok := mgr.Devices().Registration("example.com", "1001"); !ok {
		t.Fatal("registration event not applied")
	}
}

func TestRuntimeCloseWaitsForForceHangup(t *testing.T) {
	ctx := t.Context()
	started := make(chan struct{})
	release := make(chan struct{})
	mgr := NewManager(ctx, testLogger(), ManagerOptions{
		DefaultDomain: "example.com",
		ForceHangup: func(info CallInfo) {
			close(started)
			<-release
		},
	})
	mgr.HandleEvent(eventOnNode("CHANNEL_CREATE", "leg-a", "call-close", "fs1"))
	done := make(chan struct{})
	go func() {
		mgr.Close()
		close(done)
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("forceHangup did not start")
	}
	select {
	case <-done:
		t.Fatal("Close returned before forceHangup finished")
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Close did not return after forceHangup finished")
	}
}

type orderRecorder struct {
	mu     sync.Mutex
	events []string
}

func (r *orderRecorder) add(event string) {
	r.mu.Lock()
	r.events = append(r.events, event)
	r.mu.Unlock()
}
func (r *orderRecorder) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.events...)
}

type orderCallSink struct{ r *orderRecorder }

func (s orderCallSink) CallUpdated(CallInfo) { s.r.add("updated") }
func (s orderCallSink) CallClosed(CallInfo)  { s.r.add("closed") }

type orderEventSink struct{ r *orderRecorder }

func (s orderEventSink) CallEvent(CallKey, *esl.Event) { s.r.add("event") }
func (s orderEventSink) CallClosed(CallKey)            { s.r.add("closed-event") }

func TestRuntimePublishesCommittedStateBeforeRawEvent(t *testing.T) {
	ctx := t.Context()
	rec := &orderRecorder{}
	mgr := NewManager(ctx, testLogger(), ManagerOptions{
		DefaultDomain: "example.com",
		Sink:          orderCallSink{r: rec},
	})
	defer mgr.Close()
	mgr.AddEventSink(orderEventSink{r: rec})
	mgr.HandleEvent(eventOnNode("CHANNEL_CREATE", "leg-a", "call-order", "fs1"))
	events := rec.snapshot()
	if len(events) < 2 || events[0] != "updated" || events[1] != "event" {
		t.Fatalf("unexpected notification order: %v", events)
	}
}
