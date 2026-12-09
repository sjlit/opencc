package registry

import (
	"errors"
	"testing"
	"time"
)

const testDomain = "example.com"

func TestExtensionRegistryOneActiveCall(t *testing.T) {
	reg := NewExtensionRegistry()
	binding := ExtensionBinding{
		Extension: "1001",
		Domain:    testDomain,
		CallKey:   CallKey{Node: "fs1", ID: "call-1"},
		LegID:     "leg-1",
		Role:      "agent",
		StartedAt: time.Now(),
	}
	if err := reg.Bind(binding); err != nil {
		t.Fatal(err)
	}
	if !reg.Busy(testDomain, "1001") {
		t.Fatal("extension should be busy")
	}

	binding.CallKey = CallKey{Node: "fs1", ID: "call-2"}
	binding.LegID = "leg-2"
	if err := reg.Bind(binding); !errors.Is(err, ErrExtensionBusy) {
		t.Fatalf("expected busy, got %v", err)
	}

	reg.ReleaseLeg(LegKey{Node: "fs1", ID: "leg-1"})
	if reg.Busy(testDomain, "1001") {
		t.Fatal("extension should be released")
	}
	if _, ok := reg.Get(testDomain, "1001"); ok {
		t.Fatal("binding should be gone")
	}
}

func TestExtensionRegistrySeparatesDomains(t *testing.T) {
	reg := NewExtensionRegistry()
	for _, domain := range []string{"a.example.com", "b.example.com"} {
		if err := reg.Bind(ExtensionBinding{
			Extension: "1001",
			Domain:    domain,
			CallKey:   CallKey{Node: "fs1", ID: "call-" + domain},
			LegID:     "leg-" + domain,
		}); err != nil {
			t.Fatalf("bind %s: %v", domain, err)
		}
	}
	for _, domain := range []string{"a.example.com", "b.example.com"} {
		binding, ok := reg.Get(domain, "1001")
		if !ok || binding.Domain != domain {
			t.Fatalf("domain %s binding = %+v, ok=%v", domain, binding, ok)
		}
	}
	reg.ReleaseCall(CallKey{Node: "fs1", ID: "call-a.example.com"})
	if reg.Busy("a.example.com", "1001") {
		t.Fatal("a.example.com should be released")
	}
	if !reg.Busy("b.example.com", "1001") {
		t.Fatal("b.example.com must remain busy")
	}
}

func TestExtensionRegistryReleaseCall(t *testing.T) {
	reg := NewExtensionRegistry()
	key := CallKey{Node: "fs1", ID: "call-1"}
	for _, item := range []struct {
		extension string
		leg       string
	}{
		{"1001", "leg-a"},
		{"1002", "leg-b"},
	} {
		if err := reg.Bind(ExtensionBinding{
			Extension: item.extension,
			Domain:    testDomain,
			CallKey:   key,
			LegID:     item.leg,
		}); err != nil {
			t.Fatal(err)
		}
	}
	reg.ReleaseCall(key)
	if reg.Busy(testDomain, "1001") || reg.Busy(testDomain, "1002") {
		t.Fatal("all bindings should be released")
	}
}

