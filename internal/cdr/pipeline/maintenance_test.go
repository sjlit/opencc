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

type fakeCheckpointRepo struct {
	mu           sync.Mutex
	calls        []cdr.Record
	attempts     []cdr.QueueAttemptRecord
	deletedCalls []string
	deletedAtts  []string
	listErr      error
	deleteErr    error
	staleBefore  time.Time
	listed       bool
}

func (f *fakeCheckpointRepo) StaleCallCheckpoints(_ context.Context, before time.Time, _ int) ([]cdr.Record, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.listed = true
	f.staleBefore = before
	if f.listErr != nil {
		return nil, f.listErr
	}
	return append([]cdr.Record(nil), f.calls...), nil
}

func (f *fakeCheckpointRepo) DeleteCallCheckpoint(_ context.Context, node, callID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.deleteErr != nil {
		return f.deleteErr
	}
	f.deletedCalls = append(f.deletedCalls, node+"/"+callID)
	return nil
}

func (f *fakeCheckpointRepo) StaleQueueAttemptCheckpoints(_ context.Context, _ time.Time) ([]cdr.QueueAttemptRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]cdr.QueueAttemptRecord(nil), f.attempts...), nil
}

func (f *fakeCheckpointRepo) DeleteQueueAttemptCheckpoint(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.deleteErr != nil {
		return f.deleteErr
	}
	f.deletedAtts = append(f.deletedAtts, id)
	return nil
}

type fakeChannelLister struct {
	channels map[string][]string
	ok       map[string]bool
}

func (f *fakeChannelLister) Channels(_ context.Context, node string) ([]string, bool) {
	if f.ok != nil {
		if value, exists := f.ok[node]; exists {
			return f.channels[node], value
		}
	}
	channels, exists := f.channels[node]
	return channels, exists
}

type captureCallRepo struct {
	mu      sync.Mutex
	records map[string]cdr.Record
}

func newCaptureCallRepo() *captureCallRepo { return &captureCallRepo{records: map[string]cdr.Record{}} }

func (r *captureCallRepo) AppendFinalCall(_ context.Context, record cdr.Record) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.records[record.Call.CallID] = record
	return nil
}

func (r *captureCallRepo) get(id string) (cdr.Record, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	record, ok := r.records[id]
	return record, ok
}

type discardQueueRepo struct{}

func (discardQueueRepo) AppendFinalQueueAttempt(context.Context, cdr.QueueAttemptRecord) error {
	return nil
}
func (discardQueueRepo) AppendFinalQueueAttempts(context.Context, []cdr.QueueAttemptRecord) error {
	return nil
}

func testJanitor(t *testing.T, checkpoints cdr.CheckpointRepository, channels cdr.ChannelLister) (*Janitor, *Writer, *captureCallRepo) {
	t.Helper()
	repo := newCaptureCallRepo()
	writer := NewWriter(repo, slog.New(slog.NewTextHandler(io.Discard, nil)), WriterOptions{
		FlushInterval: 5 * time.Millisecond, FinalFlushDelay: time.Millisecond,
	})
	writer.Start()
	attempts := NewQueueAttemptWriter(discardQueueRepo{}, slog.New(slog.NewTextHandler(io.Discard, nil)), QueueAttemptWriterOptions{
		FlushInterval: 5 * time.Millisecond, FinalFlushDelay: time.Millisecond,
	})
	attempts.Start()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = writer.Close(ctx)
		_ = attempts.Close(ctx)
	})
	return NewJanitor(JanitorOptions{
		Checkpoints: checkpoints,
		Calls:       writer,
		Attempts:    attempts,
		Channels:    channels,
		Logger:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		StaleAfter:  time.Hour,
		Interval:    time.Minute,
		Now:         func() time.Time { return time.Unix(6000, 0) },
	}), writer, repo
}

func activeRecord(node, callID string, started time.Time) cdr.Record {
	return cdr.Record{
		Call: cdr.CallRecord{
			Node: node, CallID: callID, Domain: "example.com", State: "answered",
			StartedAt: started, AnsweredAt: started.Add(time.Second),
		},
		Legs: []cdr.LegRecord{{
			Node: node, CallID: callID, LegID: "leg-" + callID, Domain: "example.com",
			State: "answered", StartedAt: started.Add(time.Second),
		}},
	}
}

