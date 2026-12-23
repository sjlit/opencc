package control

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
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
	waitFor(t, time.Second, func() bool { return len(call.Snapshot().Legs) == 1 })

	if err := svc.Hangup(ctx, CallKey{Node: "fs1", ID: "call-1"}, ""); !errors.Is(err, ErrNodeUnavailable) {
		t.Fatalf("expected ErrNodeUnavailable, got %v", err)
	}
}

func TestOriginateRejectsEndpointDomainMismatch(t *testing.T) {
	ctx := context.Background()
	mgr := NewManager(ctx, testLogger())
	defer mgr.Close()
	svc := NewService(mgr, esl.NewNodeManager(16), testLogger())

	_, err := svc.Originate(ctx, OriginateRequest{
		Domain:   "a.example.com",
		Endpoint: "user/1001@b.example.com",
	})
	if !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument, got %v", err)
	}
	if mgr.IsDeviceBusy("a.example.com", "1001") {
		t.Fatal("domain mismatch must not reserve the extension")
	}
}

func TestEndpointDomain(t *testing.T) {
	cases := map[string]string{
		"user/1001@a.example.com":      "a.example.com",
		"user/1001@A.Example.com:5060": "a.example.com",
		"user/1001":                    "",
		"sofia/gateway/trunk/1001":     "",
	}
	for endpoint, want := range cases {
		if got := endpointDomain(endpoint); got != want {
			t.Fatalf("endpointDomain(%q) = %q, want %q", endpoint, got, want)
		}
	}
}

