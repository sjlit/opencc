package workflow

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/cdr"
)

type fakeCheckpoints struct {
	calls    []cdr.Record
	attempts []cdr.QueueAttemptRecord
	deletedC []string
	deletedA []string
	listErr  error
}

func (f *fakeCheckpoints) ListCallCheckpoints(context.Context, []string) ([]cdr.Record, error) {
	return f.calls, f.listErr
}
func (f *fakeCheckpoints) ListQueueAttemptCheckpoints(context.Context, []string) ([]cdr.QueueAttemptRecord, error) {
	return f.attempts, nil
}
func (f *fakeCheckpoints) DeleteCallCheckpoint(_ context.Context, node, callID string) error {
	f.deletedC = append(f.deletedC, node+"/"+callID)
	return nil
}
func (f *fakeCheckpoints) DeleteQueueAttemptCheckpoint(_ context.Context, id string) error {
	f.deletedA = append(f.deletedA, id)
	return nil
}

type fakeCallWriter struct {
	spooled map[string]bool
	records []cdr.Record
	err     error
}

func (f *fakeCallWriter) HasSpooled(node, callID string) bool {
	return f.spooled[node+"/"+callID]
}
func (f *fakeCallWriter) Enqueue(record cdr.Record) error {
	f.records = append(f.records, record)
	return f.err
}

type fakeAttemptWriter struct {
	spooled map[string]bool
	records []cdr.QueueAttemptRecord
	err     error
}

func (f *fakeAttemptWriter) HasSpooled(id string) bool { return f.spooled[id] }
func (f *fakeAttemptWriter) Enqueue(record cdr.QueueAttemptRecord) error {
	f.records = append(f.records, record)
	return f.err
}

func TestRecoverNodeWritesInterruptedAndKeepsCheckpointOnFailure(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.Local)
	checkpoints := &fakeCheckpoints{
		calls: []cdr.Record{
			{Call: cdr.CallRecord{Node: "fs1", CallID: "ok"}},
			{Call: cdr.CallRecord{Node: "fs1", CallID: "failed"}},
			{Call: cdr.CallRecord{Node: "fs1", CallID: "spooled"}},
			{Call: cdr.CallRecord{Node: "fs2", CallID: "other"}},
		},
		attempts: []cdr.QueueAttemptRecord{
			{ID: "a-ok", Node: "fs1"},
			{ID: "a-spooled", Node: "fs1"},
		},
	}
	calls := &fakeCallWriter{spooled: map[string]bool{"fs1/spooled": true}}
	attempts := &fakeAttemptWriter{spooled: map[string]bool{"a-spooled": true}}
	if err := RecoverNode(context.Background(), checkpoints, calls, attempts, "fs1", now, nil); err != nil {
		t.Fatal(err)
	}
	if len(calls.records) != 2 {
		t.Fatalf("call records=%d, want 2", len(calls.records))
	}
	for _, record := range calls.records {
		if record.Call.EndReason != cdr.EndReasonInterrupted || record.Call.State != "ended" || record.FinalizedAt != now {
			t.Fatalf("unexpected recovered call: %+v", record.Call)
		}
	}
	if len(attempts.records) != 1 || attempts.records[0].ID != "a-ok" || attempts.records[0].Result != cdr.ResultInterrupted {
		t.Fatalf("attempts=%+v", attempts.records)
	}
	if len(checkpoints.deletedC) != 3 || len(checkpoints.deletedA) != 2 {
		t.Fatalf("deleted calls=%v attempts=%v", checkpoints.deletedC, checkpoints.deletedA)
	}

	// A failed enqueue must keep the checkpoint.
	checkpoints = &fakeCheckpoints{calls: []cdr.Record{{Call: cdr.CallRecord{Node: "fs1", CallID: "retry"}}}}
	calls = &fakeCallWriter{err: errors.New("queue full")}
	if err := RecoverNode(context.Background(), checkpoints, calls, nil, "fs1", now, nil); err != nil {
		t.Fatal(err)
	}
	if len(calls.records) != 1 || len(checkpoints.deletedC) != 0 {
		t.Fatalf("failure path records=%d deleted=%v", len(calls.records), checkpoints.deletedC)
	}
}

func TestRecoverNodeListError(t *testing.T) {
	checkpoints := &fakeCheckpoints{listErr: errors.New("db down")}
	if err := RecoverNode(context.Background(), checkpoints, &fakeCallWriter{}, nil, "fs1", time.Now(), nil); err == nil {
		t.Fatal("expected list error")
	}
}
