package cdr

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
)

type fakeFlowRepo struct {
	mutex               sync.Mutex
	records             []FlowRecord
	failures            int
	attempts            int
	failFlowNodeID      string
	permanentFlowNodeID string
}

func (r *fakeFlowRepo) InsertFlow(_ context.Context, record FlowRecord) error {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	r.attempts++
	if r.failures > 0 {
		r.failures--
		return errors.New("write failed")
	}
	if record.FlowNodeID == r.permanentFlowNodeID {
		return &mysql.MySQLError{Number: 1406, Message: "Data too long"}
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
	writer.Enqueue(FlowRecord{CallID: "call-1", FlowNodeID: "welcome", Title: "welcome", Runnable: "playback"})
	writer.Enqueue(FlowRecord{CallID: "call-1", FlowNodeID: "menu", Title: "menu", Runnable: "menu"})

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
	writer.Enqueue(FlowRecord{CallID: "call-1", FlowNodeID: "menu", Title: "menu", Runnable: "menu"})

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
	pending := []FlowRecord{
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
	pending := []FlowRecord{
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
