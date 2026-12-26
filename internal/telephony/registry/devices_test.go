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

func TestReleaseOfferCooldownAndMissedAreIndependent(t *testing.T) {
	reg := NewDeviceRegistry()
	const userID = 101
	if _, err := reg.AgentLogin(testDomain, userID, "1001"); err != nil {
		t.Fatal(err)
	}
	key := CallKey{Node: "fs1", ID: "acd-call-1"}
	if _, err := reg.TryAcquireForACD(testDomain, userID, AcquireRequest{QueueName: "support", CallKey: key}); err != nil {
		t.Fatal(err)
	}
	// Cooldown without missed: no Missed increment, but the agent is in
	// cooldown until nextEligibleAt and idleSince points at that moment.
	reg.ReleaseOffer(testDomain, userID, key, 50*time.Millisecond, false)
	info, ok := reg.AgentInfo(testDomain, userID)
	if !ok {
		t.Fatal("agent info missing")
	}
	if info.Stats.Missed != 0 {
		t.Fatalf("missed = %d, want 0", info.Stats.Missed)
	}
	if info.NextEligibleAt == nil || !info.NextEligibleAt.After(time.Now()) {
		t.Fatalf("next eligible = %v, want future", info.NextEligibleAt)
	}
	if info.IdleSince == nil || !info.IdleSince.Equal(*info.NextEligibleAt) {
		t.Fatalf("idle since = %v, want %v", info.IdleSince, info.NextEligibleAt)
	}
	if reg.AgentAvailable(testDomain, userID, "") {
		t.Fatal("agent in cooldown must not be available")
	}

	time.Sleep(70 * time.Millisecond)
	key2 := CallKey{Node: "fs1", ID: "acd-call-2"}
	if _, err := reg.TryAcquireForACD(testDomain, userID, AcquireRequest{QueueName: "support", CallKey: key2}); err != nil {
		t.Fatal(err)
	}
	reg.ReleaseOffer(testDomain, userID, key2, 50*time.Millisecond, true)
	info, ok = reg.AgentInfo(testDomain, userID)
	if !ok || info.Stats.Missed != 1 {
		t.Fatalf("missed = %d, want 1 (info ok=%v)", info.Stats.Missed, ok)
	}
	if info.IdleSince == nil || info.NextEligibleAt == nil || !info.IdleSince.Equal(*info.NextEligibleAt) {
		t.Fatalf("idle since = %v next eligible = %v, want equal", info.IdleSince, info.NextEligibleAt)
	}
}

func TestAnsweredAgentIsNotCountedAsMissed(t *testing.T) {
	reg := NewDeviceRegistry()
	const userID = 101
	if _, err := reg.AgentLogin(testDomain, userID, "1001"); err != nil {
		t.Fatal(err)
	}
	bindLeg := func(key CallKey, leg string) {
		t.Helper()
		if err := reg.Bind(DeviceBinding{
			DeviceNumber: "1001",
			Domain:       testDomain,
			CallKey:      key,
			LegID:        leg,
			LegRole:      "agent",
			StartedAt:    time.Now(),
		}); err != nil {
			t.Fatal(err)
		}
	}

	// Answered then leg released: not missed.
	key := CallKey{Node: "fs1", ID: "acd-call-1"}
	if _, err := reg.TryAcquireForACD(testDomain, userID, AcquireRequest{
		QueueName: "support", CallKey: key, RetryDelay: 40 * time.Millisecond,
	}); err != nil {
		t.Fatal(err)
	}
	bindLeg(key, "agent-leg-1")
	reg.MarkLegAnswered("fs1", "agent-leg-1")
	reg.ReleaseLeg(LegKey{Node: "fs1", ID: "agent-leg-1"})
	info, ok := reg.AgentInfo(testDomain, userID)
	if !ok || info.Stats.Missed != 0 {
		t.Fatalf("answered agent missed = %d, want 0", info.Stats.Missed)
	}
	if info.Assignment != nil {
		t.Fatalf("assignment should be cleared: %+v", info.Assignment)
	}

	// Rung but never answered, leg released by FS-side timeout: missed + cooldown.
	key2 := CallKey{Node: "fs1", ID: "acd-call-2"}
	if _, err := reg.TryAcquireForACD(testDomain, userID, AcquireRequest{
		QueueName: "support", CallKey: key2, RetryDelay: 40 * time.Millisecond,
	}); err != nil {
		t.Fatal(err)
	}
	bindLeg(key2, "agent-leg-2")
	reg.ReleaseLeg(LegKey{Node: "fs1", ID: "agent-leg-2"})
	info, ok = reg.AgentInfo(testDomain, userID)
	if !ok || info.Stats.Missed != 1 {
		t.Fatalf("unanswered agent missed = %d, want 1", info.Stats.Missed)
	}
	if info.NextEligibleAt == nil || !info.NextEligibleAt.After(time.Now()) {
		t.Fatalf("next eligible = %v, want future (retry delay cooldown)", info.NextEligibleAt)
	}
}

