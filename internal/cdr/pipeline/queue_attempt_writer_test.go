package pipeline

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/cdr"
)

type fakeQueueAttemptRepo struct {
	mutex     sync.Mutex
	records   map[string]cdr.QueueAttemptRecord
	batches   int
	failBatch bool
}

func newFakeQueueAttemptRepo() *fakeQueueAttemptRepo {
	return &fakeQueueAttemptRepo{records: make(map[string]cdr.QueueAttemptRecord)}
}

func (r *fakeQueueAttemptRepo) AppendFinalQueueAttempt(
	_ context.Context,
	record cdr.QueueAttemptRecord,
) error {
	return r.AppendFinalQueueAttempts(context.Background(), []cdr.QueueAttemptRecord{record})
}

func (r *fakeQueueAttemptRepo) AppendFinalQueueAttempts(
	_ context.Context,
	records []cdr.QueueAttemptRecord,
) error {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	r.batches++
	if r.failBatch && len(records) > 1 {
		return errors.New("batch failed")
	}
	for _, record := range records {
		existing, ok := r.records[record.ID]
		if ok && existing.Finished && !record.Finished {
			continue
		}
		r.records[record.ID] = record
	}
	return nil
}

func (r *fakeQueueAttemptRepo) get(id string) (cdr.QueueAttemptRecord, bool) {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	record, ok := r.records[id]
	return record, ok
}

func TestQueueAttemptWriterKeepsFinalRecord(t *testing.T) {
	repo := newFakeQueueAttemptRepo()
	writer := NewQueueAttemptWriter(
		repo,
		nil,
		QueueAttemptWriterOptions{
			QueueSize:     8,
			BatchSize:     1,
			FlushInterval: 10 * time.Millisecond,
			WriteTimeout:  time.Second,
		},
	)
	writer.Start()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = writer.Close(ctx)
	})

	writer.Enqueue(cdr.QueueAttemptRecord{
		ID:        "attempt-1",
		CallID:    "call-1",
		QueueName: "support",
		Result:    "in_progress",
	})
	writer.Enqueue(cdr.QueueAttemptRecord{
		ID:        "attempt-1",
		CallID:    "call-1",
		QueueName: "support",
		Result:    "answered",
		Finished:  true,
	})

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		record, ok := repo.get("attempt-1")
		if ok && record.Finished && record.Result == "answered" {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	record, ok := repo.get("attempt-1")
	t.Fatalf("final record not persisted: ok=%v record=%+v", ok, record)
}

func TestQueueAttemptWriterDropsLateProgressAfterFinal(t *testing.T) {
	repo := newFakeQueueAttemptRepo()
	writer := NewQueueAttemptWriter(
		repo,
		nil,
		QueueAttemptWriterOptions{
			QueueSize:     8,
			BatchSize:     1,
			FlushInterval: 10 * time.Millisecond,
			WriteTimeout:  time.Second,
		},
	)
	writer.Start()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = writer.Close(ctx)
	})

	writer.Enqueue(cdr.QueueAttemptRecord{
		ID:        "attempt-1",
		CallID:    "call-1",
		QueueName: "support",
		Result:    "answered",
		Finished:  true,
	})
	writer.Enqueue(cdr.QueueAttemptRecord{
		ID:        "attempt-1",
		CallID:    "call-1",
		QueueName: "support",
		Result:    "in_progress",
	})

	time.Sleep(50 * time.Millisecond)
	record, ok := repo.get("attempt-1")
	if !ok || !record.Finished || record.Result != "answered" {
		t.Fatalf("final record regressed: ok=%v record=%+v", ok, record)
	}
}

func TestQueueAttemptWriterFallsBackToPerRecord(t *testing.T) {
	repo := newFakeQueueAttemptRepo()
	repo.failBatch = true
	writer := NewQueueAttemptWriter(
		repo,
		nil,
		QueueAttemptWriterOptions{
			QueueSize:     8,
			BatchSize:     10,
			FlushInterval: 10 * time.Millisecond,
			WriteTimeout:  time.Second,
		},
	)
	writer.Start()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = writer.Close(ctx)
	})

	writer.Enqueue(cdr.QueueAttemptRecord{ID: "attempt-1", CallID: "call-1", QueueName: "support", Result: "answered", Finished: true})
	writer.Enqueue(cdr.QueueAttemptRecord{ID: "attempt-2", CallID: "call-2", QueueName: "support", Result: "answered", Finished: true})

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok := repo.get("attempt-1"); ok {
			if _, ok := repo.get("attempt-2"); ok {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("records were not written after batch fallback")
}

func TestQueueAttemptWriterReplaysFinalFromSpool(t *testing.T) {
	dir := t.TempDir()
	spoolDir := dir + "/spool"
	first := NewQueueAttemptWriter(newFakeQueueAttemptRepo(), nil, QueueAttemptWriterOptions{SpoolDir: spoolDir})
	record := cdr.QueueAttemptRecord{
		ID: "attempt-1", CallID: "call-1", QueueName: "support",
		EnqueuedAt: time.Unix(1700000000, 0), Result: "answered", Finished: true,
	}
	first.Enqueue(record)
	entries, err := os.ReadDir(spoolDir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("spool files = %d err=%v, want 1", len(entries), err)
	}
	repo := newFakeQueueAttemptRepo()
	second := NewQueueAttemptWriter(repo, nil, QueueAttemptWriterOptions{
		SpoolDir: spoolDir, FlushInterval: 5 * time.Millisecond,
	})
	second.Start()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if got, ok := repo.get("attempt-1"); ok && got.Finished {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got, ok := repo.get("attempt-1"); !ok || !got.Finished {
		t.Fatalf("spooled attempt not replayed: %+v", got)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := second.Close(ctx); err != nil {
		t.Fatal(err)
	}
	entries, err = os.ReadDir(spoolDir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("spool not cleared: %d err=%v", len(entries), err)
	}
}

func TestQueueAttemptWriterCoalescesFinishedRecords(t *testing.T) {
	repo := newFakeQueueAttemptRepo()
	writer := NewQueueAttemptWriter(repo, nil, QueueAttemptWriterOptions{
		BatchSize:       100,
		FlushInterval:   time.Hour,
		FinalFlushDelay: 50 * time.Millisecond,
		WriteTimeout:    time.Second,
	})
	writer.Start()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = writer.Close(ctx)
	})

	const count = 50
	for i := 0; i < count; i++ {
		writer.Enqueue(cdr.QueueAttemptRecord{
			ID:        fmt.Sprintf("attempt-%02d", i),
			CallID:    fmt.Sprintf("call-%02d", i),
			QueueName: "support",
			Result:    "answered",
			Finished:  true,
		})
	}
	waitFor(t, 2*time.Second, func() bool {
		repo.mutex.Lock()
		defer repo.mutex.Unlock()
		return len(repo.records) == count
	})
	repo.mutex.Lock()
	batches := repo.batches
	repo.mutex.Unlock()
	if batches > 3 {
		t.Fatalf("finished attempts used %d database batches, want at most 3", batches)
	}
}
