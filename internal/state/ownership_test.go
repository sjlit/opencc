package state

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
)

func TestMemoryOwnershipLeaseLifecycle(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryOwnershipStore()
	now := time.Now()
	store.now = func() time.Time { return now }

	owner, ok, err := store.Acquire(ctx, "fs1", "inst-a", 10*time.Second)
	if err != nil || !ok || owner.Epoch != 1 {
		t.Fatalf("acquire = %+v ok=%v err=%v", owner, ok, err)
	}
	if _, other, err := store.Acquire(ctx, "fs1", "inst-b", 10*time.Second); err != nil || other {
		t.Fatalf("other acquire ok=%v err=%v", other, err)
	}
	now = now.Add(5 * time.Second)
	renewed, ok, err := store.Renew(ctx, "fs1", "inst-a", owner.Epoch, 10*time.Second)
	if err != nil || !ok {
		t.Fatalf("renew = %+v ok=%v err=%v", renewed, ok, err)
	}
	now = now.Add(11 * time.Second)
	if _, ok, _ := store.Get(ctx, "fs1"); ok {
		t.Fatal("expired lease still present")
	}
	next, ok, err := store.Acquire(ctx, "fs1", "inst-b", 10*time.Second)
	if err != nil || !ok || next.Epoch != 2 || next.InstanceID != "inst-b" {
		t.Fatalf("takeover = %+v ok=%v err=%v", next, ok, err)
	}
	if ok, _ := store.Release(ctx, "fs1", "inst-a", owner.Epoch); ok {
		t.Fatal("stale owner released new lease")
	}
	if ok, _ := store.Release(ctx, "fs1", "inst-b", next.Epoch); !ok {
		t.Fatal("owner release failed")
	}
}

func TestRedisOwnershipLeaseTakeover(t *testing.T) {
	ctx := context.Background()
	mr := miniredis.RunT(t)
	store, err := NewRedisOwnershipStore(ctx, RedisOwnershipOptions{Addr: mr.Addr(), KeyPrefix: "lease"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	owner, ok, err := store.Acquire(ctx, "fs1", "inst-a", 2*time.Second)
	if err != nil || !ok || owner.Epoch != 1 || owner.InstanceID != "inst-a" {
		t.Fatalf("acquire = %+v ok=%v err=%v", owner, ok, err)
	}
	if _, other, err := store.Acquire(ctx, "fs1", "inst-b", 2*time.Second); err != nil || other {
		t.Fatalf("contended acquire ok=%v err=%v", other, err)
	}
	if got, ok, err := store.Get(ctx, "fs1"); err != nil || !ok || got.InstanceID != "inst-a" || got.Epoch != 1 {
		t.Fatalf("get = %+v ok=%v err=%v", got, ok, err)
	}
	if _, ok, err := store.Renew(ctx, "fs1", "inst-b", 1, 2*time.Second); err != nil || ok {
		t.Fatalf("wrong instance renew ok=%v err=%v", ok, err)
	}
	if _, ok, err := store.Renew(ctx, "fs1", "inst-a", 1, 2*time.Second); err != nil || !ok {
		t.Fatalf("owner renew ok=%v err=%v", ok, err)
	}

	mr.FastForward(3 * time.Second)
	if _, ok, err := store.Get(ctx, "fs1"); err != nil || ok {
		t.Fatalf("expired get ok=%v err=%v", ok, err)
	}
	next, ok, err := store.Acquire(ctx, "fs1", "inst-b", 2*time.Second)
	if err != nil || !ok || next.Epoch != 2 || next.InstanceID != "inst-b" {
		t.Fatalf("takeover = %+v ok=%v err=%v", next, ok, err)
	}
	if _, ok, err := store.Renew(ctx, "fs1", "inst-a", 1, 2*time.Second); err != nil || ok {
		t.Fatalf("stale epoch renew ok=%v err=%v", ok, err)
	}
	if ok, err := store.Release(ctx, "fs1", "inst-a", 1); err != nil || ok {
		t.Fatalf("stale release ok=%v err=%v", ok, err)
	}
	if ok, err := store.Release(ctx, "fs1", "inst-b", next.Epoch); err != nil || !ok {
		t.Fatalf("owner release ok=%v err=%v", ok, err)
	}
}

func TestNodeLeaseManagerTransitions(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryOwnershipStore()
	var events []string
	managerA, err := NewNodeLeaseManager(NodeLeaseOptions{
		Store: store, InstanceID: "inst-a", Nodes: []string{"fs1"}, TTL: time.Minute,
		OnChange: func(node string, owned bool, owner NodeOwner) {
			if owned {
				events = append(events, "a-on-"+node)
			} else {
				events = append(events, "a-off-"+node)
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	managerA.RunOnce(ctx)
	if !managerA.Owned("fs1") || len(events) != 1 || events[0] != "a-on-fs1" {
		t.Fatalf("acquire state=%v events=%v", managerA.Owned("fs1"), events)
	}
	managerB, err := NewNodeLeaseManager(NodeLeaseOptions{
		Store: store, InstanceID: "inst-b", Nodes: []string{"fs1"}, TTL: time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	managerB.RunOnce(ctx)
	if managerB.Owned("fs1") {
		t.Fatal("second instance acquired an active lease")
	}

	// Expire A's lease in the store so the next renewal loses ownership.
	store.now = func() time.Time { return time.Now().Add(2 * time.Minute) }
	managerA.RunOnce(ctx)
	if managerA.Owned("fs1") || len(events) != 2 || events[1] != "a-off-fs1" {
		t.Fatalf("loss state=%v events=%v", managerA.Owned("fs1"), events)
	}
	managerB.RunOnce(ctx)
	if !managerB.Owned("fs1") {
		t.Fatal("second instance did not take over expired lease")
	}
}