func waitCaptured(t *testing.T, repo *captureCallRepo, id string) cdr.Record {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if record, ok := repo.get(id); ok {
			return record
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("record %s was not written", id)
	return cdr.Record{}
}

func TestJanitorFinalizesStaleCheckpointsMissingFromNode(t *testing.T) {
	repo := &fakeCheckpointRepo{calls: []cdr.Record{
		activeRecord("fs1", "alive", time.Unix(1, 0)),
		activeRecord("fs1", "gone", time.Unix(2, 0)),
		activeRecord("fs2", "gone-2", time.Unix(3, 0)),
	}}
	channels := &fakeChannelLister{channels: map[string][]string{
		"fs1": {"alive"},
		"fs2": {},
	}}
	janitor, _, calls := testJanitor(t, repo, channels)
	result, err := janitor.Once(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if result.Scanned != 3 || result.Live != 1 || result.Marked != 2 || result.Errors != 0 {
		t.Fatalf("unexpected result: %+v", result)
	}
	if want := time.Unix(6000-3600, 0); !repo.staleBefore.Equal(want) {
		t.Fatalf("before = %v, want %v", repo.staleBefore, want)
	}
	for _, id := range []string{"gone", "gone-2"} {
		record := waitCaptured(t, calls, id)
		if !record.Final || record.Call.EndReason != cdr.EndReasonInterrupted || record.Call.HangupCause != cdr.CauseStaleCleanup {
			t.Fatalf("unexpected recovered record: %+v", record)
		}
		if record.Call.HangupAt.IsZero() || len(record.Legs) != 1 || record.Legs[0].State != "ended" {
			t.Fatalf("unexpected recovered legs: %+v", record)
		}
	}
	if _, ok := calls.get("alive"); ok {
		t.Fatal("live call must not be finalized")
	}
}

func TestJanitorSkipsUnavailableNode(t *testing.T) {
	repo := &fakeCheckpointRepo{calls: []cdr.Record{activeRecord("fs1", "call-1", time.Unix(1, 0))}}
	channels := &fakeChannelLister{
		channels: map[string][]string{"fs1": {}},
		ok:       map[string]bool{"fs1": false},
	}
	janitor, _, calls := testJanitor(t, repo, channels)
	result, err := janitor.Once(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if result.Marked != 0 || len(repo.deletedCalls) != 0 {
		t.Fatalf("unexpected marks: %+v %v", result, repo.deletedCalls)
	}
	if _, ok := calls.get("call-1"); ok {
		t.Fatal("call on unavailable node must not be finalized")
	}
}

func TestJanitorCountsDeleteErrors(t *testing.T) {
	repo := &fakeCheckpointRepo{
		calls:     []cdr.Record{activeRecord("fs1", "call-1", time.Unix(1, 0))},
		deleteErr: errors.New("db down"),
	}
	channels := &fakeChannelLister{channels: map[string][]string{"fs1": {}}}
	janitor, _, _ := testJanitor(t, repo, channels)
	result, err := janitor.Once(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if result.Errors != 1 || result.Marked != 0 {
		t.Fatalf("unexpected result: %+v", result)
	}
}

func TestJanitorRecoversStaleQueueAttempt(t *testing.T) {
	repo := &fakeCheckpointRepo{attempts: []cdr.QueueAttemptRecord{{
		ID: "attempt-1", Domain: "example.com", Node: "fs1", CallID: "call-1",
		QueueName: "support", EnqueuedAt: time.Unix(1, 0), Result: "in_progress",
	}}}
	channels := &fakeChannelLister{channels: map[string][]string{}}
	janitor, _, _ := testJanitor(t, repo, channels)
	result, err := janitor.Once(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if result.Marked != 1 || len(repo.deletedAtts) != 1 {
		t.Fatalf("unexpected result: %+v deleted=%v", result, repo.deletedAtts)
	}
}

func TestJanitorDisabledWithoutThreshold(t *testing.T) {
	repo := &fakeCheckpointRepo{calls: []cdr.Record{activeRecord("fs1", "call-1", time.Unix(1, 0))}}
	janitor := NewJanitor(JanitorOptions{
		Checkpoints: repo,
		Channels:    &fakeChannelLister{},
		Logger:      slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	result, err := janitor.Once(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if repo.listed || result.Scanned != 0 {
		t.Fatalf("janitor should be disabled: %+v", result)
	}
}
