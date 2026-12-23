package cdr

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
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
		Node:   "fs1",
		CallID: "call-1",
		State:  status,
		Caller: "1000",
		Callee: "2000",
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

func TestWriterOptions(t *testing.T) {
	w := NewWriter(newFakeRepository(), testLogger(), WriterOptions{
		QueueSize:         7,
		BatchSize:         2,
		FlushInterval:     time.Millisecond,
		WriteTimeout:      3 * time.Second,
		MaxPendingRecords: 9,
		MaxFlushRecords:   3,
	})
	if cap(w.queue) != 7 {
		t.Fatalf("queue capacity = %d", cap(w.queue))
	}
	if w.batchSize != 2 || w.maxPending != 9 || w.maxFlush != 3 {
		t.Fatalf("options not applied: %+v", w)
	}
	if w.flushInterval != time.Millisecond || w.writeTimeout != 3*time.Second {
		t.Fatalf("durations not applied: %+v", w)
	}
}

func TestWriterOptionsDefaults(t *testing.T) {
	w := NewWriter(newFakeRepository(), testLogger())
	if cap(w.queue) != defaultCDRQueueSize || w.batchSize != defaultCDRBatchSize {
		t.Fatalf("defaults not applied: cap=%d batch=%d", cap(w.queue), w.batchSize)
	}
	if w.maxFlush != maxFlushRecords || w.maxPending != maxPendingRecords {
		t.Fatalf("default limits not applied: %+v", w)
	}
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
		return ok && record.Call.State == "completed"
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

type fakeBatchRepository struct {
	*fakeRepository
	mutex      sync.Mutex
	batchCalls int
	batchErr   error
}

func (f *fakeBatchRepository) UpsertCalls(_ context.Context, records []Record) error {
	f.mutex.Lock()
	f.batchCalls++
	err := f.batchErr
	f.mutex.Unlock()
	if err != nil {
		return err
	}
	f.fakeRepository.mutex.Lock()
	defer f.fakeRepository.mutex.Unlock()
	for _, record := range records {
		f.records[recordKey(record)] = record
		f.writes++
	}
	return nil
}

func (f *fakeBatchRepository) batchCount() int {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	return f.batchCalls
}

func TestWriterUsesBatchRepository(t *testing.T) {
	repo := &fakeBatchRepository{fakeRepository: newFakeRepository()}
	w := NewWriter(repo, testLogger())
	w.flushInterval = 10 * time.Millisecond
	w.Start()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = w.Close(ctx)
	}()

	first := testRecord("completed")
	second := testRecord("completed")
	second.Call.CallID = "call-2"
	w.Enqueue(first)
	w.Enqueue(second)

	waitFor(t, 2*time.Second, func() bool {
		_, firstOK := repo.get(recordKey(first))
		_, secondOK := repo.get(recordKey(second))
		return firstOK && secondOK
	})
	if repo.batchCount() == 0 {
		t.Fatal("writer did not use the batch repository")
	}
	stats := w.Stats()
	if stats.Written != 2 || stats.Failed != 0 {
		t.Fatalf("unexpected stats: %+v", stats)
	}
}

func TestWriterFallsBackWhenBatchFails(t *testing.T) {
	repo := &fakeBatchRepository{
		fakeRepository: newFakeRepository(),
		batchErr:       errors.New("batch failed"),
	}
	w := NewWriter(repo, testLogger())
	w.flushInterval = 10 * time.Millisecond
	w.Start()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = w.Close(ctx)
	}()

	record := testRecord("completed")
	w.Enqueue(record)
	waitFor(t, 2*time.Second, func() bool {
		_, ok := repo.get(recordKey(record))
		return ok
	})
	if repo.batchCount() == 0 {
		t.Fatal("batch repository was not attempted")
	}
	if stats := w.Stats(); stats.Written != 1 {
		t.Fatalf("unexpected stats: %+v", stats)
	}
}

func TestWriterCapsFlushBatch(t *testing.T) {
	repo := &fakeBatchRepository{fakeRepository: newFakeRepository()}
	w := NewWriter(repo, testLogger())
	pending := make(map[string]Record, 600)
	for i := range 600 {
		record := testRecord("completed")
		record.Call.CallID = fmt.Sprintf("call-%d", i)
		pending[recordKey(record)] = record
	}
	if err := w.flush(pending); err != nil {
		t.Fatal(err)
	}
	if len(pending) != 100 {
		t.Fatalf("pending = %d, want 100 after capped flush", len(pending))
	}
	if repo.batchCount() != 1 {
		t.Fatalf("batch calls = %d, want 1", repo.batchCount())
	}
}

func TestWriterFlushOnStopWritesAllCappedBatches(t *testing.T) {
	repo := &fakeBatchRepository{fakeRepository: newFakeRepository()}
	w := NewWriter(repo, testLogger())

	pending := make(map[string]Record, 600)
	for i := range 600 {
		record := testRecord("completed")
		record.Call.CallID = fmt.Sprintf("call-%d", i)
		pending[recordKey(record)] = record
	}

	w.flushOnStop(pending)
	if len(pending) != 0 {
		t.Fatalf("pending = %d after shutdown flush, want 0", len(pending))
	}
	if repo.writeCount() != 600 {
		t.Fatalf("writes = %d, want 600", repo.writeCount())
	}
	if repo.batchCount() != 2 {
		t.Fatalf("batch calls = %d, want 2", repo.batchCount())
	}
}

