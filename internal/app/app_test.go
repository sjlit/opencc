package app

import (
	"context"
	"io"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/config"
	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/esl/fake"
	"github.com/sjlit/opencc/internal/httpapi"
	"github.com/sjlit/opencc/internal/telephony"
)

func TestRunShutdownWithoutNodes(t *testing.T) {
	cfg := config.Default()
	cfg.HTTP.Addr = "127.0.0.1:0"
	cfg.HTTP.ShutdownTimeout = config.Duration{Duration: time.Second}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	a := &App{
		cfg:    cfg,
		logger: log,
		api:    httpapi.New(httpapi.Deps{Config: cfg, Logger: log}),
	}

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := a.Run(ctx); err != nil {
		t.Fatalf("run failed: %v", err)
	}
}

func TestCloseHangsUpCallsBeforeNodes(t *testing.T) {
	server, err := fake.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx := t.Context()
	client := esl.NewClient(esl.Options{
		Name: "fs1", Addr: server.Addr(), Password: "test",
		EventBuffer: 16, WriterPool: 1, CommandTimeout: time.Second, Logger: log,
	})
	nodes := esl.NewNodeManager(16, client)
	if err = nodes.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		nodes.Close()
		server.Close()
	})

	var connected atomic.Bool
	calls := telephony.NewManager(ctx, log, telephony.ManagerOptions{
		ForceHangup: func(info telephony.CallInfo) {
			if node, ok := nodes.Get(info.Node); ok && node.Connected() {
				connected.Store(true)
			}
		},
	})
	t.Cleanup(calls.Close)

	e := esl.NewEvent()
	e.Node = "fs1"
	e.Set("Event-Name", "CHANNEL_CREATE")
	e.Set("Unique-ID", "leg-1")
	e.Set("variable_cc_call_uuid", "call-1")
	e.Set("variable_cc_call_id", "call-1")
	calls.HandleEvent(e)
	deadline := time.Now().Add(time.Second)
	for calls.Count() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if calls.Count() == 0 {
		t.Fatal("call was not created")
	}

	a := &App{cfg: config.Default(), logger: log, calls: calls, nodes: nodes}
	a.close()
	if !connected.Load() {
		t.Fatal("force hangup ran after the ESL nodes were closed")
	}
}
