package cdr

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"
)

type fakeRepository struct {
	mutex    sync.Mutex
	records  map[string]Record
	writes   int
	attempts int
	fail     int
}

func newFakeRepository() *fakeRepository {
	return &fakeRepository{records: make(map[string]Record)}
}

func (f *fakeRepository) UpsertCall(_ context.Context, call CallRecord, legs []LegRecord) error {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	f.attempts++
	if f.fail > 0 {
		f.fail--
		return errors.New("write failed")
	}
	record := Record{Call: call, Legs: append([]LegRecord(nil), legs...)}
	f.records[recordKey(record)] = record
	f.writes++
	return nil
}

func (f *fakeRepository) get(key string) (Record, bool) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	record, ok := f.records[key]
	return record, ok
}

func (f *fakeRepository) writeCount() int {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	return f.writes
}

func (f *fakeRepository) attemptCount() int {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	return f.attempts
}

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func testRecord(status string) Record {
	return Record{Call: CallRecord{
		Node:     "fs1",
		CallUUID: "call-1",
		Status:   status,
		Caller:   "1000",
		Callee:   "2000",
	}}
}

func waitFor(t *testing.T, d time.Duration, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("timeout waiting for condition")
}

func TestWriterKeepsLatestRecordAndFlushesOnClose(t *testing.T) {
	repo := newFakeRepository()
	w := NewWriter(repo, testLogger())
	w.flushInterval = 10 * time.Millisecond
	w.Start()

	w.Enqueue(testRecord("ringing"))
	w.Enqueue(testRecord("completed"))

	key := recordKey(testRecord("completed"))
	waitFor(t, time.Second, func() bool {
		record, ok := repo.get(key)
		return ok && record.Call.Status == "completed"
	})

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := w.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := repo.get(key); !ok {
		t.Fatal("final record was not flushed")
	}
}

func TestWriterRetriesFailedWrite(t *testing.T) {
	repo := newFakeRepository()
	repo.fail = 1
	w := NewWriter(repo, testLogger())
	w.flushInterval = 10 * time.Millisecond
	w.Start()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = w.Close(ctx)
	}()

	w.Enqueue(testRecord("completed"))
	key := recordKey(testRecord("completed"))
	waitFor(t, 2*time.Second, func() bool {
		_, ok := repo.get(key)
		return ok
	})
	if repo.writeCount() != 1 || repo.attemptCount() < 2 {
		t.Fatalf("writes = %d attempts = %d, want 1 success after a retry",
			repo.writeCount(), repo.attemptCount())
	}
}

func TestWriterCloseDrainsQueuedRecord(t *testing.T) {
	repo := newFakeRepository()
	w := NewWriter(repo, testLogger())
	w.flushInterval = time.Hour
	w.Start()

	w.Enqueue(testRecord("completed"))
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := w.Close(ctx); err != nil {
		t.Fatal(err)
	}
	key := recordKey(testRecord("completed"))
	if _, ok := repo.get(key); !ok {
		t.Fatal("queued record was not flushed during close")
	}
}
