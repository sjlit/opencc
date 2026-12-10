package cdr

import (
	"context"
	"sync"
	"testing"
	"time"
)

type fakeQueueAttemptRepo struct {
	mutex   sync.Mutex
	records map[string]QueueAttemptRecord
	batches int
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
	for _, record := range records {
		existing, ok := r.records[record.ID]
		if ok && existing.Final && !record.Final {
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
		ID:       "attempt-1",
		CallUUID: "call-1",
		Queue:    "support",
		Result:   "in_progress",
	})
	writer.Enqueue(QueueAttemptRecord{
		ID:       "attempt-1",
		CallUUID: "call-1",
		Queue:    "support",
		Result:   "answered",
		Final:    true,
	})

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		record, ok := repo.get("attempt-1")
		if ok && record.Final && record.Result == "answered" {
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
		ID:       "attempt-1",
		CallUUID: "call-1",
		Queue:    "support",
		Result:   "answered",
		Final:    true,
	})
	writer.Enqueue(QueueAttemptRecord{
		ID:       "attempt-1",
		CallUUID: "call-1",
		Queue:    "support",
		Result:   "in_progress",
	})

	time.Sleep(50 * time.Millisecond)
	record, ok := repo.get("attempt-1")
	if !ok || !record.Final || record.Result != "answered" {
		t.Fatalf("final record regressed: ok=%v record=%+v", ok, record)
	}
}
