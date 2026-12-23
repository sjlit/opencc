package control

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

func extensionEvent(name, leg, callID, extension, role, direction string) *esl.Event {
	e := eventOnNode(name, leg, callID, "fs1")
	e.Set("variable_cc_device_number", extension)
	e.Set("variable_cc_domain", "example.com")
	e.Set("variable_cc_leg_role", role)
	e.Set("Call-Direction", direction)
	if direction == "outbound" {
		e.Set("Caller-Caller-ID-Number", extension)
		e.Set("Caller-Destination-Number", "2000")
	} else {
		e.Set("Caller-Caller-ID-Number", "1000")
		e.Set("Caller-Destination-Number", extension)
	}
	return e
}

func TestExtensionRegistrationInfo(t *testing.T) {
	mgr := NewManager(context.Background(), testLogger())
	defer mgr.Close()
	svc := NewService(mgr, nil, testLogger())

	mgr.Devices().SetRegistration("example.com", "1001", Registration{
		Contact:   "sip:1001@192.168.6.76:5062",
		UserAgent: "pjsua",
		Registrar: "fs1",
	})
	info, err := svc.Device(context.Background(), "example.com", "1001")
	if err != nil {
		t.Fatal(err)
	}
	if !info.Registration.Registered || info.Registration.Contact != "sip:1001@192.168.6.76:5062" {
		t.Fatalf("unexpected registration: %+v", info.Registration)
	}
}

