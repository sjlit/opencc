package registry

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestDirectRegistrationIsNodeBound(t *testing.T) {
	reg := NewDeviceRegistry()
	reg.SetRequireRegistration(true)
	if _, err := reg.AgentLogin(testDomain, 101, "1001"); err != nil {
		t.Fatal(err)
	}
	expires := time.Now().Add(time.Minute)
	reg.SetRegistration(testDomain, "1001", Registration{
		Registrar: "fs2",
		ExpiresAt: &expires,
	})
	if reg.AgentAvailable(testDomain, 101, "fs1") {
		t.Fatal("direct registration on fs2 must not be available for fs1")
	}
	if !reg.AgentAvailable(testDomain, 101, "fs2") {
		t.Fatal("direct registration on fs2 should be available for fs2")
	}
	if _, err := reg.TryAcquireForACD(testDomain, 101, AcquireRequest{
		QueueName: "support",
		CallKey:   CallKey{Node: "fs1", ID: "call-1"},
	}); !errors.Is(err, ErrAgentNodeMismatch) {
		t.Fatalf("expected node mismatch, got %v", err)
	}
	if _, err := reg.TryAcquireForACD(testDomain, 101, AcquireRequest{
		QueueName: "support",
		CallKey:   CallKey{Node: "fs2", ID: "call-2"},
	}); err != nil {
		t.Fatalf("fs2 acquire failed: %v", err)
	}
}

func TestEdgeModeACDWithKamailioRegistrar(t *testing.T) {
	reg := NewDeviceRegistry()
	reg.SetEdgeMode(true)
	reg.SetRegistrationAuthority(RegistrationSourceEdge)
	reg.SetRequireRegistration(true)
	if _, err := reg.AgentLogin(testDomain, 101, "1001"); err != nil {
		t.Fatal(err)
	}

	// FS events are no longer authoritative while the edge owns registration.
	expires := time.Now().Add(time.Minute)
	reg.SetRegistration(testDomain, "1001", Registration{
		Source:    RegistrationSourceFS,
		Registrar: "fs1",
		ExpiresAt: &expires,
	})
	if _, ok := reg.Registration(testDomain, "1001"); ok {
		t.Fatal("fs registration must be ignored when edge is authoritative")
	}

	applied, err := reg.ApplyRegistration(context.Background(), testDomain, "1001", Registration{
		Source:    RegistrationSourceEdge,
		Registrar: "kamailio-1",
		Contact:   "sip:1001@203.0.113.10:5060",
		ExpiresAt: &expires,
	})
	if err != nil || !applied {
		t.Fatalf("edge apply = %v, %v", applied, err)
	}
	got, ok := reg.Registration(testDomain, "1001")
	if !ok || got.Source != RegistrationSourceEdge || got.Scope != "kamailio-1" || got.Node != "" {
		t.Fatalf("unexpected edge registration: %+v ok=%v", got, ok)
	}
	if !reg.AgentAvailable(testDomain, 101, "fs1") {
		t.Fatal("edge registration must be reachable from fs1 regardless of registrar name")
	}
	if _, err := reg.TryAcquireForACD(testDomain, 101, AcquireRequest{
		QueueName: "support",
		CallKey:   CallKey{Node: "fs1", ID: "call-1"},
	}); err != nil {
		t.Fatalf("edge-mode ACD acquire failed: %v", err)
	}
}

func TestEdgeRegistrationSurvivesNodeCleanup(t *testing.T) {
	reg := NewDeviceRegistry()
	expires := time.Now().Add(time.Hour)
	reg.SetRegistration(testDomain, "1001", Registration{Source: RegistrationSourceFS, Registrar: "fs1", ExpiresAt: &expires})
	if _, err := reg.ApplyRegistration(context.Background(), testDomain, "1002", Registration{
		Source: RegistrationSourceEdge, Registrar: "kamailio-1", ExpiresAt: &expires,
	}); err != nil {
		t.Fatal(err)
	}
	reg.ClearNodeRegistrations("fs1")
	if _, ok := reg.Registration(testDomain, "1001"); ok {
		t.Fatal("fs1 registration should be cleared")
	}
	if _, ok := reg.Registration(testDomain, "1002"); !ok {
		t.Fatal("edge registration must survive FS node cleanup")
	}
}
