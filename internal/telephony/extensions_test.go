package telephony

import (
	"errors"
	"testing"
	"time"
)

func TestExtensionRegistryOneActiveCall(t *testing.T) {
	reg := NewExtensionRegistry()
	binding := ExtensionBinding{
		Extension: "1001",
		Domain:    "example.com",
		CallKey:   CallKey{Node: "fs1", ID: "call-1"},
		LegID:     "leg-1",
		Role:      "agent",
		StartedAt: time.Now(),
	}
	if err := reg.Bind(binding); err != nil {
		t.Fatal(err)
	}
	if !reg.Busy("1001") {
		t.Fatal("extension should be busy")
	}

	binding.CallKey = CallKey{Node: "fs1", ID: "call-2"}
	binding.LegID = "leg-2"
	if err := reg.Bind(binding); !errors.Is(err, ErrExtensionBusy) {
		t.Fatalf("expected busy, got %v", err)
	}

	reg.ReleaseLeg("leg-1")
	if reg.Busy("1001") {
		t.Fatal("extension should be released")
	}
	if _, ok := reg.Get("1001"); ok {
		t.Fatal("binding should be gone")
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
			CallKey:   key,
			LegID:     item.leg,
		}); err != nil {
			t.Fatal(err)
		}
	}
	reg.ReleaseCall(key)
	if reg.Busy("1001") || reg.Busy("1002") {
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
		Domain:    "example.com",
		StartedAt: start,
	}); err != nil {
		t.Fatal(err)
	}
	if err := reg.Bind(ExtensionBinding{
		Extension: "1001",
		CallKey:   key,
		LegID:     "leg-a",
		StartedAt: start.Add(10 * time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	binding, ok := reg.Get("1001")
	if !ok {
		t.Fatal("binding not found")
	}
	if !binding.StartedAt.Equal(start) || binding.Peer != "2000" || binding.Domain != "example.com" {
		t.Fatalf("binding metadata was overwritten: %+v", binding)
	}
}

func TestExtensionRegistryTracksAllLegsOfOneCall(t *testing.T) {
	reg := NewExtensionRegistry()
	key := CallKey{Node: "fs1", ID: "call-1"}
	if err := reg.Bind(ExtensionBinding{Extension: "1001", CallKey: key, LegID: "leg-a"}); err != nil {
		t.Fatal(err)
	}
	if err := reg.Bind(ExtensionBinding{Extension: "1001", CallKey: key, LegID: "leg-b"}); err != nil {
		t.Fatalf("same call second leg should be accepted, got %v", err)
	}
	binding, ok := reg.Get("1001")
	if !ok || len(binding.LegIDs) != 2 || binding.LegID != "leg-a" {
		t.Fatalf("unexpected binding: %+v", binding)
	}

	reg.ReleaseLeg("leg-a")
	if !reg.Busy("1001") {
		t.Fatal("extension must stay busy while another leg is active")
	}
	binding, ok = reg.Get("1001")
	if !ok || binding.LegID != "leg-b" {
		t.Fatalf("expected leg-b as new anchor: %+v", binding)
	}
	reg.ReleaseLeg("leg-b")
	if reg.Busy("1001") {
		t.Fatal("extension should be released after all legs end")
	}
}

func TestExtensionRegistryReservation(t *testing.T) {
	reg := NewExtensionRegistry()
	if err := reg.TryReserve("1000", "call-1"); err != nil {
		t.Fatal(err)
	}
	if !reg.Busy("1000") {
		t.Fatal("reserved extension should be busy")
	}
	if err := reg.TryReserve("1000", "call-2"); !errors.Is(err, ErrExtensionBusy) {
		t.Fatalf("expected busy, got %v", err)
	}
	reg.ReleaseReservation("1000", "call-2")
	if !reg.Busy("1000") {
		t.Fatal("releasing a different reservation must not free the extension")
	}
	reg.ReleaseReservation("1000", "call-1")
	if reg.Busy("1000") {
		t.Fatal("reservation should be released")
	}
}

func TestExtensionRegistryBindPrunesExpiredReservation(t *testing.T) {
	reg := NewExtensionRegistry()
	if err := reg.TryReserve("1000", "old-call"); err != nil {
		t.Fatal(err)
	}
	reg.mutex.Lock()
	binding := reg.byExtension["1000"]
	binding.StartedAt = time.Now().Add(-2 * extensionReservationTTL)
	reg.byExtension["1000"] = binding
	reg.mutex.Unlock()

	if err := reg.Bind(ExtensionBinding{
		Extension: "1000",
		CallKey:   CallKey{Node: "fs1", ID: "new-call"},
		LegID:     "leg-new",
	}); err != nil {
		t.Fatalf("expired reservation should not block bind: %v", err)
	}
	got, ok := reg.Get("1000")
	if !ok || got.CallKey.ID != "new-call" {
		t.Fatalf("unexpected binding: %+v", got)
	}
}

func TestExtensionRegistrySameBindingIsIdempotent(t *testing.T) {
	reg := NewExtensionRegistry()
	binding := ExtensionBinding{
		Extension: "1001",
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
	got, ok := reg.Get("1001")
	if !ok || got.Role != "agent" {
		t.Fatalf("unexpected binding: %+v", got)
	}
}