func TestServiceTransferRejectsCrossDomain(t *testing.T) {
	server, err := fake.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()

	var mutex sync.Mutex
	var commands []string
	server.APIHandler = func(command string) (string, error) {
		mutex.Lock()
		commands = append(commands, command)
		mutex.Unlock()
		return "+OK", nil
	}

	ctx := t.Context()
	client := esl.NewClient(esl.Options{
		Name: "fs1", Addr: server.Addr(), Password: "test",
		EventBuffer: 16, WriterPool: 1, CommandTimeout: time.Second, Logger: testLogger(),
	})
	nodes := esl.NewNodeManager(16, client)
	if err := nodes.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer nodes.Close()

	mgr := NewManager(ctx, testLogger(), ManagerOptions{DefaultDomain: "a.example.com"})
	defer mgr.Close()
	create := eventOnNode("CHANNEL_CREATE", "leg-a", "call-domain", "fs1")
	create.Set("variable_cc_domain", "a.example.com")
	mgr.HandleEvent(create)
	createB := eventOnNode("CHANNEL_CREATE", "leg-b", "call-domain", "fs1")
	createB.Set("variable_cc_domain", "a.example.com")
	mgr.HandleEvent(createB)
	bridge := bridgeEvent("leg-a", "call-domain", "leg-a", "leg-b")
	bridge.Node = "fs1"
	bridge.Set("variable_cc_domain", "a.example.com")
	mgr.HandleEvent(bridge)
	waitFor(t, time.Second, func() bool {
		call, ok := mgr.Get(CallKey{Node: "fs1", ID: "call-domain"})
		return ok && call.Snapshot().ActiveLegCount == 2
	})

	router := NewDomainRouter("a.example.com", []DomainRoute{
		{Name: "a.example.com", Nodes: []string{"fs1"}},
		{Name: "b.example.com", Nodes: []string{"fs1"}},
	}, []string{"fs1"})
	svc := NewService(mgr, nodes, testLogger(), ServiceOptions{Domains: router})
	_, err = svc.Transfer(ctx, CallKey{Node: "fs1", ID: "call-domain"}, TransferRequest{
		Target:       "2000",
		TargetDomain: "b.example.com",
		Context:      "default",
		TransferMode: "dialplan",
		SourceLegID:  "leg-a",
	})
	if !errors.Is(err, ErrCrossDomainTransfer) {
		t.Fatalf("expected ErrCrossDomainTransfer, got %v", err)
	}
	mutex.Lock()
	defer mutex.Unlock()
	if len(commands) != 0 {
		t.Fatalf("commands = %v, want none", commands)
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
		return call.Snapshot().ActiveLegCount == 2
	})

	svc := NewService(mgr, nodes, testLogger())
	key := CallKey{Node: "fs1", ID: "call-control"}
	if err := svc.HoldLeg(ctx, key, "leg-a"); err != nil {
		t.Fatal(err)
	}
	if err := svc.UnholdLeg(ctx, key, "leg-a"); err != nil {
		t.Fatal(err)
	}
	if err := svc.MuteLeg(ctx, key, "leg-a"); err != nil {
		t.Fatal(err)
	}
	if err := svc.UnmuteLeg(ctx, key, "leg-a"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Transfer(ctx, key, TransferRequest{
		Target:       "2000",
		Context:      "default",
		TransferMode: "dialplan",
		SourceLegID:  "leg-a",
	}); err != nil {
		t.Fatal(err)
	}

	result, err := svc.Originate(ctx, OriginateRequest{
		Node:           "fs1",
		Endpoint:       "user/1000@example.com",
		CallerIDNumber: "2000",
		Timeout:        30,
		Vars:           map[string]string{"x_test": "1"},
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
		"uuid_hold off leg-a",
		"uuid_audio leg-a start read mute",
		"uuid_audio leg-a stop",
		"uuid_transfer leg-a 2000 XML default",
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
	for _, fragment := range []string{"cc_call_id=", "cc_primary_leg=true", "export_vars=cc_call_id", "user/1000@example.com", "&park()", "originate_timeout=30", "x_test=1", "origination_uuid=" + result.CallID} {
		if !strings.Contains(command, fragment) {
			t.Fatalf("originate command %q missing %q", command, fragment)
		}
	}
}

func TestServiceCommandsAreSerializedPerCall(t *testing.T) {
	server, err := fake.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()

	var inFlight atomic.Int32
	var maxInFlight atomic.Int32
	server.APIHandler = func(command string) (string, error) {
		current := inFlight.Add(1)
		for {
			previous := maxInFlight.Load()
			if current <= previous || maxInFlight.CompareAndSwap(previous, current) {
				break
			}
		}
		time.Sleep(30 * time.Millisecond)
		inFlight.Add(-1)
		return "+OK", nil
	}

	ctx := t.Context()
	client := esl.NewClient(esl.Options{
		Name: "fs1", Addr: server.Addr(), Password: "test",
		EventBuffer: 16, WriterPool: 1, CommandTimeout: time.Second, Logger: testLogger(),
	})
	nodes := esl.NewNodeManager(16, client)
	if err := nodes.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer nodes.Close()

	mgr := NewManager(ctx, testLogger())
	defer mgr.Close()
	mgr.HandleEvent(eventOnNode("CHANNEL_CREATE", "leg-a", "call-serialized", "fs1"))
	mgr.HandleEvent(eventOnNode("CHANNEL_CREATE", "leg-b", "call-serialized", "fs1"))
	bridge := bridgeEvent("leg-a", "call-serialized", "leg-a", "leg-b")
	bridge.Node = "fs1"
	mgr.HandleEvent(bridge)
	waitFor(t, time.Second, func() bool {
		call, ok := mgr.Get(CallKey{Node: "fs1", ID: "call-serialized"})
		return ok && call.Snapshot().ActiveLegCount == 2
	})

	svc := NewService(mgr, nodes, testLogger())
	key := CallKey{Node: "fs1", ID: "call-serialized"}
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := svc.HoldLeg(ctx, key, "leg-a"); err != nil {
				t.Errorf("hold: %v", err)
			}
		}()
	}
	wg.Wait()
	if got := maxInFlight.Load(); got > 1 {
		t.Fatalf("commands overlapped: max in flight = %d", got)
	}
}

func TestServiceControlValidation(t *testing.T) {
	svc := NewService(nil, nil, testLogger())
	if _, err := svc.Originate(context.Background(), OriginateRequest{Endpoint: "bad endpoint"}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected invalid argument, got %v", err)
	}
	if _, err := svc.Originate(context.Background(), OriginateRequest{Endpoint: "user/1000", LegRole: "bad,role"}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected invalid role, got %v", err)
	}
	if _, err := svc.Originate(context.Background(), OriginateRequest{Endpoint: "user/1000"}); !errors.Is(err, ErrNodeUnavailable) {
		t.Fatalf("expected node unavailable, got %v", err)
	}
	if _, err := svc.Transfer(context.Background(), CallKey{}, TransferRequest{
		Target:       "bad target",
		TransferMode: "dialplan",
		SourceLegID:  "leg-a",
	}); !errors.Is(err, ErrInvalidArgument) {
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
	mgr.HandleEvent(eventOnNode("CHANNEL_CREATE", "leg-1", "call-1", "fs1"))
	mgr.HandleEvent(eventOnNode("CHANNEL_CREATE", "leg-2", "call-1", "fs1"))
	waitFor(t, time.Second, func() bool { return mgr.Count() == 1 })
	call, ok := mgr.Get(CallKey{Node: "fs1", ID: "call-1"})
	if !ok {
		t.Fatal("call not found")
	}
	waitFor(t, time.Second, func() bool { return call.Snapshot().ActiveLegCount == 2 })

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
