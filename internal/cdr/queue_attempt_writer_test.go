package cdr

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

type fakeQueueAttemptRepo struct {
	mutex     sync.Mutex
	records   map[string]QueueAttemptRecord
	batches   int
	failBatch bool
}

func newFakeQueueAttemptRepo() *fakeQueueAttemptRepo {
	return &fakeQueueAttemptRepo{records: make(map[string]QueueAttemptRecord)}
}

func (r *fakeQueueAttemptRepo) UpsertQueueAttempt(
	_ context.Context,
	record QueueAttemptRecord,
) error {
	return r.UpsertQueueAttempts(context.Background(), []QueueAttemptRecord{record})
}

func (r *fakeQueueAttemptRepo) UpsertQueueAttempts(
	_ context.Context,
	records []QueueAttemptRecord,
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

func (r *fakeQueueAttemptRepo) get(id string) (QueueAttemptRecord, bool) {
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

	writer.Enqueue(QueueAttemptRecord{
		ID:        "attempt-1",
		CallID:    "call-1",
		QueueName: "support",
		Result:    "in_progress",
	})
	writer.Enqueue(QueueAttemptRecord{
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

	writer.Enqueue(QueueAttemptRecord{
		ID:        "attempt-1",
		CallID:    "call-1",
		QueueName: "support",
		Result:    "answered",
		Finished:  true,
	})
	writer.Enqueue(QueueAttemptRecord{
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

	writer.Enqueue(QueueAttemptRecord{ID: "attempt-1", CallID: "call-1", QueueName: "support", Result: "answered", Finished: true})
	writer.Enqueue(QueueAttemptRecord{ID: "attempt-2", CallID: "call-2", QueueName: "support", Result: "answered", Finished: true})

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