func TestIdleSinceFollowsStateTransitions(t *testing.T) {
	reg := NewDeviceRegistry()
	const userID = 101
	loginStart := time.Now()
	if _, err := reg.AgentLogin(testDomain, userID, "1001"); err != nil {
		t.Fatal(err)
	}
	info, ok := reg.AgentInfo(testDomain, userID)
	if !ok || info.IdleSince == nil || info.IdleSince.Before(loginStart) {
		t.Fatalf("idle since after login = %v, want >= %v", info.IdleSince, loginStart)
	}
	if _, err := reg.AgentPause(testDomain, userID, "break"); err != nil {
		t.Fatal(err)
	}
	if info, ok := reg.AgentInfo(testDomain, userID); !ok || info.IdleSince != nil {
		t.Fatalf("idle since while paused = %v, want nil", info.IdleSince)
	}
	if _, err := reg.AgentResume(testDomain, userID); err != nil {
		t.Fatal(err)
	}
	info, ok = reg.AgentInfo(testDomain, userID)
	if !ok || info.IdleSince == nil {
		t.Fatalf("idle since after resume = %v, want set", info.IdleSince)
	}
	first := *info.IdleSince
	if _, err := reg.AgentResume(testDomain, userID); err != nil {
		t.Fatal(err)
	}
	if info, ok := reg.AgentInfo(testDomain, userID); !ok || info.IdleSince == nil || !info.IdleSince.Equal(first) {
		t.Fatalf("repeated resume reset idle since: %v, want %v", info.IdleSince, first)
	}

	key := CallKey{Node: "fs1", ID: "acd-call-1"}
	if _, err := reg.TryAcquireForACD(testDomain, userID, AcquireRequest{
		QueueName: "support", CallKey: key, WrapUp: 40 * time.Millisecond,
	}); err != nil {
		t.Fatal(err)
	}
	if info, ok := reg.AgentInfo(testDomain, userID); !ok || info.IdleSince != nil {
		t.Fatalf("idle since during assignment = %v, want nil", info.IdleSince)
	}
	reg.MarkConnected(testDomain, userID, key)
	reg.ReleaseCall(key)
	info, ok = reg.AgentInfo(testDomain, userID)
	if !ok || info.WrapUpUntil == nil || info.IdleSince == nil || !info.IdleSince.Equal(*info.WrapUpUntil) {
		t.Fatalf("idle since after wrap-up call = %v, want wrapUpUntil %v", info.IdleSince, info.WrapUpUntil)
	}
	time.Sleep(60 * time.Millisecond)
	if _, err := reg.AgentLogout(testDomain, userID); err != nil {
		t.Fatal(err)
	}
	if info, ok := reg.AgentInfo(testDomain, userID); !ok || info.IdleSince != nil {
		t.Fatalf("idle since after logout = %v, want nil", info.IdleSince)
	}
}

func TestDisableAgentACDBlocksAcquire(t *testing.T) {
	reg := NewDeviceRegistry()
	const userID = 101
	if _, err := reg.AgentLogin(testDomain, userID, "1001"); err != nil {
		t.Fatal(err)
	}
	if !reg.DisableAgentACD(testDomain, userID) {
		t.Fatal("disable should succeed with no assignment")
	}
	if reg.AgentAvailable(testDomain, userID, "") {
		t.Fatal("disabled agent must not be available")
	}
	if _, err := reg.TryAcquireForACD(testDomain, userID, AcquireRequest{
		QueueName: "support", CallKey: CallKey{Node: "fs1", ID: "acd-call-1"},
	}); !errors.Is(err, ErrAgentNotLoggedIn) {
		t.Fatalf("expected not-logged-in error, got %v", err)
	}
	reg.RestoreAgentACD(testDomain, userID)
	if !reg.AgentAvailable(testDomain, userID, "") {
		t.Fatal("restored agent should be available")
	}
	key := CallKey{Node: "fs1", ID: "acd-call-2"}
	if _, err := reg.TryAcquireForACD(testDomain, userID, AcquireRequest{QueueName: "support", CallKey: key}); err != nil {
		t.Fatal(err)
	}
	if reg.DisableAgentACD(testDomain, userID) {
		t.Fatal("disable must fail while an assignment is active")
	}
	reg.ReleaseOffer(testDomain, userID, key, 0, false)
	if !reg.DisableAgentACD(testDomain, userID) {
		t.Fatal("disable should succeed after offer released")
	}
}

