package telephony

import (
	"errors"
	"testing"

	"context"
	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/esl/fake"
	"time"
)

func TestDomainRouterNilIsSingleDomain(t *testing.T) {
	var router *DomainRouter
	nodes, ok := router.Nodes("anything.example")
	if !ok || len(nodes) != 0 {
		t.Fatalf("nil router nodes = %v, ok=%v", nodes, ok)
	}
	if !router.Allowed("anything.example", "fs1") {
		t.Fatal("nil router must allow any node")
	}
}

func TestDomainRouterSingleDomainAllowsEveryNode(t *testing.T) {
	router := NewDomainRouter("default", nil, nil)
	if !router.Allowed("anything.example", "fs1") {
		t.Fatal("single-domain mode must allow any node")
	}
	if router.DefaultDomain() != "default" {
		t.Fatalf("default domain = %q", router.DefaultDomain())
	}
}

func TestDomainRouterStrictRoutes(t *testing.T) {
	router := NewDomainRouter("a.example.com", []DomainRoute{
		{Name: "a.example.com", Nodes: []string{"fs1", "fs2"}},
		{Name: "b.example.com", Nodes: []string{"fs2"}},
	}, []string{"fs1", "fs2", "fs3"})

	if !router.Allowed("a.example.com", "fs1") || !router.Allowed("a.example.com", "fs2") {
		t.Fatal("domain a must allow fs1 and fs2")
	}
	if router.Allowed("a.example.com", "fs3") {
		t.Fatal("domain a must not allow fs3")
	}
	if !router.Allowed("b.example.com", "fs2") || router.Allowed("b.example.com", "fs1") {
		t.Fatal("domain b routing mismatch")
	}
	if _, ok := router.Nodes("unknown.example.com"); ok {
		t.Fatal("unknown domain must not be configured")
	}
}

func TestTransferLegUsesTargetDomain(t *testing.T) {
	ctx := context.Background()
	mgr := NewManager(ctx, testLogger(), ManagerOptions{DefaultDomain: "a.example.com"})
	defer mgr.Close()

	first := eventOnNode("CHANNEL_CREATE", "leg-a", "call-domain", "fs1")
	first.Set("variable_cc_call_uuid", "call-domain")
	first.Set("variable_cc_domain", "a.example.com")
	first.Set("variable_cc_extension", "1001")
	mgr.HandleEvent(first)

	second := eventOnNode("CHANNEL_CREATE", "leg-b", "call-domain", "fs1")
	second.Set("variable_cc_call_uuid", "call-domain")
	second.Set("variable_cc_domain", "a.example.com")
	second.Set("variable_cc_transfer_domain", "b.example.com")
	second.Set("variable_cc_extension", "2001")
	mgr.HandleEvent(second)

	waitFor(t, time.Second, func() bool {
		call, ok := mgr.Get(CallKey{Node: "fs1", ID: "call-domain"})
		if !ok {
			return false
		}
		info := call.Snapshot()
		if info.Domain != "a.example.com" || len(info.LegDetails) != 2 {
			return false
		}
		for _, leg := range info.LegDetails {
			if leg.ID == "leg-b" && leg.Domain != "b.example.com" {
				return false
			}
		}
		return true
	})
	binding, ok := mgr.ExtensionBinding("b.example.com", "2001")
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

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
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

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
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
		return ok && call.Snapshot().ActiveLegs == 1
	})

	router := NewDomainRouter("a.example.com", []DomainRoute{
		{Name: "a.example.com", Nodes: []string{"fs1"}},
		{Name: "b.example.com", Nodes: []string{"fs2"}},
	}, []string{"fs1", "fs2"})
	svc := NewService(mgr, nodes, testLogger(), ServiceOptions{Domains: router})
	err = svc.Transfer(ctx, CallKey{Node: "fs1", ID: "call-cross-domain"}, TransferRequest{
		Target:       "2000",
		TargetDomain: "b.example.com",
		Leg:          "a",
	})
	if !errors.Is(err, ErrCrossNodeTransfer) {
		t.Fatalf("expected ErrCrossNodeTransfer, got %v", err)
	}
}
