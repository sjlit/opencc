package control

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/esl/fake"
)

func TestSendDTMF(t *testing.T) {
	server, err := fake.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()

	var mutex sync.Mutex
	var apiCommands []string
	server.APIHandler = func(command string) (string, error) {
		mutex.Lock()
		apiCommands = append(apiCommands, command)
		mutex.Unlock()
		return "+OK", nil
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

	// leg-a is the agent's phone (1001), leg-b the far end.
	mgr.HandleEvent(extensionEvent("CHANNEL_CREATE", "leg-a", "call-1", "1001", "caller", "outbound"))
	mgr.HandleEvent(extensionEvent("CHANNEL_CREATE", "leg-b", "call-1", "1002", "callee", "inbound"))
	mgr.HandleEvent(extensionEvent("CHANNEL_ANSWER", "leg-a", "call-1", "1001", "caller", "outbound"))
	mgr.HandleEvent(extensionEvent("CHANNEL_ANSWER", "leg-b", "call-1", "1002", "callee", "inbound"))
	waitFor(t, time.Second, func() bool {
		call, ok := mgr.Get(CallKey{Node: "fs1", ID: "call-1"})
		return ok && call.Snapshot().ActiveLegCount == 2
	})

	// Playing digits to the agent needs a bridge peer to transmit from.
	if _, err := svc.SendDTMFDevice(ctx, "example.com", "1001", DTMFRequest{Digits: "1", Target: DTMFTargetSelf}); !errors.Is(err, ErrCallNotBridged) {
		t.Fatalf("unbridged dtmf error = %v, want ErrCallNotBridged", err)
	}

	bridge := bridgeEvent("leg-a", "call-1", "leg-a", "leg-b")
	bridge.Node = "fs1"
	bridge.Set("variable_cc_domain", "example.com")
	mgr.HandleEvent(bridge)
	waitFor(t, time.Second, func() bool {
		call, ok := mgr.Get(CallKey{Node: "fs1", ID: "call-1"})
		if !ok {
			return false
		}
		legA, okA := call.Snapshot().Leg("leg-a")
		return okA && legA.BridgedToLegID == "leg-b"
	})

	// Default: the agent's own leg transmits, so the far end hears the digits.
	if _, err := svc.SendDTMFDevice(ctx, "example.com", "1001", DTMFRequest{Digits: " 123# "}); err != nil {
		t.Fatal(err)
	}
	// Letters are normalised to upper case and the tone length is appended.
	if _, err := svc.SendDTMFDevice(ctx, "example.com", "1001", DTMFRequest{Digits: "aB", DurationMS: 500}); err != nil {
		t.Fatal(err)
	}
	// target=self makes the agent hear the digits, transmitted by its bridge peer.
	if _, err := svc.SendDTMFDevice(ctx, "example.com", "1001", DTMFRequest{Digits: "9", Target: "SELF"}); err != nil {
		t.Fatal(err)
	}
	// The call-scoped route addresses the far leg directly.
	if err := svc.SendDTMFLeg(ctx, CallKey{Node: "fs1", ID: "call-1"}, "leg-b", DTMFRequest{Digits: "*"}); err != nil {
		t.Fatal(err)
	}

	for _, req := range []DTMFRequest{
		{Digits: ""},
		{Digits: "1 2"},
		{Digits: "123456789012345678901234567890123"},
		{Digits: "1e"},
		{Digits: "1@500"},
		{Digits: "1", DurationMS: -1},
		{Digits: "1", DurationMS: 5001},
		{Digits: "1", Target: "both"},
	} {
		if _, err := svc.SendDTMFDevice(ctx, "example.com", "1001", req); !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("request %+v error = %v, want ErrInvalidArgument", req, err)
		}
	}
	if err := svc.SendDTMFLeg(ctx, CallKey{Node: "fs1", ID: "call-1"}, "leg-b", DTMFRequest{Digits: "1", Target: "x"}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("leg dtmf with bad target error = %v, want ErrInvalidArgument", err)
	}

	mutex.Lock()
	defer mutex.Unlock()
	want := []string{
		"uuid_send_dtmf leg-a 123#",
		"uuid_send_dtmf leg-a AB@500",
		"uuid_send_dtmf leg-b 9",
		"uuid_send_dtmf leg-b *",
	}
	if strings.Join(apiCommands, "|") != strings.Join(want, "|") {
		t.Fatalf("api commands = %v, want %v", apiCommands, want)
	}
}