func TestFinishWrapUpEndsWrapUpEarlyAndKeepsLastCall(t *testing.T) {
	reg := NewDeviceRegistry()
	const userID = 202
	if _, err := reg.AgentLogin(testDomain, userID, "1002"); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.FinishWrapUp(testDomain, userID); !errors.Is(err, ErrAgentNotInWrapUp) {
		t.Fatalf("idle agent finish error = %v, want ErrAgentNotInWrapUp", err)
	}

	key := CallKey{Node: "fs1", ID: "acd-call-9"}
	view, err := reg.TryAcquireForACD(testDomain, userID, AcquireRequest{
		QueueName: "support", CallKey: key, WrapUp: time.Hour,
		Caller: "13800138000", Callee: "9999", Direction: "inbound", EnqueuedAt: time.Now().Add(-15 * time.Second),
	})
	if err != nil {
		t.Fatal(err)
	}
	// The assignment carries what the agent needs for a screen-pop.
	assignment := view.Assignment
	if assignment == nil || assignment.Caller != "13800138000" || assignment.Callee != "9999" ||
		assignment.Direction != "inbound" || assignment.EnqueuedAt == nil || assignment.WaitSeconds < 14 {
		t.Fatalf("assignment screen-pop info = %+v", assignment)
	}

	reg.MarkConnected(testDomain, userID, key)
	reg.ReleaseCall(key)
	view, ok := reg.AgentInfo(testDomain, userID)
	if !ok || view.ACDState != AcdStateWrapUp || view.WrapUpCallID != "acd-call-9" || view.WrapUpQueueName != "support" ||
		view.LastCallID != "acd-call-9" || view.LastCallNode != "fs1" || view.LastQueueName != "support" {
		t.Fatalf("wrap-up view = %+v", view)
	}
	if reg.AgentAvailable(testDomain, userID, "") {
		t.Fatal("agent in wrap-up must not be available")
	}

	view, err = reg.FinishWrapUp(testDomain, userID)
	if err != nil {
		t.Fatal(err)
	}
	if view.ACDState != AcdStateAvailable || view.WrapUpCallID != "" || view.WrapUpUntil != nil {
		t.Fatalf("view after finishing wrap-up = %+v", view)
	}
	if !reg.AgentAvailable(testDomain, userID, "") {
		t.Fatal("agent must be available after finishing wrap-up")
	}
	// The finished call stays referenceable so a disposition can still be filed.
	if view.LastCallID != "acd-call-9" || view.LastQueueName != "support" {
		t.Fatalf("last call after wrap-up = %+v", view)
	}
	if _, err := reg.FinishWrapUp(testDomain, userID); !errors.Is(err, ErrAgentNotInWrapUp) {
		t.Fatalf("second finish error = %v, want ErrAgentNotInWrapUp", err)
	}
}

func TestAssignmentWaitSecondsFrozenAtOffer(t *testing.T) {
	reg := NewDeviceRegistry()
	const userID = 203
	if _, err := reg.AgentLogin(testDomain, userID, "1003"); err != nil {
		t.Fatal(err)
	}
	key := CallKey{Node: "fs1", ID: "acd-call-wait-frozen"}
	view, err := reg.TryAcquireForACD(testDomain, userID, AcquireRequest{
		QueueName: "support", CallKey: key, WrapUp: time.Minute,
		EnqueuedAt: time.Now().Add(-10 * time.Second),
	})
	if err != nil {
		t.Fatal(err)
	}
	initial := view.Assignment.WaitSeconds
	if initial < 10 {
		t.Fatalf("initial wait_seconds = %d, want >= 10", initial)
	}
	time.Sleep(1200 * time.Millisecond)
	later, ok := reg.AgentInfo(testDomain, userID)
	if !ok || later.Assignment == nil {
		t.Fatalf("agent info = %+v, ok=%v", later, ok)
	}
	if later.Assignment.WaitSeconds != initial {
		t.Fatalf("wait_seconds changed from %d to %d after offer", initial, later.Assignment.WaitSeconds)
	}
}
