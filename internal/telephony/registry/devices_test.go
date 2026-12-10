package registry

import (
	"errors"
	"testing"
	"time"
)

func TestDeviceAgentLifecycleAndWrapUp(t *testing.T) {
	reg := NewExtensionRegistry()
	info, err := reg.Login(testDomain, "1001")
	if err != nil {
		t.Fatal(err)
	}
	if info.State != AgentAvailable || !reg.AgentAvailable(testDomain, "1001") {
		t.Fatalf("unexpected login state: %+v", info)
	}

	key := CallKey{Node: "fs1", ID: "acd-call-1"}
	if _, err := reg.TryAcquireForACD(testDomain, "1001", AcquireRequest{
		Queue:   "support",
		CallKey: key,
		WrapUp:  30 * time.Millisecond,
	}); err != nil {
		t.Fatal(err)
	}
	if reg.AgentAvailable(testDomain, "1001") {
		t.Fatal("offered agent must not be available")
	}
	if _, err := reg.TryAcquireForACD(testDomain, "1001", AcquireRequest{
		Queue:   "support",
		CallKey: CallKey{Node: "fs1", ID: "acd-call-2"},
	}); !errors.Is(err, ErrAgentBusy) {
		t.Fatalf("expected agent busy, got %v", err)
	}

	reg.MarkConnected(testDomain, "1001", key)
	info, ok := reg.AgentInfo(testDomain, "1001")
	if !ok || info.Assignment == nil || info.Assignment.ConnectedAt == nil {
		t.Fatalf("expected connected assignment: %+v", info)
	}
	if info.Stats.Answered != 1 {
		t.Fatalf("answered = %d", info.Stats.Answered)
	}

	reg.ReleaseCall(key)
	info, ok = reg.AgentInfo(testDomain, "1001")
	if !ok || info.State != AgentWrapUp {
		t.Fatalf("expected wrap_up after call close: %+v", info)
	}
	if _, err := reg.TryAcquireForACD(testDomain, "1001", AcquireRequest{
		Queue:   "support",
		CallKey: CallKey{Node: "fs1", ID: "acd-call-3"},
	}); !errors.Is(err, ErrAgentWrapUp) {
		t.Fatalf("expected wrap_up error, got %v", err)
	}

	time.Sleep(60 * time.Millisecond)
	if !reg.AgentAvailable(testDomain, "1001") {
		t.Fatal("agent should be available after wrap-up")
	}
	if info, ok := reg.AgentInfo(testDomain, "1001"); !ok || info.State != AgentAvailable {
		t.Fatalf("unexpected state after wrap-up: %+v", info)
	}
}

func TestAgentAvailabilityRequiresRegistration(t *testing.T) {
	reg := NewExtensionRegistry()
	reg.SetRequireRegistration(true)
	if _, err := reg.Login(testDomain, "1001"); err != nil {
		t.Fatal(err)
	}
	if reg.AgentAvailable(testDomain, "1001") {
		t.Fatal("unregistered agent must not be available")
	}
	if _, err := reg.TryAcquireForACD(testDomain, "1001", AcquireRequest{
		Queue:   "support",
		CallKey: CallKey{Node: "fs1", ID: "acd-call"},
	}); !errors.Is(err, ErrAgentNotRegistered) {
		t.Fatalf("expected not registered, got %v", err)
	}

	expires := time.Now().Add(time.Minute)
	reg.SetRegistration(testDomain, "1001", Registration{
		Node:      "kamailio-1",
		Contact:   "sip:1001@203.0.113.10:5060",
		ExpiresAt: &expires,
	})
	if !reg.AgentAvailable(testDomain, "1001") {
		t.Fatal("registered agent should be available")
	}
	info, ok := reg.AgentInfo(testDomain, "1001")
	if !ok || !info.Registered || info.Registrar != "kamailio-1" {
		t.Fatalf("unexpected agent registration info: %+v", info)
	}

	past := time.Now().Add(-time.Second)
	reg.SetRegistration(testDomain, "1001", Registration{
		Node:      "kamailio-1",
		ExpiresAt: &past,
	})
	if reg.AgentAvailable(testDomain, "1001") {
		t.Fatal("expired registration must not be available")
	}
	if removed := reg.SweepExpiredRegistrations(time.Now()); removed != 1 {
		t.Fatalf("removed = %d, want 1", removed)
	}
}

func TestDirectReservationBlocksACDAndLogout(t *testing.T) {
	reg := NewExtensionRegistry()
	if _, err := reg.Login(testDomain, "1001"); err != nil {
		t.Fatal(err)
	}
	if err := reg.TryReserve(testDomain, "1001", "direct-call", "fs1"); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.TryAcquireForACD(testDomain, "1001", AcquireRequest{
		Queue:   "support",
		CallKey: CallKey{Node: "fs1", ID: "acd-call"},
	}); !errors.Is(err, ErrExtensionBusy) {
		t.Fatalf("expected extension busy, got %v", err)
	}
	if _, err := reg.Pause(testDomain, "1001", "break"); !errors.Is(err, ErrAgentBusy) {
		t.Fatalf("expected pause busy, got %v", err)
	}
	if _, err := reg.Logout(testDomain, "1001"); !errors.Is(err, ErrAgentBusy) {
		t.Fatalf("expected logout busy, got %v", err)
	}

	reg.ReleaseReservation(testDomain, "1001", "direct-call")
	if _, err := reg.TryAcquireForACD(testDomain, "1001", AcquireRequest{
		Queue:   "support",
		CallKey: CallKey{Node: "fs1", ID: "acd-call"},
	}); err != nil {
		t.Fatalf("agent should be acquirable after direct reservation: %v", err)
	}
	reg.ReleaseOffer(testDomain, "1001", CallKey{Node: "fs1", ID: "acd-call"}, 10*time.Millisecond, true)
	if _, err := reg.Pause(testDomain, "1001", "break"); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.TryAcquireForACD(testDomain, "1001", AcquireRequest{
		Queue:   "support",
		CallKey: CallKey{Node: "fs1", ID: "acd-call-2"},
	}); !errors.Is(err, ErrAgentPaused) {
		t.Fatalf("expected paused, got %v", err)
	}
	if _, err := reg.Resume(testDomain, "1001"); err != nil {
		t.Fatal(err)
	}
}
