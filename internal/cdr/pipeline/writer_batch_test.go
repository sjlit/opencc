package pipeline

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/cdr"
)

type batchCountingRepository struct {
	mu      sync.Mutex
	records map[string]cdr.Record
	batches []int
}

func newBatchCountingRepository() *batchCountingRepository {
	return &batchCountingRepository{records: make(map[string]cdr.Record)}
}

func (b *batchCountingRepository) AppendFinalCall(_ context.Context, record cdr.Record) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	record.Legs = append([]cdr.LegRecord(nil), record.Legs...)
	b.records[recordKey(record)] = record
	b.batches = append(b.batches, 1)
	return nil
}

func (b *batchCountingRepository) AppendFinalCalls(_ context.Context, records []cdr.Record) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, record := range records {
		record.Legs = append([]cdr.LegRecord(nil), record.Legs...)
		b.records[recordKey(record)] = record
	}
	b.batches = append(b.batches, len(records))
	return nil
}

func (b *batchCountingRepository) snapshot() (int, int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	total := 0
	for _, size := range b.batches {
		total += size
	}
	return len(b.batches), total
}

func TestWriterCoalescesConcurrentFinalRecords(t *testing.T) {
	repo := newBatchCountingRepository()
	w := NewWriter(repo, testLogger(), WriterOptions{
		BatchSize:       100,
		FlushInterval:   time.Hour,
		FinalFlushDelay: 50 * time.Millisecond,
		WriteTimeout:    time.Second,
	})
	w.Start()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = w.Close(ctx)
	}()

	const count = 50
	for i := 0; i < count; i++ {
		record := testRecord("ended")
		record.Call.CallID = fmt.Sprintf("final-%02d", i)
		record.Final = true
		w.Enqueue(record)
	}
	waitFor(t, 2*time.Second, func() bool {
		_, written := repo.snapshot()
		return written == count
	})
	batches, written := repo.snapshot()
	if written != count {
		t.Fatalf("written records = %d, want %d", written, count)
	}
	if batches > 3 {
		t.Fatalf("final records used %d database batches, want coalesced into at most 3", batches)
	}
}

func TestWriterFlushesSingleFinalWithinDelay(t *testing.T) {
	repo := newBatchCountingRepository()
	w := NewWriter(repo, testLogger(), WriterOptions{
		BatchSize:       100,
		FlushInterval:   time.Hour,
		FinalFlushDelay: 20 * time.Millisecond,
		WriteTimeout:    time.Second,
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
	waitFor(t, time.Second, func() bool {
		_, written := repo.snapshot()
		return written == 1
	})
}

func TestWriterFinalTimerRetriesAfterFailureDuringClose(t *testing.T) {
	repo := newFakeRepository()
	repo.fail = 1
	w := NewWriter(repo, testLogger(), WriterOptions{
		BatchSize:       100,
		FlushInterval:   30 * time.Millisecond,
		FinalFlushDelay: 5 * time.Millisecond,
		WriteTimeout:    time.Second,
	})
	w.Start()
	record := testRecord("ended")
	record.Final = true
	w.Enqueue(record)
	key := recordKey(record)
	waitFor(t, 2*time.Second, func() bool {
		_, ok := repo.get(key)
		return ok
	})
	if repo.attemptCount() < 2 {
		t.Fatalf("attempts = %d, want timer failure followed by retry", repo.attemptCount())
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := w.Close(ctx); err != nil {
		t.Fatal(err)
	}
}
