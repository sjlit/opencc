package projector

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/realtime/schema"

	"github.com/sjlit/opencc/internal/acd"
)

type fakeWaitingSource struct {
	mu    sync.Mutex
	calls map[string][]acd.WaitingCall
	err   error
}

func (f *fakeWaitingSource) WaitingCalls(_ context.Context, domain string) ([]acd.WaitingCall, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	out := append([]acd.WaitingCall(nil), f.calls[domain]...)
	return out, nil
}

func (f *fakeWaitingSource) set(domain string, calls ...acd.WaitingCall) {
	f.mu.Lock()
	if f.calls == nil {
		f.calls = make(map[string][]acd.WaitingCall)
	}
	f.calls[domain] = calls
	f.mu.Unlock()
}

func TestQueueWaitingProjectorSnapshotAndDeltas(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	src := &fakeWaitingSource{calls: make(map[string][]acd.WaitingCall)}
	src.set("example.com",
		acd.WaitingCall{
			CallID: "call-b", Node: "fs1", QueueAttemptID: "attempt-b", QueueName: "sales",
			Caller: "13800000002", Callee: "400", Direction: "inbound",
			EnqueuedAt: now, MaxWait: 120 * time.Second,
		},
		acd.WaitingCall{
			CallID: "call-a", Node: "fs1", QueueAttemptID: "attempt-a", QueueName: "support",
			Caller: "13800000001", Callee: "400", Direction: "inbound",
			EnqueuedAt: now.Add(-time.Second), MaxWait: 60 * time.Second,
		},
	)
	sink := &captureStateSink{}
	projector := NewQueueWaitingProjector(QueueWaitingProjectorOptions{
		Domains: []string{"example.com"}, Source: src, Sink: sink,
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	projector.Init(ctx)
	init := sink.take()
	if len(init) != 1 || len(init[0].changes) != 2 {
		t.Fatalf("init batches: %+v", init)
	}
	var first schema.QueueWaitingCall
	if err := json.Unmarshal(init[0].changes[0].Item, &first); err != nil || first.CallID != "call-a" ||
		first.QueueName != "support" || first.MaxWaitSeconds != 60 {
		t.Fatalf("unexpected first item: %+v err=%v", first, err)
	}

	go projector.Run(ctx)
	// Offer call-b, update call-a caller and add call-c in one source state.
	src.set("example.com",
		acd.WaitingCall{
			CallID: "call-a", Node: "fs1", QueueAttemptID: "attempt-a", QueueName: "support",
			Caller: "13900000001", Callee: "400", Direction: "inbound",
			EnqueuedAt: now.Add(-time.Second), MaxWait: 60 * time.Second,
		},
		acd.WaitingCall{
			CallID: "call-c", Node: "fs1", QueueAttemptID: "attempt-c", QueueName: "sales",
			Caller: "13800000003", Callee: "400", Direction: "inbound",
			EnqueuedAt: now, MaxWait: 90 * time.Second,
		},
	)
	projector.NotifyWaitingChanged("example.com")
	batch := waitForBatch(t, sink, time.Second)
	if len(batch.changes) != 3 {
		t.Fatalf("changes = %d: %+v", len(batch.changes), batch.changes)
	}
	byKey := make(map[string]schema.StateChange, len(batch.changes))
	for _, change := range batch.changes {
		byKey[change.Key] = change
	}
	if byKey["call-b"].Action != schema.ActionRemove {
		t.Fatalf("unexpected remove change: %+v", batch.changes)
	}
	if byKey["call-a"].Action != schema.ActionUpsert || byKey["call-c"].Action != schema.ActionUpsert {
		t.Fatalf("unexpected upserts: %+v", batch.changes)
	}
}
