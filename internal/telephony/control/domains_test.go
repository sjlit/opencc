package control

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/esl/fake"
)

func TestTransferLegUsesTargetDomain(t *testing.T) {
	ctx := context.Background()
	mgr := NewManager(ctx, testLogger(), ManagerOptions{DefaultDomain: "a.example.com"})
	defer mgr.Close()

	first := eventOnNode("CHANNEL_CREATE", "leg-a", "call-domain", "fs1")
	first.Set("variable_cc_call_id", "call-domain")
	first.Set("variable_cc_domain", "a.example.com")
	first.Set("variable_cc_device_number", "1001")
	mgr.HandleEvent(first)

	second := eventOnNode("CHANNEL_CREATE", "leg-b", "call-domain", "fs1")
	second.Set("variable_cc_call_id", "call-domain")
	second.Set("variable_cc_domain", "a.example.com")
	second.Set("variable_cc_transfer_domain", "b.example.com")
	second.Set("variable_cc_device_number", "2001")
	mgr.HandleEvent(second)

	waitFor(t, time.Second, func() bool {
		call, ok := mgr.Get(CallKey{Node: "fs1", ID: "call-domain"})
		if !ok {
			return false
		}
		info := call.Snapshot()
		if info.Domain != "a.example.com" || len(info.Legs) != 2 {
			return false
		}
		for _, leg := range info.Legs {
			if leg.LegID == "leg-b" && leg.Domain != "b.example.com" {
				return false
			}
		}
		return true
	})
	binding, ok := mgr.DeviceBinding("b.example.com", "2001")
	if !ok || binding.LegID != "leg-b" || binding.CallKey.ID != "call-domain" {
		t.Fatalf("target extension binding = %+v, ok=%v", binding, ok)
	}
}

func TestServiceOriginateRejectsAmbiguousDomainNode(t *testing.T) {
	server1, err := fake.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server1.Close()
	server2, err := fake.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server2.Close()

	ctx := t.Context()
	client1 := esl.NewClient(esl.Options{
		Name: "fs1", Addr: server1.Addr(), Password: "test",
		EventBuffer: 16, WriterPool: 1, CommandTimeout: time.Second, Logger: testLogger(),
	})
	client2 := esl.NewClient(esl.Options{
		Name: "fs2", Addr: server2.Addr(), Password: "test",
		EventBuffer: 16, WriterPool: 1, CommandTimeout: time.Second, Logger: testLogger(),
	})
	nodes := esl.NewNodeManager(16, client1, client2)
	if err := nodes.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer nodes.Close()

	mgr := NewManager(ctx, testLogger())
	defer mgr.Close()
	router := NewDomainRouter("a.example.com", []DomainRoute{
		{Name: "a.example.com", Nodes: []string{"fs1", "fs2"}},
	}, []string{"fs1", "fs2"})
	svc := NewService(mgr, nodes, testLogger(), ServiceOptions{Domains: router})
	_, err = svc.Originate(ctx, OriginateRequest{
		Domain:   "a.example.com",
		Endpoint: "user/1000@a.example.com",
	})
	if !errors.Is(err, ErrNodeAmbiguous) {
		t.Fatalf("expected ErrNodeAmbiguous, got %v", err)
	}
}

func TestServiceRejectsCrossNodeTransfer(t *testing.T) {
	server1, err := fake.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server1.Close()
	server2, err := fake.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server2.Close()

	ctx := t.Context()
	client1 := esl.NewClient(esl.Options{
		Name: "fs1", Addr: server1.Addr(), Password: "test",
		EventBuffer: 16, WriterPool: 1, CommandTimeout: time.Second, Logger: testLogger(),
	})
	client2 := esl.NewClient(esl.Options{
		Name: "fs2", Addr: server2.Addr(), Password: "test",
		EventBuffer: 16, WriterPool: 1, CommandTimeout: time.Second, Logger: testLogger(),
	})
	nodes := esl.NewNodeManager(16, client1, client2)
	if err := nodes.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer nodes.Close()

	mgr := NewManager(ctx, testLogger(), ManagerOptions{DefaultDomain: "a.example.com"})
	defer mgr.Close()
	event := eventOnNode("CHANNEL_CREATE", "leg-a", "call-cross-domain", "fs1")
	event.Set("variable_cc_domain", "a.example.com")
	mgr.HandleEvent(event)
	waitFor(t, time.Second, func() bool {
		call, ok := mgr.Get(CallKey{Node: "fs1", ID: "call-cross-domain"})
		return ok && call.Snapshot().ActiveLegCount == 1
	})

	router := NewDomainRouter("a.example.com", []DomainRoute{
		{Name: "a.example.com", Nodes: []string{"fs1"}},
		{Name: "b.example.com", Nodes: []string{"fs2"}},
	}, []string{"fs1", "fs2"})
	svc := NewService(mgr, nodes, testLogger(), ServiceOptions{Domains: router})
	_, err = svc.Transfer(ctx, CallKey{Node: "fs1", ID: "call-cross-domain"}, TransferRequest{
		Target:       "2000",
		TargetDomain: "b.example.com",
		TransferMode: "dialplan",
		SourceLegID:  "leg-a",
	})
	if !errors.Is(err, ErrCrossDomainTransfer) {
		t.Fatalf("expected ErrCrossDomainTransfer, got %v", err)
	}
}
