package pipeline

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

	"github.com/sjlit/opencc/internal/cdr"
)

type fakeFlowRepo struct {
	mutex               sync.Mutex
	records             []cdr.FlowRecord
	failures            int
	attempts            int
	failFlowNodeID      string
	permanentFlowNodeID string
}

func (r *fakeFlowRepo) InsertFlow(_ context.Context, record cdr.FlowRecord) error {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	r.attempts++
	if r.failures > 0 {
		r.failures--
		return errors.New("write failed")
	}
	if record.FlowNodeID == r.permanentFlowNodeID {
		return fmt.Errorf("%w: data too long", cdr.ErrPermanent)
	}
	if record.FlowNodeID == r.failFlowNodeID {
		return errors.New("poison record")
	}
	r.records = append(r.records, record)
	return nil
}

func TestFlowWriterDrainsOnClose(t *testing.T) {
	repo := &fakeFlowRepo{}
	writer := NewFlowWriter(repo, slog.New(slog.NewTextHandler(io.Discard, nil)))
	writer.Start()
	writer.Enqueue(cdr.FlowRecord{CallID: "call-1", FlowNodeID: "welcome", Title: "welcome", Runnable: "playback"})
	writer.Enqueue(cdr.FlowRecord{CallID: "call-1", FlowNodeID: "menu", Title: "menu", Runnable: "menu"})

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := writer.Close(ctx); err != nil {
		t.Fatal(err)
	}
	repo.mutex.Lock()
	defer repo.mutex.Unlock()
	if len(repo.records) != 2 {
		t.Fatalf("records = %+v", repo.records)
	}
	if repo.records[0].FlowNodeID != "welcome" || repo.records[1].FlowNodeID != "menu" {
		t.Fatalf("records out of order: %+v", repo.records)
	}
}

func TestFlowWriterRetriesDuringClose(t *testing.T) {
	repo := &fakeFlowRepo{failures: 1}
	writer := NewFlowWriter(repo, slog.New(slog.NewTextHandler(io.Discard, nil)))
	writer.Start()
	writer.Enqueue(cdr.FlowRecord{CallID: "call-1", FlowNodeID: "menu", Title: "menu", Runnable: "menu"})

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := writer.Close(ctx); err != nil {
		t.Fatal(err)
	}
	repo.mutex.Lock()
	defer repo.mutex.Unlock()
	if len(repo.records) != 1 {
		t.Fatalf("records = %+v", repo.records)
	}
	if repo.attempts < 2 {
		t.Fatalf("attempts = %d, want retry during close", repo.attempts)
	}
}

func TestFlowWriterPoisonRecordDoesNotBlockOthers(t *testing.T) {
	repo := &fakeFlowRepo{failFlowNodeID: "bad"}
	writer := NewFlowWriter(repo, slog.New(slog.NewTextHandler(io.Discard, nil)))
	pending := []cdr.FlowRecord{
		{CallID: "call-1", FlowNodeID: "good-1"},
		{CallID: "call-1", FlowNodeID: "bad"},
		{CallID: "call-1", FlowNodeID: "good-2"},
	}

	pending, ok := writer.flush(pending)
	if ok {
		t.Fatal("first flush should stop at the poison record")
	}
	pending, ok = writer.flush(pending)
	if ok {
		t.Fatal("second flush should still fail on the poison record")
	}
	if len(pending) != 1 || pending[0].FlowNodeID != "bad" {
		t.Fatalf("pending = %+v, want only the poison record", pending)
	}

	repo.mutex.Lock()
	defer repo.mutex.Unlock()
	if len(repo.records) != 2 || repo.records[0].FlowNodeID != "good-1" || repo.records[1].FlowNodeID != "good-2" {
		t.Fatalf("good records were blocked: %+v", repo.records)
	}
}

func TestFlowWriterDropsPermanentDataError(t *testing.T) {
	repo := &fakeFlowRepo{permanentFlowNodeID: "too-long"}
	writer := NewFlowWriter(repo, slog.New(slog.NewTextHandler(io.Discard, nil)))
	pending := []cdr.FlowRecord{
		{CallID: "call-1", FlowNodeID: "too-long"},
		{CallID: "call-1", FlowNodeID: "good"},
	}
	pending, ok := writer.flush(pending)
	if !ok || len(pending) != 0 {
		t.Fatalf("permanent error should be dropped: pending=%+v ok=%v", pending, ok)
	}
	repo.mutex.Lock()
	defer repo.mutex.Unlock()
	if len(repo.records) != 1 || repo.records[0].FlowNodeID != "good" {
		t.Fatalf("records = %+v", repo.records)
	}
}

