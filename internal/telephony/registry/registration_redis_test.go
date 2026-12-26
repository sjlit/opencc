package registry

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
)

func newTestRedisStore(t *testing.T) (*miniredis.Miniredis, *RedisRegistrationStore) {
	t.Helper()
	mr := miniredis.RunT(t)
	store, err := NewRedisRegistrationStore(context.Background(), RedisRegistrationStoreOptions{
		Addr:      mr.Addr(),
		KeyPrefix: "test",
	})
	if err != nil {
		t.Fatalf("new redis store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return mr, store
}

func TestRedisRegistrationSharedAcrossInstances(t *testing.T) {
	mr, first := newTestRedisStore(t)
	second, err := NewRedisRegistrationStore(context.Background(), RedisRegistrationStoreOptions{
		Addr:      mr.Addr(),
		KeyPrefix: "test",
	})
	if err != nil {
		t.Fatalf("second store: %v", err)
	}
	t.Cleanup(func() { _ = second.Close() })

	expires := time.Now().Add(time.Hour)
	reg := Registration{
		Source:    RegistrationSourceEdge,
		Scope:     "kamailio-1",
		Registrar: "kamailio-1",
		Contact:   "sip:1001@203.0.113.10:5060",
		ExpiresAt: &expires,
	}
	applied, err := first.Apply(context.Background(), NewDeviceKey(testDomain, "1001"), reg, RegistrationApplyOptions{})
	if err != nil || !applied {
		t.Fatalf("apply = %v, %v", applied, err)
	}
	got, ok, err := second.Get(context.Background(), NewDeviceKey(testDomain, "1001"), time.Now())
	if err != nil || !ok {
		t.Fatalf("shared get = %v, %v", ok, err)
	}
	if got.Source != RegistrationSourceEdge || got.Scope != "kamailio-1" || got.Node != "" {
		t.Fatalf("unexpected normalized registration: %+v", got)
	}

	// A second DeviceRegistry sees the same registration written by the first.
	regA := NewDeviceRegistry(WithRegistrationStore(first))
	regB := NewDeviceRegistry(WithRegistrationStore(second))
	for _, r := range []*DeviceRegistry{regA, regB} {
		r.SetEdgeMode(true)
		r.SetRegistrationAuthority(RegistrationSourceEdge)
		r.SetRequireRegistration(true)
	}
	if _, err := regB.AgentLogin(testDomain, 101, "1001"); err != nil {
		t.Fatal(err)
	}
	if !regB.AgentAvailable(testDomain, 101, "fs1") {
		t.Fatal("edge registration must be reachable from any FS node")
	}
	if _, err := regB.TryAcquireForACD(testDomain, 101, AcquireRequest{
		QueueName: "support",
		CallKey:   CallKey{Node: "fs1", ID: "acd-call"},
	}); err != nil {
		t.Fatalf("edge-mode ACD acquire failed: %v", err)
	}

	if _, err := regA.ClearRegistrationFromSource(context.Background(), testDomain, "1001",
		RegistrationSourceEdge, "kamailio-1", RegistrationEventIdentity{SIPCallID: "call-1", CSeq: 3}); err != nil {
		t.Fatal(err)
	}
	if _, ok := regB.Registration(testDomain, "1001"); ok {
		t.Fatal("clear through one instance must be visible from the other")
	}
}

func TestRedisRegistrationStaleEdgeEventsIgnored(t *testing.T) {
	_, store := newTestRedisStore(t)
	ctx := context.Background()
	key := NewDeviceKey(testDomain, "1001")
	now := time.Now()

	reg := Registration{
		Source:       RegistrationSourceEdge,
		Scope:        "kamailio-1",
		Registrar:    "kamailio-1",
		Contact:      "sip:1001@203.0.113.10:5060",
		RegisteredAt: &now,
		ContactID:    "contact-a",
		SIPCallID:    "call-a",
		CSeq:         2,
	}
	if ok, err := store.Apply(ctx, key, reg, RegistrationApplyOptions{}); err != nil || !ok {
		t.Fatalf("initial apply = %v, %v", ok, err)
	}
	stale := reg
	stale.Contact = "sip:1001@203.0.113.11:5060"
	stale.CSeq = 1
	if ok, err := store.Apply(ctx, key, stale, RegistrationApplyOptions{}); err != nil || ok {
		t.Fatalf("stale apply = %v, %v, want ignored", ok, err)
	}
	got, ok, err := store.Get(ctx, key, time.Now())
	if err != nil || !ok || got.Contact != reg.Contact || got.CSeq != 2 {
		t.Fatalf("registration = %+v ok=%v err=%v", got, ok, err)
	}

	// An unregister for an older dialog/contact must not clear the current one.
	if ok, err := store.Clear(ctx, key, RegistrationClearOptions{
		Source:   RegistrationSourceEdge,
		Identity: RegistrationEventIdentity{SIPCallID: "call-old", CSeq: 9},
	}); err != nil || ok {
		t.Fatalf("stale different-dialog clear = %v, %v, want ignored", ok, err)
	}
	if ok, err := store.Clear(ctx, key, RegistrationClearOptions{
		Source:   RegistrationSourceEdge,
		Identity: RegistrationEventIdentity{ContactID: "contact-b", SIPCallID: "call-a", CSeq: 3},
	}); err != nil || ok {
		t.Fatalf("stale contact clear = %v, %v, want ignored", ok, err)
	}
	if ok, err := store.Clear(ctx, key, RegistrationClearOptions{
		Source:   RegistrationSourceEdge,
		Identity: RegistrationEventIdentity{SIPCallID: "call-a", CSeq: 3},
	}); err != nil || !ok {
		t.Fatalf("newer clear = %v, %v, want applied", ok, err)
	}
	if _, ok, err := store.Get(ctx, key, time.Now()); err != nil || ok {
		t.Fatalf("registration survived clear: ok=%v err=%v", ok, err)
	}
}

func TestRedisRegistrationSyncTombstonesAndSweep(t *testing.T) {
	_, store := newTestRedisStore(t)
	ctx := context.Background()
	key := NewDeviceKey(testDomain, "1001")
	expires := time.Now().Add(time.Hour)
	started := time.Now()
	live := Registration{Source: RegistrationSourceFS, Scope: "fs1", Node: "fs1", Registrar: "fs1", Contact: "live", ExpiresAt: &expires}
	time.Sleep(time.Millisecond)
	if ok, err := store.Apply(ctx, key, live, RegistrationApplyOptions{}); err != nil || !ok {
		t.Fatalf("live apply = %v, %v", ok, err)
	}
	time.Sleep(time.Millisecond)
	if ok, err := store.Apply(ctx, key, Registration{Source: RegistrationSourceFS, Scope: "fs1", Node: "fs1", Contact: "stale"}, RegistrationApplyOptions{
		SyncQueryStarted: started,
	}); err != nil || ok {
		t.Fatalf("sync overwrite live = %v, %v, want ignored", ok, err)
	}
	if _, err := store.Clear(ctx, key, RegistrationClearOptions{Source: RegistrationSourceFS, Scope: "fs1", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if ok, err := store.Apply(ctx, key, Registration{Source: RegistrationSourceFS, Scope: "fs1", Node: "fs1", Contact: "stale"}, RegistrationApplyOptions{
		SyncQueryStarted: started,
	}); err != nil || ok {
		t.Fatalf("sync resurrected clear = %v, %v, want ignored", ok, err)
	}
	if ok, err := store.Apply(ctx, key, live, RegistrationApplyOptions{}); err != nil || !ok {
		t.Fatalf("live apply after clear = %v, %v", ok, err)
	}

	// Expired records are removed by sweep and disappear from reads.
	past := time.Now().Add(-time.Second)
	expired := Registration{Source: RegistrationSourceFS, Scope: "fs1", Node: "fs1", ExpiresAt: &past}
	if ok, err := store.Apply(ctx, key, expired, RegistrationApplyOptions{}); err != nil || !ok {
		t.Fatalf("expired apply = %v, %v", ok, err)
	}
	if _, ok, err := store.Peek(ctx, key, time.Now()); err != nil || ok {
		t.Fatalf("expired peek = %v, %v", ok, err)
	}
	removed, err := store.SweepExpired(ctx, time.Now())
	if err != nil || removed != 1 {
		t.Fatalf("sweep = %d, %v, want 1", removed, err)
	}
	// Get also lazily removes an expired record it encounters.
	if ok, err := store.Apply(ctx, key, expired, RegistrationApplyOptions{}); err != nil || !ok {
		t.Fatalf("expired reapply = %v, %v", ok, err)
	}
	if _, ok, err := store.Get(ctx, key, time.Now()); err != nil || ok {
		t.Fatalf("expired get = %v, %v", ok, err)
	}
	if removed, err := store.SweepExpired(ctx, time.Now()); err != nil || removed != 0 {
		t.Fatalf("sweep after lazy get = %d, %v, want 0", removed, err)
	}
}

func TestRedisRegistrationReconcileScopeAndClearScope(t *testing.T) {
	_, store := newTestRedisStore(t)
	ctx := context.Background()
	expires := time.Now().Add(time.Hour)
	for _, number := range []string{"1001", "1002"} {
		if _, err := store.Apply(ctx, NewDeviceKey(testDomain, number), Registration{
			Source: RegistrationSourceFS, Scope: "fs1", Node: "fs1", ExpiresAt: &expires,
		}, RegistrationApplyOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.Apply(ctx, NewDeviceKey(testDomain, "2001"), Registration{
		Source: RegistrationSourceEdge, Scope: "kamailio-1", Registrar: "kamailio-1", ExpiresAt: &expires,
	}, RegistrationApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	started := time.Now().Add(time.Millisecond)
	seen := map[DeviceKey]struct{}{NewDeviceKey(testDomain, "1002"): {}}
	removed, err := store.ReconcileScope(ctx, RegistrationSourceFS, "fs1", seen, started)
	if err != nil || removed != 1 {
		t.Fatalf("reconcile = %d, %v, want 1", removed, err)
	}
	if _, ok, _ := store.Get(ctx, NewDeviceKey(testDomain, "1001"), time.Now()); ok {
		t.Fatal("stale fs registration should be removed")
	}
	if _, ok, _ := store.Get(ctx, NewDeviceKey(testDomain, "1002"), time.Now()); !ok {
		t.Fatal("seen registration should be kept")
	}
	if _, ok, _ := store.Get(ctx, NewDeviceKey(testDomain, "2001"), time.Now()); !ok {
		t.Fatal("edge registration must be untouched by fs reconcile")
	}
	removed, err = store.ClearScope(ctx, RegistrationSourceFS, "fs1", time.Now())
	if err != nil || removed != 1 {
		t.Fatalf("clear scope = %d, %v, want 1", removed, err)
	}
	if _, ok, _ := store.Get(ctx, NewDeviceKey(testDomain, "2001"), time.Now()); !ok {
		t.Fatal("edge registration must survive node cleanup")
	}
}
