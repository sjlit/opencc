package pipeline

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/cdr"
)

type fakeCheckpointStore struct {
	mu            sync.Mutex
	calls         map[string]cdr.Record
	attempts      map[string]cdr.QueueAttemptRecord
	callSaves     int
	callDeletes   int
	attemptSaves  int
	attemptDel    int
	failSavesLeft int
}

func newFakeCheckpointStore() *fakeCheckpointStore {
	return &fakeCheckpointStore{
		calls:    make(map[string]cdr.Record),
		attempts: make(map[string]cdr.QueueAttemptRecord),
	}
}

func (f *fakeCheckpointStore) SaveCallCheckpoint(_ context.Context, record cdr.Record) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.callSaves++
	if f.failSavesLeft > 0 {
		f.failSavesLeft--
		return errors.New("checkpoint save failed")
	}
	f.calls[recordKey(record)] = record
	return nil
}

func (f *fakeCheckpointStore) DeleteCallCheckpoint(_ context.Context, node, callID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.callDeletes++
	delete(f.calls, node+"\x00"+callID)
	return nil
}

func (f *fakeCheckpointStore) SaveQueueAttemptCheckpoint(_ context.Context, record cdr.QueueAttemptRecord) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.attemptSaves++
	f.attempts[record.ID] = record
	return nil
}

func (f *fakeCheckpointStore) DeleteQueueAttemptCheckpoint(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.attemptDel++
	delete(f.attempts, id)
	return nil
}

func (f *fakeCheckpointStore) call(key string) (cdr.Record, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	record, ok := f.calls[key]
	return record, ok
}

func startCheckpointWriter(t *testing.T, store cdr.CheckpointStore) *CheckpointWriter {
	t.Helper()
	w := NewCheckpointWriter(store, slog.New(slog.NewTextHandler(io.Discard, nil)), CheckpointWriterOptions{
		FlushInterval: 5 * time.Millisecond,
		WriteTimeout:  time.Second,
	})
	w.Start()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = w.Close(ctx)
	})
	return w
}

func TestCheckpointWriterCoalescesAndClearsCall(t *testing.T) {
	store := newFakeCheckpointStore()
	w := startCheckpointWriter(t, store)
	record := cdr.Record{Call: cdr.CallRecord{Node: "fs1", CallID: "call-1", State: "ringing"}}
	w.EnqueueCall(record)
	record.Call.State = "bridged"
	w.EnqueueCall(record)

	key := recordKey(record)
	waitFor(t, 2*time.Second, func() bool {
		got, ok := store.call(key)
		return ok && got.Call.State == "bridged"
	})
	w.ClearCall("fs1", "call-1")
	waitFor(t, 2*time.Second, func() bool {
		_, ok := store.call(key)
		return !ok
	})
	store.mu.Lock()
	deletes := store.callDeletes
	store.mu.Unlock()
	if deletes == 0 {
		t.Fatal("expected checkpoint delete")
	}
}

func TestCheckpointWriterClearWinsOverQueuedSave(t *testing.T) {
	store := newFakeCheckpointStore()
	w := startCheckpointWriter(t, store)
	record := cdr.Record{Call: cdr.CallRecord{Node: "fs1", CallID: "call-2", State: "answered"}}
	w.EnqueueCall(record)
	w.ClearCall("fs1", "call-2")
	time.Sleep(50 * time.Millisecond)
	key := recordKey(record)
	if _, ok := store.call(key); ok {
		t.Fatal("cleared checkpoint was recreated")
	}
}

func TestCheckpointWriterRetriesFailedSave(t *testing.T) {
	store := newFakeCheckpointStore()
	store.failSavesLeft = 1
	w := startCheckpointWriter(t, store)
	record := cdr.Record{Call: cdr.CallRecord{Node: "fs1", CallID: "retry", State: "answered"}}
	w.EnqueueCall(record)
	key := recordKey(record)
	waitFor(t, 2*time.Second, func() bool {
		got, ok := store.call(key)
		return ok && got.Call.State == "answered"
	})
	store.mu.Lock()
	saves := store.callSaves
	store.mu.Unlock()
	if saves < 2 {
		t.Fatalf("saves = %d, want retry", saves)
	}
}

func TestCheckpointWriterQueueAttemptLifecycle(t *testing.T) {
	store := newFakeCheckpointStore()
	w := startCheckpointWriter(t, store)
	attempt := cdr.QueueAttemptRecord{
		ID: "attempt-1", Node: "fs1", CallID: "call-1", QueueName: "support", Result: "in_progress",
	}
	w.EnqueueQueueAttempt(attempt)
	waitFor(t, 2*time.Second, func() bool {
		store.mu.Lock()
		defer store.mu.Unlock()
		return store.attempts["attempt-1"].ID == "attempt-1"
	})
	w.ClearQueueAttempt("attempt-1")
	waitFor(t, 2*time.Second, func() bool {
		store.mu.Lock()
		defer store.mu.Unlock()
		_, ok := store.attempts["attempt-1"]
		return !ok
	})
}