func TestFlowWriterReplaysSpoolAfterRestart(t *testing.T) {
	dir := t.TempDir()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	first := NewFlowWriter(&fakeFlowRepo{}, logger, FlowWriterOptions{SpoolDir: dir})
	record := cdr.FlowRecord{
		CallID: "call-1", FlowNodeID: "menu", Title: "menu", Runnable: "menu",
		ExecID: "exec-1", Node: "fs1", StartedAt: time.Now(),
	}
	first.Enqueue(record)
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("spool entries = %d err=%v, want 1", len(entries), err)
	}

	repo := &fakeFlowRepo{}
	second := NewFlowWriter(repo, logger, FlowWriterOptions{SpoolDir: dir})
	second.Start()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := second.Close(ctx); err != nil {
		t.Fatal(err)
	}
	repo.mutex.Lock()
	if len(repo.records) != 1 || repo.records[0].ExecID != "exec-1" {
		t.Fatalf("replayed records = %+v", repo.records)
	}
	repo.mutex.Unlock()
	entries, err = os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("spool entries after commit = %d err=%v, want 0", len(entries), err)
	}
}

type fakeFlowBatchRepo struct {
	*fakeFlowRepo
	batches int
}

func (r *fakeFlowBatchRepo) InsertFlows(_ context.Context, records []cdr.FlowRecord) error {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	r.attempts++
	r.batches++
	if r.failures > 0 {
		r.failures--
		return errors.New("batch write failed")
	}
	for _, record := range records {
		if record.FlowNodeID == r.permanentFlowNodeID {
			return fmt.Errorf("%w: data too long", cdr.ErrPermanent)
		}
		if record.FlowNodeID == r.failFlowNodeID {
			return errors.New("poison record")
		}
	}
	r.records = append(r.records, records...)
	return nil
}

func TestFlowWriterBatchesMultipleRecords(t *testing.T) {
	repo := &fakeFlowBatchRepo{fakeFlowRepo: &fakeFlowRepo{}}
	writer := NewFlowWriter(repo, slog.New(slog.NewTextHandler(io.Discard, nil)))
	writer.Start()
	for i := 0; i < 100; i++ {
		writer.Enqueue(cdr.FlowRecord{
			CallID:     "call-1",
			FlowNodeID: fmt.Sprintf("node-%03d", i),
			Title:      "node",
			Runnable:   "playback",
		})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := writer.Close(ctx); err != nil {
		t.Fatal(err)
	}
	repo.mutex.Lock()
	defer repo.mutex.Unlock()
	if len(repo.records) != 100 {
		t.Fatalf("records = %d, want 100", len(repo.records))
	}
	if repo.batches > 4 {
		t.Fatalf("batches = %d, want at most 4", repo.batches)
	}
}

func TestFlowWriterBatchFailureFallsBackToPerRecord(t *testing.T) {
	repo := &fakeFlowBatchRepo{fakeFlowRepo: &fakeFlowRepo{permanentFlowNodeID: "bad"}}
	writer := NewFlowWriter(repo, slog.New(slog.NewTextHandler(io.Discard, nil)))
	writer.Start()
	writer.Enqueue(cdr.FlowRecord{CallID: "call-1", FlowNodeID: "good-1"})
	writer.Enqueue(cdr.FlowRecord{CallID: "call-1", FlowNodeID: "bad"})
	writer.Enqueue(cdr.FlowRecord{CallID: "call-1", FlowNodeID: "good-2"})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := writer.Close(ctx); err != nil {
		t.Fatal(err)
	}
	repo.mutex.Lock()
	defer repo.mutex.Unlock()
	if len(repo.records) != 2 {
		t.Fatalf("records = %+v, want two good records", repo.records)
	}
	if repo.batches == 0 {
		t.Fatal("expected batch attempt before per-record fallback")
	}
}
