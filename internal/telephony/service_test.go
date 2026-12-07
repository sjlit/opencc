package telephony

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

func TestServiceHangupErrors(t *testing.T) {
	ctx := context.Background()
	mgr := NewManager(ctx, testLogger())
	defer mgr.Close()
	svc := NewService(mgr, esl.NewNodeManager(16), testLogger())

	if err := svc.Hangup(ctx, CallKey{Node: "fs1", ID: "missing"}, ""); !errors.Is(err, ErrCallNotFound) {
		t.Fatalf("expected ErrCallNotFound, got %v", err)
	}

	mgr.HandleEvent(eventOnNode("CHANNEL_CREATE", "leg-1", "call-1", "fs1"))
	waitFor(t, time.Second, func() bool { return mgr.Count() == 1 })
	call, ok := mgr.Get(CallKey{Node: "fs1", ID: "call-1"})
	if !ok {
		t.Fatal("call not found")
	}
	waitFor(t, time.Second, func() bool { return len(call.Snapshot().LegDetails) == 1 })

	if err := svc.Hangup(ctx, CallKey{Node: "fs1", ID: "call-1"}, ""); !errors.Is(err, ErrNodeUnavailable) {
		t.Fatalf("expected ErrNodeUnavailable, got %v", err)
	}
}

func TestServiceCallControlCommands(t *testing.T) {
	server, err := fake.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()

	var mutex sync.Mutex
	var apiCommands, bgapiCommands []string
	server.APIHandler = func(command string) (string, error) {
		mutex.Lock()
		apiCommands = append(apiCommands, command)
		mutex.Unlock()
		return "+OK", nil
	}
	server.BGAPIHandler = func(command string) (string, error) {
		mutex.Lock()
		bgapiCommands = append(bgapiCommands, command)
		mutex.Unlock()
		return "job-123", nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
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
	mgr.HandleEvent(eventOnNode("CHANNEL_CREATE", "leg-a", "call-control", "fs1"))
	mgr.HandleEvent(eventOnNode("CHANNEL_CREATE", "leg-b", "call-control", "fs1"))
	bridge := bridgeEvent("leg-a", "call-control", "leg-a", "leg-b")
	bridge.Node = "fs1"
	mgr.HandleEvent(bridge)
	waitFor(t, time.Second, func() bool {
		call, ok := mgr.Get(CallKey{Node: "fs1", ID: "call-control"})
		if !ok {
			return false
		}
		return call.Snapshot().ActiveLegs == 2
	})

	svc := NewService(mgr, nodes, testLogger())
	key := CallKey{Node: "fs1", ID: "call-control"}
	if err := svc.Hold(ctx, key); err != nil {
		t.Fatal(err)
	}
	if err := svc.Unhold(ctx, key); err != nil {
		t.Fatal(err)
	}
	if err := svc.Mute(ctx, key); err != nil {
		t.Fatal(err)
	}
	if err := svc.Unmute(ctx, key); err != nil {
		t.Fatal(err)
	}
	if err := svc.Transfer(ctx, key, TransferRequest{Target: "2000", Context: "default", Leg: "both"}); err != nil {
		t.Fatal(err)
	}

	result, err := svc.Originate(ctx, OriginateRequest{
		Node:     "fs1",
		Endpoint: "user/1000@example.com",
		CallerID: "2000",
		Timeout:  30,
		Vars:     map[string]string{"cc_test": "1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.JobID != "job-123" || result.CallID == "" || result.Node != "fs1" {
		t.Fatalf("unexpected originate result: %+v", result)
	}

	mutex.Lock()
	defer mutex.Unlock()
	wantCommands := []string{
		"uuid_hold leg-a",
		"uuid_hold leg-a off",
		"uuid_audio leg-a start read mute",
		"uuid_audio leg-a stop",
		"uuid_transfer leg-a -both 2000 XML default",
	}
	if len(apiCommands) != len(wantCommands) {
		t.Fatalf("api commands = %v, want %v", apiCommands, wantCommands)
	}
	for i := range wantCommands {
		if apiCommands[i] != wantCommands[i] {
			t.Fatalf("api commands = %v, want %v", apiCommands, wantCommands)
		}
	}
	if len(bgapiCommands) != 1 {
		t.Fatalf("bgapi commands = %v", bgapiCommands)
	}
	command := bgapiCommands[0]
	if !strings.HasPrefix(command, "originate ") {
		t.Fatalf("originate command %q must start with 'originate '", command)
	}
	for _, fragment := range []string{"cc_call_id=", "cc_primary=true", "export_vars=cc_call_id", "user/1000@example.com", "&park()", "originate_timeout=30", "cc_test=1"} {
		if !strings.Contains(command, fragment) {
			t.Fatalf("originate command %q missing %q", command, fragment)
		}
	}
}

func TestServiceControlValidation(t *testing.T) {
	svc := NewService(nil, nil, testLogger())
	if _, err := svc.Originate(context.Background(), OriginateRequest{Endpoint: "bad endpoint"}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected invalid argument, got %v", err)
	}
	if _, err := svc.Originate(context.Background(), OriginateRequest{Endpoint: "user/1000", Role: "bad,role"}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected invalid role, got %v", err)
	}
	if _, err := svc.Originate(context.Background(), OriginateRequest{Endpoint: "user/1000"}); !errors.Is(err, ErrNodeUnavailable) {
		t.Fatalf("expected node unavailable, got %v", err)
	}
	if err := svc.Transfer(context.Background(), CallKey{}, TransferRequest{Target: "bad target"}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected invalid transfer target, got %v", err)
	}
}

func TestServiceHangup(t *testing.T) {
	server, err := fake.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	var hangupMutex sync.Mutex
	var hangupLegs []string
	server.SendMsgHandler = func(uuid string, headers map[string]string) error {
		if headers["call-command"] == "hangup" {
			hangupMutex.Lock()
			hangupLegs = append(hangupLegs, uuid)
			hangupMutex.Unlock()
		}
		return nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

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
	mgr.HandleEvent(eventOnNode("CHANNEL_CREATE", "leg-1", "call-1", "fs1"))
	mgr.HandleEvent(eventOnNode("CHANNEL_CREATE", "leg-2", "call-1", "fs1"))
	waitFor(t, time.Second, func() bool { return mgr.Count() == 1 })
	call, ok := mgr.Get(CallKey{Node: "fs1", ID: "call-1"})
	if !ok {
		t.Fatal("call not found")
	}
	waitFor(t, time.Second, func() bool { return call.Snapshot().ActiveLegs == 2 })

	svc := NewService(mgr, nodes, testLogger())
	if err := svc.Hangup(ctx, CallKey{Node: "fs1", ID: "call-1"}, "USER_BUSY"); err != nil {
		t.Fatalf("hangup failed: %v", err)
	}
	hangupMutex.Lock()
	defer hangupMutex.Unlock()
	if len(hangupLegs) != 2 {
		t.Fatalf("hangup legs = %v, want both legs", hangupLegs)
	}
}
