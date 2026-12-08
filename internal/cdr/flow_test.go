package cdr

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"
)

type fakeFlowRepo struct {
	mutex   sync.Mutex
	records []FlowRecord
}

func (r *fakeFlowRepo) InsertFlow(_ context.Context, record FlowRecord) error {
	r.mutex.Lock()
	r.records = append(r.records, record)
	r.mutex.Unlock()
	return nil
}

func TestFlowWriterDrainsOnClose(t *testing.T) {
	repo := &fakeFlowRepo{}
	writer := NewFlowWriter(repo, slog.New(slog.NewTextHandler(io.Discard, nil)))
	writer.Start()
	writer.Enqueue(FlowRecord{CallUUID: "call-1", NodeID: "welcome", Name: "welcome", Type: "playback"})
	writer.Enqueue(FlowRecord{CallUUID: "call-1", NodeID: "menu", Name: "menu", Type: "menu"})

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
	if repo.records[0].NodeID != "welcome" || repo.records[1].NodeID != "menu" {
		t.Fatalf("records out of order: %+v", repo.records)
	}
}
