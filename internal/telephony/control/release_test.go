package control

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/esl/fake"
)

func TestReleaseDevice(t *testing.T) {
	server, err := fake.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()

	var mutex sync.Mutex
	replies := map[string]string{
		"uuid_getvar leg-b cc_release_supported": "true",
		"uuid_getvar leg-b cc_release_count":     "1",
		"uuid_getvar leg-b cc_release_requested": "_undef_",
	}
	var apiCommands []string
	var hangupLegs []string
	var failHangup bool
	server.APIHandler = func(command string) (string, error) {
		mutex.Lock()
		defer mutex.Unlock()
		apiCommands = append(apiCommands, command)
		if reply, ok := replies[command]; ok {
			return reply, nil
		}
		return "+OK", nil
	}
	server.SendMsgHandler = func(uuid string, headers map[string]string) error {
		if headers["call-command"] == "hangup" {
			mutex.Lock()
			hangupLegs = append(hangupLegs, uuid)
			fail := failHangup
			mutex.Unlock()
			if fail {
				return errors.New("hangup failed")
			}
		}
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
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
	svc := NewService(mgr, nodes, testLogger())

	mgr.HandleEvent(extensionEvent("CHANNEL_CREATE", "leg-a", "call-1", "1001", "caller", "outbound"))
	mgr.HandleEvent(extensionEvent("CHANNEL_CREATE", "leg-b", "call-1", "1002", "callee", "inbound"))
	waitFor(t, time.Second, func() bool {
		call, ok := mgr.Get(CallKey{Node: "fs1", ID: "call-1"})
		return ok && call.Snapshot().ActiveLegCount == 2
	})
	mgr.HandleEvent(extensionEvent("CHANNEL_ANSWER", "leg-a", "call-1", "1001", "caller", "outbound"))
	mgr.HandleEvent(extensionEvent("CHANNEL_ANSWER", "leg-b", "call-1", "1002", "callee", "inbound"))
	bridge := bridgeEvent("leg-a", "call-1", "leg-a", "leg-b")
	bridge.Node = "fs1"
	bridge.Set("variable_cc_domain", "example.com")
	mgr.HandleEvent(bridge)
	waitFor(t, time.Second, func() bool {
		call, ok := mgr.Get(CallKey{Node: "fs1", ID: "call-1"})
		if !ok {
			return false
		}
		peer, ok := call.Snapshot().BridgePeer("leg-a")
		return ok && peer.LegID == "leg-b"
	})

	if _, err := svc.ReleaseDevice(ctx, "example.com", "1001"); err != nil {
		t.Fatal(err)
	}
	mutex.Lock()
	cmds := slices.Clone(apiCommands)
	legs := slices.Clone(hangupLegs)
	mutex.Unlock()
	if !slices.Contains(cmds, "uuid_setvar leg-b cc_release_count 2") ||
		!slices.Contains(cmds, "uuid_setvar leg-b cc_release_requested true") {
		t.Fatalf("release commands missing: %q", cmds)
	}
	if !slices.Contains(legs, "leg-a") || slices.Contains(legs, "leg-b") {
		t.Fatalf("released legs = %v, want only leg-a", legs)
	}

	// A hangup failure on a still-active agent leg must roll back the release
	// markers (restore the old count and clear the requested flag).
	mutex.Lock()
	failHangup = true
	apiCommands = nil
	hangupLegs = nil
	mutex.Unlock()
	if _, err := svc.ReleaseDevice(ctx, "example.com", "1001"); err == nil {
		t.Fatal("hangup failure was not returned")
	}
	mutex.Lock()
	cmds = slices.Clone(apiCommands)
	failHangup = false
	mutex.Unlock()
	if !slices.Contains(cmds, "uuid_setvar leg-b cc_release_count 1") ||
		!slices.Contains(cmds, "uuid_setvar leg-b cc_release_requested") {
		t.Fatalf("release rollback missing: %q", cmds)
	}

	mutex.Lock()
	replies["uuid_getvar leg-b cc_release_supported"] = "false"
	mutex.Unlock()
	if _, err := svc.ReleaseDevice(ctx, "example.com", "1001"); !errors.Is(err, ErrReleaseUnsupported) {
		t.Fatalf("unsupported error = %v", err)
	}
	mutex.Lock()
	replies["uuid_getvar leg-b cc_release_supported"] = "true"
	replies["uuid_getvar leg-b cc_release_count"] = "3"
	mutex.Unlock()
	if _, err := svc.ReleaseDevice(ctx, "example.com", "1001"); !errors.Is(err, ErrReleaseLimit) {
		t.Fatalf("limit error = %v", err)
	}
}