func TestExtensionRegistryKeepsStartTimeOnRebind(t *testing.T) {
	reg := NewExtensionRegistry()
	start := time.Unix(1700000000, 0)
	key := CallKey{Node: "fs1", ID: "call-1"}
	if err := reg.Bind(ExtensionBinding{
		Extension: "1001",
		CallKey:   key,
		LegID:     "leg-a",
		Peer:      "2000",
		Domain:    testDomain,
		StartedAt: start,
	}); err != nil {
		t.Fatal(err)
	}
	if err := reg.Bind(ExtensionBinding{
		Extension: "1001",
		Domain:    testDomain,
		CallKey:   key,
		LegID:     "leg-a",
		StartedAt: start.Add(10 * time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	binding, ok := reg.Get(testDomain, "1001")
	if !ok {
		t.Fatal("binding not found")
	}
	if !binding.StartedAt.Equal(start) || binding.Peer != "2000" || binding.Domain != testDomain {
		t.Fatalf("binding metadata was overwritten: %+v", binding)
	}
}

func TestExtensionRegistryTracksAllLegsOfOneCall(t *testing.T) {
	reg := NewExtensionRegistry()
	key := CallKey{Node: "fs1", ID: "call-1"}
	if err := reg.Bind(ExtensionBinding{Extension: "1001", Domain: testDomain, CallKey: key, LegID: "leg-a"}); err != nil {
		t.Fatal(err)
	}
	if err := reg.Bind(ExtensionBinding{Extension: "1001", Domain: testDomain, CallKey: key, LegID: "leg-b"}); err != nil {
		t.Fatalf("same call second leg should be accepted, got %v", err)
	}
	binding, ok := reg.Get(testDomain, "1001")
	if !ok || len(binding.LegIDs) != 2 || binding.LegID != "leg-a" {
		t.Fatalf("unexpected binding: %+v", binding)
	}

	reg.ReleaseLeg(LegKey{Node: "fs1", ID: "leg-a"})
	if !reg.Busy(testDomain, "1001") {
		t.Fatal("extension must stay busy while another leg is active")
	}
	binding, ok = reg.Get(testDomain, "1001")
	if !ok || binding.LegID != "leg-b" {
		t.Fatalf("expected leg-b as new anchor: %+v", binding)
	}
	reg.ReleaseLeg(LegKey{Node: "fs1", ID: "leg-b"})
	if reg.Busy(testDomain, "1001") {
		t.Fatal("extension should be released after all legs end")
	}
}

func TestExtensionRegistryGetReturnsDetachedLegSet(t *testing.T) {
	reg := NewExtensionRegistry()
	binding := ExtensionBinding{
		Extension: "1001",
		Domain:    testDomain,
		CallKey:   CallKey{Node: "fs1", ID: "call-1"},
		LegID:     "leg-1",
		LegIDs: map[LegKey]struct{}{
			{Node: "fs1", ID: "leg-2"}: {},
		},
	}
	if err := reg.Bind(binding); err != nil {
		t.Fatal(err)
	}
	first, ok := reg.Get(testDomain, "1001")
	if !ok {
		t.Fatal("binding not found")
	}
	if len(first.LegIDs) != 2 {
		t.Fatalf("leg set size = %d", len(first.LegIDs))
	}
	for leg := range first.LegIDs {
		delete(first.LegIDs, leg)
	}
	second, ok := reg.Get(testDomain, "1001")
	if !ok {
		t.Fatal("binding disappeared after caller mutated the result")
	}
	if len(second.LegIDs) != 2 {
		t.Fatalf("registry leg set was mutated: %+v", second.LegIDs)
	}
}

func TestExtensionRegistryReservation(t *testing.T) {
	reg := NewExtensionRegistry()
	if err := reg.TryReserve(testDomain, "1000", "call-1", "fs1"); err != nil {
		t.Fatal(err)
	}
	if !reg.Busy(testDomain, "1000") {
		t.Fatal("reserved extension should be busy")
	}
	if err := reg.TryReserve(testDomain, "1000", "call-2", "fs1"); !errors.Is(err, ErrExtensionBusy) {
		t.Fatalf("expected busy, got %v", err)
	}
	reg.ReleaseReservation(testDomain, "1000", "call-2")
	if !reg.Busy(testDomain, "1000") {
		t.Fatal("releasing a different reservation must not free the extension")
	}
	reg.ReleaseReservation(testDomain, "1000", "call-1")
	if reg.Busy(testDomain, "1000") {
		t.Fatal("reservation should be released")
	}
}

func TestExtensionRegistryBindPrunesExpiredReservation(t *testing.T) {
	reg := NewExtensionRegistry()
	if err := reg.TryReserve(testDomain, "1000", "old-call", "fs1"); err != nil {
		t.Fatal(err)
	}
	key := NewExtensionKey(testDomain, "1000")
	reg.mutex.Lock()
	binding := reg.byExtension[key]
	binding.StartedAt = time.Now().Add(-2 * extensionReservationTTL)
	reg.byExtension[key] = binding
	reg.mutex.Unlock()

	if err := reg.Bind(ExtensionBinding{
		Extension: "1000",
		Domain:    testDomain,
		CallKey:   CallKey{Node: "fs1", ID: "new-call"},
		LegID:     "leg-new",
	}); err != nil {
		t.Fatalf("expired reservation should not block bind: %v", err)
	}
	got, ok := reg.Get(testDomain, "1000")
	if !ok || got.CallKey.ID != "new-call" {
		t.Fatalf("unexpected binding: %+v", got)
	}
}

func TestExtensionRegistryRejectsReservationOnOtherNode(t *testing.T) {
	reg := NewExtensionRegistry()
	if err := reg.TryReserve(testDomain, "1000", "call-1", "fs1"); err != nil {
		t.Fatal(err)
	}
	if err := reg.Bind(ExtensionBinding{
		Extension: "1000",
		Domain:    testDomain,
		CallKey:   CallKey{Node: "fs2", ID: "call-1"},
		LegID:     "leg-1",
	}); !errors.Is(err, ErrExtensionBusy) {
		t.Fatalf("expected busy for reservation on another node, got %v", err)
	}
}

func TestExtensionRegistrySameBindingIsIdempotent(t *testing.T) {
	reg := NewExtensionRegistry()
	binding := ExtensionBinding{
		Extension: "1001",
		Domain:    testDomain,
		CallKey:   CallKey{Node: "fs1", ID: "call-1"},
		LegID:     "leg-1",
	}
	if err := reg.Bind(binding); err != nil {
		t.Fatal(err)
	}
	binding.Role = "agent"
	if err := reg.Bind(binding); err != nil {
		t.Fatalf("rebind failed: %v", err)
	}
	got, ok := reg.Get(testDomain, "1001")
	if !ok || got.Role != "agent" {
		t.Fatalf("unexpected binding: %+v", got)
	}
}

func TestExtensionRegistryGetExpiresReservation(t *testing.T) {
	reg := NewExtensionRegistry()
	if err := reg.TryReserve(testDomain, "1000", "old-call", "fs1"); err != nil {
		t.Fatal(err)
	}
	key := NewExtensionKey(testDomain, "1000")
	reg.mutex.Lock()
	binding := reg.byExtension[key]
	binding.StartedAt = time.Now().Add(-2 * extensionReservationTTL)
	reg.byExtension[key] = binding
	reg.mutex.Unlock()

	if _, ok := reg.Get(testDomain, "1000"); ok {
		t.Fatal("expired reservation must be treated as free")
	}
	if reg.Busy(testDomain, "1000") {
		t.Fatal("expired reservation must not keep extension busy")
	}
	if err := reg.TryReserve(testDomain, "1000", "new-call", "fs1"); err != nil {
		t.Fatalf("reserve after expiry: %v", err)
	}
}

func TestExtensionRegistrySweepExpiredReservations(t *testing.T) {
	reg := NewExtensionRegistry()
	if err := reg.TryReserve(testDomain, "1001", "old-call", "fs1"); err != nil {
		t.Fatal(err)
	}
	key := NewExtensionKey(testDomain, "1001")
	reg.mutex.Lock()
	binding := reg.byExtension[key]
	binding.StartedAt = time.Now().Add(-2 * extensionReservationTTL)
	reg.byExtension[key] = binding
	reg.mutex.Unlock()

	if removed := reg.SweepExpiredReservations(); removed != 1 {
		t.Fatalf("removed = %d, want 1", removed)
	}
	reg.mutex.RLock()
	_, exists := reg.byExtension[key]
	reg.mutex.RUnlock()
	if exists {
		t.Fatal("expired reservation still present after sweep")
	}
}

func TestExtensionRegistryReconcileNodeRegistrations(t *testing.T) {
	reg := NewExtensionRegistry()
	now := time.Now()
	expires := now.Add(time.Hour)
	for _, item := range []struct {
		extension string
		node      string
	}{
		{extension: "1001", node: "fs1"},
		{extension: "1002", node: "fs1"},
		{extension: "1003", node: "fs2"},
	} {
		reg.SetRegistration(testDomain, item.extension, Registration{
			Node:      item.node,
			ExpiresAt: &expires,
		})
	}

	// Make 1001 and 1003 look like they predate the reconciliation query.
	reg.mutex.Lock()
	for _, item := range []struct {
		extension string
		node      string
	}{
		{extension: "1001", node: "fs1"},
		{extension: "1003", node: "fs2"},
	} {
		key := NewExtensionKey(testDomain, item.extension)
		value := reg.registrations[key]
		value.lastSeen = now.Add(-time.Minute)
		reg.registrations[key] = value
	}
	reg.mutex.Unlock()

	seen := map[ExtensionKey]struct{}{
		NewExtensionKey(testDomain, "1002"): {},
	}
	startedAt := time.Now()
	if removed := reg.ReconcileNodeRegistrations("fs1", seen, startedAt); removed != 1 {
		t.Fatalf("removed = %d, want 1", removed)
	}
	if _, ok := reg.Registration(testDomain, "1001"); ok {
		t.Fatal("stale registration 1001 should be removed")
	}
	if _, ok := reg.Registration(testDomain, "1002"); !ok {
		t.Fatal("registration 1002 should be kept")
	}
	if _, ok := reg.Registration(testDomain, "1003"); !ok {
		t.Fatal("registration on another node should be kept")
	}
}

func TestExtensionRegistryReconcileKeepsRegistrationRefreshedDuringQuery(t *testing.T) {
	reg := NewExtensionRegistry()
	expires := time.Now().Add(time.Hour)
	reg.SetRegistration(testDomain, "1001", Registration{
		Node:      "fs1",
		ExpiresAt: &expires,
	})

	startedAt := time.Now()
	// Simulate a live sofia::register arriving after the reconciliation query
	// started but before its result is applied.
	reg.SetRegistration(testDomain, "1001", Registration{
		Node:      "fs1",
		ExpiresAt: &expires,
	})

	if removed := reg.ReconcileNodeRegistrations("fs1", nil, startedAt); removed != 0 {
		t.Fatalf("removed = %d, want 0", removed)
	}
	if _, ok := reg.Registration(testDomain, "1001"); !ok {
		t.Fatal("fresh registration should not be removed")
	}
}

func TestExtensionRegistrySyncDoesNotResurrectUnregistered(t *testing.T) {
	reg := NewExtensionRegistry()
	expires := time.Now().Add(time.Hour)
	reg.SetRegistration(testDomain, "1001", Registration{
		Node:      "fs1",
		ExpiresAt: &expires,
	})

	queryStarted := time.Now()
	reg.ClearRegistration(testDomain, "1001")
	info := Registration{Node: "fs1", ExpiresAt: &expires}
	if applied := reg.SetRegistrationFromSync(testDomain, "1001", info, queryStarted); applied {
		t.Fatal("sync result must not resurrect an unregister that raced the query")
	}
	if _, ok := reg.Registration(testDomain, "1001"); ok {
		t.Fatal("registration should remain cleared")
	}
}

func TestExtensionRegistrySyncDoesNotOverwriteLiveRegistration(t *testing.T) {
	reg := NewExtensionRegistry()
	queryStarted := time.Now()
	expires := time.Now().Add(time.Hour)
	live := Registration{
		Node:      "fs1",
		Contact:   "sip:live@192.0.2.10:5060",
		ExpiresAt: &expires,
	}
	reg.SetRegistration(testDomain, "1001", live)

	stale := Registration{
		Node:      "fs1",
		Contact:   "sip:stale@192.0.2.11:5060",
		ExpiresAt: &expires,
	}
	if applied := reg.SetRegistrationFromSync(testDomain, "1001", stale, queryStarted); applied {
		t.Fatal("sync result must not overwrite a fresher live registration")
	}
	got, ok := reg.Registration(testDomain, "1001")
	if !ok || got.Contact != live.Contact {
		t.Fatalf("registration = %+v, want live contact", got)
	}
}

func TestExtensionRegistryRegistration(t *testing.T) {
	reg := NewExtensionRegistry()
	registeredAt := time.Now()
	expiresAt := registeredAt.Add(time.Hour)
	reg.SetRegistration(testDomain, "1001", Registration{
		Contact:      "sip:1001@192.168.6.76:5062",
		UserAgent:    "pjsua",
		Profile:      "default",
		Node:         "fs1",
		NetworkIP:    "192.168.6.76",
		NetworkPort:  5062,
		RegisteredAt: &registeredAt,
		ExpiresAt:    &expiresAt,
	})

	got, ok := reg.Registration(testDomain, "1001")
	if !ok || !got.Registered || got.Contact != "sip:1001@192.168.6.76:5062" {
		t.Fatalf("unexpected registration: %+v, ok=%v", got, ok)
	}

	reg.ClearRegistration(testDomain, "1001")
	if _, ok := reg.Registration(testDomain, "1001"); ok {
		t.Fatal("registration should be cleared")
	}
}

func TestExtensionRegistryRegistrationExpires(t *testing.T) {
	reg := NewExtensionRegistry()
	registeredAt := time.Now().Add(-2 * time.Hour)
	expiresAt := time.Now().Add(-time.Hour)
	reg.SetRegistration(testDomain, "1001", Registration{
		RegisteredAt: &registeredAt,
		ExpiresAt:    &expiresAt,
	})

	if _, ok := reg.Registration(testDomain, "1001"); ok {
		t.Fatal("expired registration should not be returned")
	}
	// The lazy cleanup must remove the entry as well.
	key := NewExtensionKey(testDomain, "1001")
	reg.mutex.RLock()
	_, exists := reg.registrations[key]
	reg.mutex.RUnlock()
	if exists {
		t.Fatal("expired registration should be removed")
	}
}
