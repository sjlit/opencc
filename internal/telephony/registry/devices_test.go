package registry

import (
	"errors"
	"testing"
	"time"
)

const testDomain = "example.com"

func TestDeviceAgentLifecycleAndWrapUp(t *testing.T) {
	reg := NewDeviceRegistry()
	const userID = 101
	info, err := reg.AgentLogin(testDomain, userID, "1001")
	if err != nil {
		t.Fatal(err)
	}
	if info.ACDState != AcdStateAvailable || !reg.AgentAvailable(testDomain, userID, "") {
		t.Fatalf("unexpected login state: %+v", info)
	}

	key := CallKey{Node: "fs1", ID: "acd-call-1"}
	if _, err := reg.TryAcquireForACD(testDomain, userID, AcquireRequest{
		QueueName: "support",
		CallKey:   key,
		WrapUp:    30 * time.Millisecond,
	}); err != nil {
		t.Fatal(err)
	}
	if reg.AgentAvailable(testDomain, userID, "") {
		t.Fatal("offered agent must not be available")
	}
	if _, err := reg.TryAcquireForACD(testDomain, userID, AcquireRequest{
		QueueName: "support",
		CallKey:   CallKey{Node: "fs1", ID: "acd-call-2"},
	}); !errors.Is(err, ErrAgentBusy) {
		t.Fatalf("expected agent busy, got %v", err)
	}

	reg.MarkConnected(testDomain, userID, key)
	info, ok := reg.AgentInfo(testDomain, userID)
	if !ok || info.Assignment == nil || info.Assignment.ConnectedAt == nil {
		t.Fatalf("expected connected assignment: %+v", info)
	}
	if info.Stats.Answered != 1 {
		t.Fatalf("answered = %d", info.Stats.Answered)
	}

	reg.ReleaseCall(key)
	info, ok = reg.AgentInfo(testDomain, userID)
	if !ok || info.ACDState != AcdStateWrapUp {
		t.Fatalf("expected wrap_up after call close: %+v", info)
	}
	if _, err := reg.TryAcquireForACD(testDomain, userID, AcquireRequest{
		QueueName: "support",
		CallKey:   CallKey{Node: "fs1", ID: "acd-call-3"},
	}); !errors.Is(err, ErrAgentWrapUp) {
		t.Fatalf("expected wrap_up error, got %v", err)
	}

	time.Sleep(60 * time.Millisecond)
	if !reg.AgentAvailable(testDomain, userID, "") {
		t.Fatal("agent should be available after wrap-up")
	}
	if info, ok := reg.AgentInfo(testDomain, userID); !ok || info.ACDState != AcdStateAvailable {
		t.Fatalf("unexpected state after wrap-up: %+v", info)
	}
}

func TestAgentAvailabilityRequiresRegistration(t *testing.T) {
	reg := NewDeviceRegistry()
	const userID = 101
	reg.SetRequireRegistration(true)
	if _, err := reg.AgentLogin(testDomain, userID, "1001"); err != nil {
		t.Fatal(err)
	}
	if reg.AgentAvailable(testDomain, userID, "") {
		t.Fatal("unregistered agent must not be available")
	}
	if _, err := reg.TryAcquireForACD(testDomain, userID, AcquireRequest{
		QueueName: "support",
		CallKey:   CallKey{Node: "fs1", ID: "acd-call"},
	}); !errors.Is(err, ErrAgentNotRegistered) {
		t.Fatalf("expected not registered, got %v", err)
	}

	expires := time.Now().Add(time.Minute)
	reg.SetRegistration(testDomain, "1001", Registration{
		Registrar: "kamailio-1",
		Contact:   "sip:1001@203.0.113.10:5060",
		ExpiresAt: &expires,
	})
	if !reg.AgentAvailable(testDomain, userID, "") {
		t.Fatal("registered agent should be available")
	}
	info, ok := reg.AgentInfo(testDomain, userID)
	if !ok || !info.Registered || info.Registrar != "kamailio-1" {
		t.Fatalf("unexpected agent registration info: %+v", info)
	}

	past := time.Now().Add(-time.Second)
	reg.SetRegistration(testDomain, "1001", Registration{
		Registrar: "kamailio-1",
		ExpiresAt: &past,
	})
	if reg.AgentAvailable(testDomain, userID, "") {
		t.Fatal("expired registration must not be available")
	}
	if removed := reg.SweepExpiredRegistrations(time.Now()); removed != 1 {
		t.Fatalf("removed = %d, want 1", removed)
	}
}

func TestDirectReservationBlocksACDAndLogout(t *testing.T) {
	reg := NewDeviceRegistry()
	const userID = 101
	if _, err := reg.AgentLogin(testDomain, userID, "1001"); err != nil {
		t.Fatal(err)
	}
	if err := reg.TryReserve(testDomain, "1001", "direct-call", "fs1"); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.TryAcquireForACD(testDomain, userID, AcquireRequest{
		QueueName: "support",
		CallKey:   CallKey{Node: "fs1", ID: "acd-call"},
	}); !errors.Is(err, ErrDeviceBusy) {
		t.Fatalf("expected device busy, got %v", err)
	}
	if _, err := reg.AgentPause(testDomain, userID, "break"); !errors.Is(err, ErrUserBusy) {
		t.Fatalf("expected pause busy, got %v", err)
	}
	if _, err := reg.AgentLogout(testDomain, userID); !errors.Is(err, ErrUserBusy) {
		t.Fatalf("expected logout busy, got %v", err)
	}

	reg.ReleaseReservation(testDomain, "1001", "direct-call")
	if _, err := reg.TryAcquireForACD(testDomain, userID, AcquireRequest{
		QueueName: "support",
		CallKey:   CallKey{Node: "fs1", ID: "acd-call"},
	}); err != nil {
		t.Fatalf("agent should be acquirable after direct reservation: %v", err)
	}
	reg.ReleaseOffer(testDomain, userID, CallKey{Node: "fs1", ID: "acd-call"}, 10*time.Millisecond, true)
	if _, err := reg.AgentPause(testDomain, userID, "break"); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.TryAcquireForACD(testDomain, userID, AcquireRequest{
		QueueName: "support",
		CallKey:   CallKey{Node: "fs1", ID: "acd-call-2"},
	}); !errors.Is(err, ErrAgentPaused) {
		t.Fatalf("expected paused, got %v", err)
	}
	if _, err := reg.AgentResume(testDomain, userID); err != nil {
		t.Fatal(err)
	}
}
