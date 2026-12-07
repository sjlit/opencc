package telephony

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/esl/fake"
)

func TestServiceHangupErrors(t *testing.T) {
	ctx := context.Background()
	mgr := NewManager(ctx, testLogger())
	defer mgr.Close()
	svc := NewService(mgr, esl.NewNodeManager(16), testLogger())

	if err := svc.Hangup(ctx, CallKey{Node: "fs1", ID: "missing"}, ""); !errors.Is(err, ErrCallNotFound) {
		t.Fatalf("expected ErrCallNotFound, got %v", err)
	}

	mgr.HandleEvent(eventOnNode("CHANNEL_CREATE", "leg-1", "call-1", "fs1"))
	waitFor(t, time.Second, func() bool { return mgr.Count() == 1 })
	call, ok := mgr.Get(CallKey{Node: "fs1", ID: "call-1"})
	if !ok {
		t.Fatal("call not found")
	}
	waitFor(t, time.Second, func() bool { return len(call.Snapshot().LegDetails) == 1 })

	if err := svc.Hangup(ctx, CallKey{Node: "fs1", ID: "call-1"}, ""); !errors.Is(err, ErrNodeUnavailable) {
		t.Fatalf("expected ErrNodeUnavailable, got %v", err)
	}
}

func TestServiceHangup(t *testing.T) {
	server, err := fake.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	client := esl.NewClient(esl.Options{
		Name:           "fs1",
		Addr:           server.Addr(),
		Password:       "test",
		EventBuffer:    16,
		WriterPool:     1,
		CommandTimeout: time.Second,
		Logger:         testLogger(),
	})
	nodes := esl.NewNodeManager(16, client)
	if err := nodes.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer nodes.Close()

	mgr := NewManager(ctx, testLogger())
	defer mgr.Close()
	mgr.HandleEvent(eventOnNode("CHANNEL_CREATE", "leg-1", "call-1", "fs1"))
	waitFor(t, time.Second, func() bool { return mgr.Count() == 1 })
	call, ok := mgr.Get(CallKey{Node: "fs1", ID: "call-1"})
	if !ok {
		t.Fatal("call not found")
	}
	waitFor(t, time.Second, func() bool { return len(call.Snapshot().LegDetails) == 1 })

	svc := NewService(mgr, nodes, testLogger())
	if err := svc.Hangup(ctx, CallKey{Node: "fs1", ID: "call-1"}, "USER_BUSY"); err != nil {
		t.Fatalf("hangup failed: %v", err)
	}
}
