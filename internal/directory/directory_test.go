package directory

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/realtime/schema"

	"github.com/alicebob/miniredis/v2"
)

func TestDirectoryStoreContract(t *testing.T) {
	ctx := context.Background()
	mr := miniredis.RunT(t)
	mem := NewMemoryDirectoryStore()
	redisStore, err := NewRedisDirectoryStore(ctx, RedisDirectoryOptions{Addr: mr.Addr(), KeyPrefix: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = redisStore.Close() })

	for name, store := range map[string]DirectoryStore{
		"memory": mem,
		"redis":  redisStore,
	} {
		t.Run(name, func(t *testing.T) {
			err := store.Apply(ctx, []DirectoryChange{
				{Kind: schema.TypeCallState, Domain: "example.com", Key: "fs1:c1", Item: json.RawMessage(`{"call_id":"c1"}`)},
				{Kind: schema.TypeCallState, Domain: "example.com", Key: "fs1:c2", Item: json.RawMessage(`{"call_id":"c2"}`)},
				{Kind: schema.TypeMonitorState, Domain: "example.com", Key: "m1", Item: json.RawMessage(`{"id":"m1"}`)},
			})
			if err != nil {
				t.Fatal(err)
			}
			item, ok, err := store.Get(ctx, schema.TypeCallState, "example.com", "fs1:c1")
			if err != nil || !ok || string(item) != `{"call_id":"c1"}` {
				t.Fatalf("get = %s ok=%v err=%v", item, ok, err)
			}
			items, err := store.List(ctx, schema.TypeCallState, "example.com")
			if err != nil || len(items) != 2 {
				t.Fatalf("list = %v, %v", items, err)
			}
			if err := store.Apply(ctx, []DirectoryChange{
				{Kind: schema.TypeCallState, Domain: "example.com", Key: "fs1:c1", Item: json.RawMessage(`{"call_id":"c1","state":"bridged"}`)},
				{Kind: schema.TypeCallState, Domain: "example.com", Key: "fs1:c2", Remove: true},
			}); err != nil {
				t.Fatal(err)
			}
			items, _ = store.List(ctx, schema.TypeCallState, "example.com")
			if len(items) != 1 || string(items["fs1:c1"]) != `{"call_id":"c1","state":"bridged"}` {
				t.Fatalf("after apply = %v", items)
			}
			if _, ok, _ := store.Get(ctx, schema.TypeCallState, "example.com", "fs1:c2"); ok {
				t.Fatal("removed item still present")
			}
		})
	}
}

func TestRedisDirectorySharedAcrossInstances(t *testing.T) {
	ctx := context.Background()
	mr := miniredis.RunT(t)
	first, err := NewRedisDirectoryStore(ctx, RedisDirectoryOptions{Addr: mr.Addr(), KeyPrefix: "shared"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := NewRedisDirectoryStore(ctx, RedisDirectoryOptions{Addr: mr.Addr(), KeyPrefix: "shared"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = first.Close()
		_ = second.Close()
	})
	if err := first.Apply(ctx, []DirectoryChange{{
		Kind: schema.TypeCallState, Domain: "example.com", Key: "fs1:c1",
		Item: json.RawMessage(`{"node":"fs1","call_id":"c1"}`),
	}}); err != nil {
		t.Fatal(err)
	}
	items, err := second.List(ctx, schema.TypeCallState, "example.com")
	if err != nil || len(items) != 1 {
		t.Fatalf("second instance list = %v, %v", items, err)
	}
}

func TestDirectoryProjectorCoalescesAndFlushes(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	store := NewMemoryDirectoryStore()
	projector := NewDirectoryProjector(store, nil)
	go projector.Run(ctx)

	projector.ApplyState("example.com", schema.TypeCallState, []schema.StateChange{{
		Action: schema.ActionUpsert, Key: "fs1:c1", Item: json.RawMessage(`{"v":1}`),
	}})
	projector.ApplyState("example.com", schema.TypeCallState, []schema.StateChange{{
		Action: schema.ActionUpsert, Key: "fs1:c1", Item: json.RawMessage(`{"v":2}`),
	}})
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		item, ok, _ := store.Get(ctx, schema.TypeCallState, "example.com", "fs1:c1")
		if ok && string(item) == `{"v":2}` {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	item, ok, _ := store.Get(ctx, schema.TypeCallState, "example.com", "fs1:c1")
	if !ok || string(item) != `{"v":2}` {
		t.Fatalf("final item = %s ok=%v", item, ok)
	}
	projector.ApplyState("example.com", schema.TypeCallState, []schema.StateChange{{
		Action: schema.ActionRemove, Key: "fs1:c1",
	}})
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		_, ok, _ := store.Get(ctx, schema.TypeCallState, "example.com", "fs1:c1")
		if !ok {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("remove was not flushed")
}
