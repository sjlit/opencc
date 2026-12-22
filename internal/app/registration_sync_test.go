package app

import (
	"fmt"
	"io"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/esl/fake"
	"github.com/sjlit/opencc/internal/telephony"
)

func TestSyncNodeRegistrationsPrunesStaleEntries(t *testing.T) {
	server, err := fake.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()

	expires := time.Now().Add(time.Hour).Unix()
	server.APIHandler = func(command string) (string, error) {
		if command != "show registrations as json" {
			return "+OK", nil
		}
		return fmt.Sprintf(`[{"reg_user":"1001","realm":"example.com","url":"sofia/default/sip:1001@192.0.2.1:5060","network_ip":"192.0.2.1","network_port":"5060","expires":"%d"}]`, expires), nil
	}

	ctx := t.Context()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	client := esl.NewClient(esl.Options{
		Name: "fs1", Addr: server.Addr(), Password: "test",
		EventBuffer: 16, WriterPool: 1, CommandTimeout: time.Second, Logger: logger,
	})
	nodes := esl.NewNodeManager(16, client)
	if err = nodes.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer nodes.Close()

	calls := telephony.NewManager(ctx, logger)
	defer calls.Close()
	calls.Devices().SetRegistration("example.com", "1002", telephony.Registration{Registrar: "fs1"})

	app := &App{calls: calls, nodes: nodes, logger: logger}
	synced, err := app.syncNodeRegistrations(ctx, "fs1", true)
	if err != nil {
		t.Fatal(err)
	}
	if synced != 1 {
		t.Fatalf("synced = %d, want 1", synced)
	}
	if _, ok := calls.Devices().Registration("example.com", "1001"); !ok {
		t.Fatal("registration 1001 should be present")
	}
	if _, ok := calls.Devices().Registration("example.com", "1002"); ok {
		t.Fatal("stale registration 1002 should be removed")
	}
}

func TestReconcileNodeRegistrationsRetriesTransientFailure(t *testing.T) {
	server, err := fake.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()

	expires := time.Now().Add(time.Hour).Unix()
	var attempts atomic.Int32
	server.APIHandler = func(command string) (string, error) {
		if command != "show registrations as json" {
			return "+OK", nil
		}
		if attempts.Add(1) == 1 {
			return "", fmt.Errorf("temporary esl failure")
		}
		return fmt.Sprintf(`[{"reg_user":"1001","realm":"example.com","url":"sofia/default/sip:1001@192.0.2.1:5060","network_ip":"192.0.2.1","network_port":"5060","expires":"%d"}]`, expires), nil
	}

	ctx := t.Context()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	client := esl.NewClient(esl.Options{
		Name: "fs1", Addr: server.Addr(), Password: "test",
		EventBuffer: 16, WriterPool: 1, CommandTimeout: time.Second, Logger: logger,
	})
	nodes := esl.NewNodeManager(16, client)
	if err = nodes.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer nodes.Close()

	calls := telephony.NewManager(ctx, logger)
	defer calls.Close()
	app := &App{calls: calls, nodes: nodes, logger: logger}

	previousDelay := reconnectSyncRetryDelay
	reconnectSyncRetryDelay = time.Millisecond
	t.Cleanup(func() { reconnectSyncRetryDelay = previousDelay })

	app.reconcileNodeRegistrations(ctx, "fs1")
	if attempts.Load() < 2 {
		t.Fatalf("attempts = %d, want at least 2", attempts.Load())
	}
	if _, ok := calls.Devices().Registration("example.com", "1001"); !ok {
		t.Fatal("registration was not applied after retry")
	}
}

func TestSyncNodeRegistrationsKeepsStateOnQueryFailure(t *testing.T) {
	server, err := fake.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	server.APIHandler = func(command string) (string, error) {
		if command == "show registrations as json" {
			return "", fmt.Errorf("esl unavailable")
		}
		return "+OK", nil
	}

	ctx := t.Context()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	client := esl.NewClient(esl.Options{
		Name: "fs1", Addr: server.Addr(), Password: "test",
		EventBuffer: 16, WriterPool: 1, CommandTimeout: time.Second, Logger: logger,
	})
	nodes := esl.NewNodeManager(16, client)
	if err = nodes.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer nodes.Close()

	calls := telephony.NewManager(ctx, logger)
	defer calls.Close()
	calls.Devices().SetRegistration("example.com", "1001", telephony.Registration{Registrar: "fs1"})

	app := &App{calls: calls, nodes: nodes, logger: logger}
	synced, err := app.syncNodeRegistrations(ctx, "fs1", true)
	if err == nil {
		t.Fatal("expected query error")
	}
	if synced != 0 {
		t.Fatalf("synced = %d, want 0", synced)
	}
	if _, ok := calls.Devices().Registration("example.com", "1001"); !ok {
		t.Fatal("registration must survive a failed reconciliation query")
	}
}

func TestIsGoneChannelError(t *testing.T) {
	cases := []struct {
		err  error
		want bool
	}{
		{fmt.Errorf("invalid session id [abc]"), true},
		{fmt.Errorf("No such channel!"), true},
		{fmt.Errorf("timeout"), false},
		{nil, false},
	}
	for _, tc := range cases {
		if got := esl.IsGoneChannel(tc.err); got != tc.want {
			t.Fatalf("esl.IsGoneChannel(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
}
