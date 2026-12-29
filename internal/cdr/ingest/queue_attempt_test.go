package ingest

import (
	"errors"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/acd"
	"github.com/sjlit/opencc/internal/cdr"
)

type fakeAttemptWriter struct {
	records []cdr.QueueAttemptRecord
	err     error
}

func (f *fakeAttemptWriter) Enqueue(record cdr.QueueAttemptRecord) error {
	f.records = append(f.records, record)
	return f.err
}

type fakeAttemptCheckpointer struct {
	enqueued []cdr.QueueAttemptRecord
	cleared  []string
}

func (f *fakeAttemptCheckpointer) EnqueueQueueAttempt(record cdr.QueueAttemptRecord) {
	f.enqueued = append(f.enqueued, record)
}

func (f *fakeAttemptCheckpointer) ClearQueueAttempt(id string) {
	f.cleared = append(f.cleared, id)
}

func TestQueueAttemptSinkUnfinishedWritesOnlyCheckpoint(t *testing.T) {
	writer := &fakeAttemptWriter{}
	checkpoints := &fakeAttemptCheckpointer{}
	sink := NewQueueAttemptSink(writer, checkpoints)
	started := time.Date(2026, 1, 2, 3, 4, 5, 0, time.Local)
	enqueued := started.Add(time.Second)
	sink.EnqueueQueueAttempt(acd.QueueAttempt{
		ID:            "attempt-1",
		Domain:        "test.local",
		Node:          "fs1",
		CallID:        "call-1",
		QueueName:     "sales",
		CallStartedAt: started,
		EnqueuedAt:    enqueued,
		Wait:          9 * time.Second,
		MaxWait:       45 * time.Second,
		ServiceLevel:  20 * time.Second,
		Result:        acd.QueueAttemptInProgress,
		Finished:      false,
	})
	if len(writer.records) != 0 {
		t.Fatalf("unfinished attempt must not write CDR, got %d", len(writer.records))
	}
	if len(checkpoints.enqueued) != 1 || len(checkpoints.cleared) != 0 {
		t.Fatalf("checkpoint enqueued=%d cleared=%d", len(checkpoints.enqueued), len(checkpoints.cleared))
	}
	record := checkpoints.enqueued[0]
	if record.ID != "attempt-1" || record.WaitSeconds != 0 || record.Finished {
		t.Fatalf("unexpected checkpoint record: %+v", record)
	}
	if record.MaxWaitSeconds != 45 || record.ServiceLevelTargetSeconds != 20 {
		t.Fatalf("duration conversion mismatch: %+v", record)
	}
	if !record.CallStartedAt.Equal(started) || !record.EnqueuedAt.Equal(enqueued) {
		t.Fatalf("timestamps changed: %+v", record)
	}
}

func TestQueueAttemptSinkFinishedWritesAndClearsCheckpoint(t *testing.T) {
	writer := &fakeAttemptWriter{}
	checkpoints := &fakeAttemptCheckpointer{}
	sink := NewQueueAttemptSink(writer, checkpoints)
	dequeued := time.Date(2026, 2, 3, 4, 5, 6, 0, time.Local)
	sink.EnqueueQueueAttempt(acd.QueueAttempt{
		ID:            "attempt-2",
		Domain:        "test.local",
		Node:          "fs1",
		CallID:        "call-2",
		QueueName:     "support",
		EnqueuedAt:    dequeued.Add(-12 * time.Second),
		DequeuedAt:    dequeued,
		Wait:          12500 * time.Millisecond,
		MaxWait:       30 * time.Second,
		ServiceLevel:  10 * time.Second,
		Result:        acd.QueueAttemptAnswered,
		AnsweredLegID: "leg-2",
		UserID:        7,
		DeviceNumber:  "1002",
		Finished:      true,
	})
	if len(writer.records) != 1 {
		t.Fatalf("expected one writer record, got %d", len(writer.records))
	}
	record := writer.records[0]
	if record.WaitSeconds != 12 || record.Finished != true || record.AnsweredLegID != "leg-2" {
		t.Fatalf("unexpected record: %+v", record)
	}
	if !record.FinalizedAt.Equal(dequeued) {
		t.Fatalf("FinalizedAt = %v, want %v", record.FinalizedAt, dequeued)
	}
	if len(checkpoints.cleared) != 1 || checkpoints.cleared[0] != "attempt-2" {
		t.Fatalf("expected checkpoint clear, got %+v", checkpoints.cleared)
	}
}

func TestQueueAttemptSinkFinishedFallbackFinalizedAt(t *testing.T) {
	before := time.Now().Add(-time.Second)
	writer := &fakeAttemptWriter{}
	sink := NewQueueAttemptSink(writer, &fakeAttemptCheckpointer{})
	sink.EnqueueQueueAttempt(acd.QueueAttempt{
		ID:       "attempt-3",
		Finished: true,
	})
	if len(writer.records) != 1 {
		t.Fatalf("expected one writer record, got %d", len(writer.records))
	}
	finalized := writer.records[0].FinalizedAt
	if finalized.Before(before) || finalized.After(time.Now().Add(time.Second)) {
		t.Fatalf("fallback FinalizedAt = %v", finalized)
	}
}

func TestQueueAttemptSinkWriterFailureKeepsCheckpoint(t *testing.T) {
	writer := &fakeAttemptWriter{err: errors.New("write failed")}
	checkpoints := &fakeAttemptCheckpointer{}
	sink := NewQueueAttemptSink(writer, checkpoints)
	sink.EnqueueQueueAttempt(acd.QueueAttempt{
		ID:       "attempt-4",
		Finished: true,
		Result:   acd.QueueAttemptAbandoned,
	})
	if len(writer.records) != 1 {
		t.Fatalf("expected writer attempt, got %d", len(writer.records))
	}
	if len(checkpoints.cleared) != 0 {
		t.Fatalf("checkpoint must not be cleared on write failure: %+v", checkpoints.cleared)
	}
}

func TestQueueAttemptSinkNilGuard(t *testing.T) {
	var nilSink *QueueAttemptSink
	nilSink.EnqueueQueueAttempt(acd.QueueAttempt{ID: "x"})

	writer := &fakeAttemptWriter{}
	noCheckpoint := NewQueueAttemptSink(writer)
	noCheckpoint.EnqueueQueueAttempt(acd.QueueAttempt{ID: "attempt-5", Finished: true})
	if len(writer.records) != 1 {
		t.Fatalf("expected writer call without checkpoint")
	}

	empty := NewQueueAttemptSink(&fakeAttemptWriter{}, &fakeAttemptCheckpointer{})
	empty.EnqueueQueueAttempt(acd.QueueAttempt{})
	noWriter := NewQueueAttemptSink(nil, &fakeAttemptCheckpointer{})
	noWriter.EnqueueQueueAttempt(acd.QueueAttempt{ID: "attempt-6"})
}

func TestSeconds(t *testing.T) {
	cases := []struct {
		in   time.Duration
		want int64
	}{
		{-time.Second, 0},
		{0, 0},
		{999 * time.Millisecond, 0},
		{time.Second, 1},
		{2500 * time.Millisecond, 2},
	}
	for _, tc := range cases {
		if got := seconds(tc.in); got != tc.want {
			t.Fatalf("seconds(%v) = %d, want %d", tc.in, got, tc.want)
		}
	}
}
