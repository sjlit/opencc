package telephony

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

func TestExtensionInfoContainsAgentState(t *testing.T) {
	ctx := t.Context()
	mgr := NewManager(ctx, testLogger())
	defer mgr.Close()
	if _, err := mgr.Devices().Login(testDomain, "1001"); err != nil {
		t.Fatal(err)
	}
	svc := NewService(mgr, nil, testLogger())
	info, err := svc.Extension(ctx, testDomain, "1001")
	if err != nil {
		t.Fatal(err)
	}
	if info.Agent == nil || info.Agent.State != AgentAvailable {
		t.Fatalf("extension agent state missing: %+v", info)
	}
}