func TestExtensionLifecycleAndControls(t *testing.T) {
	server, err := fake.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()

	var mutex sync.Mutex
	var apiCommands []string
	var hangupLegs []string
	server.APIHandler = func(command string) (string, error) {
		mutex.Lock()
		apiCommands = append(apiCommands, command)
		mutex.Unlock()
		return "+OK", nil
	}
	server.SendMsgHandler = func(uuid string, headers map[string]string) error {
		if headers["call-command"] == "hangup" {
			mutex.Lock()
			hangupLegs = append(hangupLegs, uuid)
			mutex.Unlock()
		}
		return nil
	}

	ctx := t.Context()
	client := esl.NewClient(esl.Options{
		Name:           "fs1",
		Addr:           server.Addr(),
		Password:       "test",
		EventBuffer:    16,
		WriterPool:     1,
		CommandTimeout: time.Second,
		Logger:         testLogger(),
	})
	nodes := esl.NewNodeManager(16, client)
	if err := nodes.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer nodes.Close()

	mgr := NewManager(ctx, testLogger())
	defer mgr.Close()
	svc := NewService(mgr, nodes, testLogger())

	mgr.HandleEvent(extensionEvent("CHANNEL_CREATE", "leg-a", "call-1", "1001", "caller", "outbound"))
	mgr.HandleEvent(extensionEvent("CHANNEL_CREATE", "leg-b", "call-1", "1002", "callee", "inbound"))
	waitFor(t, time.Second, func() bool {
		call, ok := mgr.Get(CallKey{Node: "fs1", ID: "call-1"})
		return ok && call.Snapshot().ActiveLegCount == 2
	})

	info, err := svc.Device(ctx, "example.com", "1001")
	if err != nil {
		t.Fatal(err)
	}
	if info.State != string(DeviceRinging) || info.Call == nil || info.Call.LegID != "leg-a" {
		t.Fatalf("unexpected extension info: %+v", info)
	}

	if _, err := svc.AnswerDevice(ctx, "example.com", "1001"); err != nil {
		t.Fatal(err)
	}
	mgr.HandleEvent(extensionEvent("CHANNEL_ANSWER", "leg-a", "call-1", "1001", "caller", "outbound"))
	mgr.HandleEvent(extensionEvent("CHANNEL_ANSWER", "leg-b", "call-1", "1002", "callee", "inbound"))
	waitFor(t, time.Second, func() bool {
		info, err := svc.Device(ctx, "example.com", "1001")
		return err == nil && info.State == string(DeviceTalking)
	})
	bridge := bridgeEvent("leg-a", "call-1", "leg-a", "leg-b")
	bridge.Node = "fs1"
	bridge.Set("variable_cc_domain", "example.com")
	mgr.HandleEvent(bridge)
	waitFor(t, time.Second, func() bool {
		call, ok := mgr.Get(CallKey{Node: "fs1", ID: "call-1"})
		if !ok {
			return false
		}
		info := call.Snapshot()
		legA, okA := info.Leg("leg-a")
		return okA && legA.BridgedToLegID == "leg-b"
	})

	if _, err := svc.HoldDevice(ctx, "example.com", "1001"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, time.Second, func() bool {
		info, err := svc.Device(ctx, "example.com", "1001")
		return err == nil && info.State == string(DeviceHeld)
	})
	call, _ := mgr.Get(CallKey{Node: "fs1", ID: "call-1"})
	waitFor(t, time.Second, func() bool {
		for _, leg := range call.Snapshot().Legs {
			if leg.LegID == "leg-b" {
				return leg.Held
			}
		}
		return false
	})

	if _, err := svc.UnholdDevice(ctx, "example.com", "1001"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, time.Second, func() bool {
		for _, leg := range call.Snapshot().Legs {
			if leg.LegID == "leg-b" {
				return !leg.Held
			}
		}
		return false
	})

	// Call-scoped hold must be visible through the extension API as well.
	if err := svc.HoldLeg(ctx, CallKey{Node: "fs1", ID: "call-1"}, "leg-a"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, time.Second, func() bool {
		info, err := svc.Device(ctx, "example.com", "1001")
		return err == nil && info.State == string(DeviceHeld)
	})
	if err := svc.UnholdLeg(ctx, CallKey{Node: "fs1", ID: "call-1"}, "leg-a"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, time.Second, func() bool {
		info, err := svc.Device(ctx, "example.com", "1001")
		return err == nil && info.State == string(DeviceTalking)
	})

	if _, err := svc.MuteDevice(ctx, "example.com", "1001"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UnmuteDevice(ctx, "example.com", "1001"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.TransferDevice(ctx, "example.com", "1001", TransferRequest{Target: "2000", Context: "default", TransferMode: "dialplan"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.HangupDevice(ctx, "example.com", "1001", "USER_BUSY"); err != nil {
		t.Fatal(err)
	}

	mutex.Lock()
	defer mutex.Unlock()
	wantAPI := []string{
		"uuid_answer leg-a",
		"uuid_hold leg-b",
		"uuid_hold off leg-b",
		"uuid_hold leg-a",
		"uuid_hold off leg-a",
		"uuid_audio leg-a start read mute",
		"uuid_audio leg-a stop",
		"uuid_transfer leg-b 2000 XML default",
	}
	if len(apiCommands) != len(wantAPI) {
		t.Fatalf("api commands = %v, want %v", apiCommands, wantAPI)
	}
	for i := range wantAPI {
		if apiCommands[i] != wantAPI[i] {
			t.Fatalf("api commands = %v, want %v", apiCommands, wantAPI)
		}
	}
	if len(hangupLegs) != 2 || hangupLegs[0] != "leg-a" || hangupLegs[1] != "leg-b" {
		t.Fatalf("hangup legs = %v", hangupLegs)
	}
}

func TestDeviceIdleAndInvalid(t *testing.T) {
	mgr := NewManager(context.Background(), testLogger())
	defer mgr.Close()
	svc := NewService(mgr, esl.NewNodeManager(16), testLogger())

	info, err := svc.Device(context.Background(), "example.com", "9999")
	if err != nil {
		t.Fatal(err)
	}
	if info.State != string(DeviceIdle) || info.Call != nil {
		t.Fatalf("unexpected idle info: %+v", info)
	}
	if _, err := svc.HangupDevice(context.Background(), "example.com", "9999", ""); !errors.Is(err, ErrNoActiveCall) {
		t.Fatalf("expected no active call, got %v", err)
	}
	if _, err := svc.Device(context.Background(), "example.com", "bad extension"); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected invalid argument, got %v", err)
	}
}

func TestExtensionControlDoesNotReleaseReservation(t *testing.T) {
	ctx := context.Background()
	mgr := NewManager(ctx, testLogger())
	defer mgr.Close()
	svc := NewService(mgr, esl.NewNodeManager(16), testLogger())
	if err := mgr.TryReserveDevice("example.com", "1000", "call-reserved", "fs1"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.HangupDevice(ctx, "example.com", "1000", ""); !errors.Is(err, ErrDeviceBusy) {
		t.Fatalf("expected extension busy, got %v", err)
	}
	if !mgr.IsDeviceBusy("example.com", "1000") {
		t.Fatal("control request must not release reservation")
	}
}

func TestOriginateExtensionBusyAndExportVars(t *testing.T) {
	server, err := fake.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()

	var mutex sync.Mutex
	var commands []string
	server.BGAPIHandler = func(command string) (string, error) {
		mutex.Lock()
		commands = append(commands, command)
		mutex.Unlock()
		return "job-1", nil
	}

	ctx := t.Context()
	client := esl.NewClient(esl.Options{
		Name:           "fs1",
		Addr:           server.Addr(),
		Password:       "test",
		EventBuffer:    16,
		WriterPool:     1,
		CommandTimeout: time.Second,
		Logger:         testLogger(),
	})
	nodes := esl.NewNodeManager(16, client)
	if err := nodes.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer nodes.Close()

	mgr := NewManager(ctx, testLogger())
	defer mgr.Close()
	svc := NewService(mgr, nodes, testLogger())
	mgr.HandleEvent(extensionEvent("CHANNEL_CREATE", "leg-1", "call-1", "1000", "callee", "inbound"))

	if _, err := svc.Originate(ctx, OriginateRequest{Domain: "example.com", Endpoint: "user/1000@example.com"}); !errors.Is(err, ErrDeviceBusy) {
		t.Fatalf("expected extension busy, got %v", err)
	}

	if _, err := svc.Originate(ctx, OriginateRequest{
		Domain:   "example.com",
		Endpoint: "user/1002@example.com",
		Vars:     map[string]string{"bad,key": "value"},
	}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected invalid vars, got %v", err)
	}
	if mgr.IsDeviceBusy("example.com", "1002") {
		t.Fatal("invalid originate must not leave an extension reservation")
	}

	if _, err := svc.Originate(ctx, OriginateRequest{Domain: "example.com", Endpoint: "user/1001@example.com"}); err != nil {
		t.Fatal(err)
	}
	mutex.Lock()
	defer mutex.Unlock()
	if len(commands) != 1 {
		t.Fatalf("commands = %v", commands)
	}
	if !strings.HasPrefix(commands[0], "originate ") {
		t.Fatalf("command %q must start with 'originate '", commands[0])
	}
	for _, fragment := range []string{"cc_device_number=1001", "cc_leg_role=callee", "export_vars=cc_call_id"} {
		if !strings.Contains(commands[0], fragment) {
			t.Fatalf("command %q missing %q", commands[0], fragment)
		}
	}
}