func TestWriterRunLoopKeepsRecordsBeyondFlushCap(t *testing.T) {
	repo := &fakeBatchRepository{fakeRepository: newFakeRepository()}
	w := NewWriter(repo, testLogger())
	w.batchSize = 1000
	w.flushInterval = 10 * time.Millisecond
	w.Start()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = w.Close(ctx)
	}()

	for i := range 600 {
		record := testRecord("completed")
		record.Call.CallID = fmt.Sprintf("run-%d", i)
		w.Enqueue(record)
	}

	waitFor(t, 3*time.Second, func() bool {
		return repo.writeCount() == 600
	})
	if repo.batchCount() < 2 {
		t.Fatalf("batch calls = %d, want at least 2", repo.batchCount())
	}
}

func TestWriterPendingCapPreservesFinalRecord(t *testing.T) {
	w := NewWriter(newFakeRepository(), testLogger())
	w.maxPending = 2
	pending := make(map[string]Record)

	w.storePending(pending, Record{Call: CallRecord{Node: "fs1", CallID: "a"}})
	w.storePending(pending, Record{Call: CallRecord{Node: "fs1", CallID: "b"}})
	w.storePending(pending, Record{Call: CallRecord{Node: "fs1", CallID: "c"}})
	if len(pending) != 2 {
		t.Fatalf("pending = %d, want 2", len(pending))
	}
	if got := w.stats.Dropped.Load(); got != 1 {
		t.Fatalf("dropped = %d, want 1", got)
	}

	w.storePending(pending, Record{Call: CallRecord{Node: "fs1", CallID: "c"}, Final: true})
	if len(pending) != 2 {
		t.Fatalf("pending = %d after final insert, want 2", len(pending))
	}
	final, ok := pending["fs1\x00c"]
	if !ok || !final.Final {
		t.Fatalf("final record missing: %+v", final)
	}

	// A late non-final snapshot must not overwrite the final one.
	w.storePending(pending, Record{Call: CallRecord{Node: "fs1", CallID: "c"}})
	if !pending["fs1\x00c"].Final {
		t.Fatal("final record was downgraded")
	}
}

func TestWriterReplaysFinalRecordFromSpool(t *testing.T) {
	dir := t.TempDir()
	spoolDir := dir + "/spool"
	first := NewWriter(newFakeRepository(), testLogger(), WriterOptions{SpoolDir: spoolDir})
	record := testRecord("ended")
	record.Final = true
	record.Call.StartedAt = time.Unix(1700000000, 0)
	first.Enqueue(record)

	entries, err := os.ReadDir(spoolDir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("spool files = %d err=%v, want 1", len(entries), err)
	}

	repo := newFakeRepository()
	second := NewWriter(repo, testLogger(), WriterOptions{
		SpoolDir:      spoolDir,
		FlushInterval: 5 * time.Millisecond,
	})
	second.Start()
	waitFor(t, 2*time.Second, func() bool {
		got, ok := repo.get(recordKey(record))
		return ok && got.Call.State == "ended"
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := second.Close(ctx); err != nil {
		t.Fatal(err)
	}
	entries, err = os.ReadDir(spoolDir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("spool not cleared after commit: %d err=%v", len(entries), err)
	}
}

func TestWriterPendingCapNeverDropsFinalRecords(t *testing.T) {
	w := NewWriter(newFakeRepository(), testLogger())
	w.maxPending = 1
	pending := make(map[string]Record)
	a := Record{Call: CallRecord{Node: "fs1", CallID: "a"}, Final: true}
	b := Record{Call: CallRecord{Node: "fs1", CallID: "b"}, Final: true}
	w.storePending(pending, a)
	w.storePending(pending, b)
	if len(pending) != 2 {
		t.Fatalf("pending = %d, want 2 final records retained", len(pending))
	}
}

func TestWriterIgnoresLateNonFinalAfterFinalFlushed(t *testing.T) {
	repo := newFakeRepository()
	w := NewWriter(repo, testLogger())
	w.flushInterval = 5 * time.Millisecond
	w.Start()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = w.Close(ctx)
	}()
	final := testRecord("ended")
	final.Final = true
	w.Enqueue(final)
	key := recordKey(final)
	waitFor(t, 2*time.Second, func() bool {
		got, ok := repo.get(key)
		return ok && got.Call.State == "ended"
	})
	w.Enqueue(testRecord("ringing"))
	time.Sleep(40 * time.Millisecond)
	got, ok := repo.get(key)
	if !ok || got.Call.State != "ended" {
		t.Fatalf("late snapshot regressed final CDR: %+v", got.Call)
	}
}

func TestWriterKeepsSpoolAcrossFailedFlushAndRetries(t *testing.T) {
	dir := t.TempDir()
	repo := newFakeRepository()
	repo.fail = 1
	w := NewWriter(repo, testLogger(), WriterOptions{
		SpoolDir:      dir,
		FlushInterval: 5 * time.Millisecond,
		BatchSize:     1,
		WriteTimeout:  time.Second,
	})
	w.Start()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = w.Close(ctx)
	}()
	record := testRecord("ended")
	record.Final = true
	w.Enqueue(record)
	waitFor(t, 2*time.Second, func() bool {
		got, ok := repo.get(recordKey(record))
		if !ok || got.Call.State != "ended" {
			return false
		}
		entries, err := os.ReadDir(dir)
		return err == nil && len(entries) == 0
	})
	stats := w.Stats()
	if stats.Failed == 0 || stats.Written == 0 {
		t.Fatalf("stats = %+v, want failed retry then written", stats)
	}
}
