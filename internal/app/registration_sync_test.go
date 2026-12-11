package app

import (
	"fmt"
	"io"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/config"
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

func TestSelectOrphanChannelsHonorsWindowAndLocalLegs(t *testing.T) {
	lower := time.Unix(1700000100, 0)
	upper := time.Unix(1700000200, 0)
	channels := []esl.ChannelInfo{
		{UUID: "local", CreatedEpoch: lower.Add(10 * time.Second).Unix()},
		{UUID: "too-old", CreatedEpoch: lower.Add(-time.Second).Unix()},
		{UUID: "orphan-1", CreatedEpoch: lower.Add(10 * time.Second).Unix()},
		{UUID: "too-new", CreatedEpoch: upper.Unix()},
		{UUID: "no-create-time"},
		{UUID: "", CreatedEpoch: lower.Add(10 * time.Second).Unix()},
	}
	localLegs := map[string]struct{}{"local": {}}
	orphans := selectOrphanChannels(channels, localLegs, lower, upper)
	if len(orphans) != 1 || orphans[0].UUID != "orphan-1" {
		t.Fatalf("orphans = %+v", orphans)
	}
}

func TestReconcileNodeAfterReconnectClosesCallsCreatedBeforeConnection(t *testing.T) {
	server, err := fake.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	server.APIHandler = func(command string) (string, error) {
		switch command {
		case "show channels as json":
			return `{"row_count":0}`, nil
		default:
			return "OK", nil
		}
	}

	ctx := t.Context()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	forced := make(chan telephony.CallInfo, 1)
	calls := telephony.NewManager(ctx, logger, telephony.ManagerOptions{
		ReconcileGrace: time.Hour,
		ForceHangup: func(info telephony.CallInfo) {
			for _, leg := range info.Legs {
				if leg.ForceClosed {
					forced <- info
					return
				}
			}
		},
	})
	defer calls.Close()

	event := esl.NewEvent()
	event.Node = "fs1"
	event.Set("Event-Name", "CHANNEL_CREATE")
	event.Set("Unique-ID", "leg-old")
	event.Set("variable_cc_call_uuid", "call-old")
	event.Set("variable_cc_call_id", "call-old")
	calls.HandleEvent(event)
	deadline := time.Now().Add(time.Second)
	for calls.Count() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if calls.Count() == 0 {
		t.Fatal("call was not created")
	}

	client := esl.NewClient(esl.Options{
		Name: "fs1", Addr: server.Addr(), Password: "test",
		EventBuffer: 16, WriterPool: 1, CommandTimeout: time.Second, Logger: logger,
	})
	nodes := esl.NewNodeManager(16, client)
	if err = nodes.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer nodes.Close()

	cfg := config.Default()
	app := &App{cfg: cfg, logger: logger, calls: calls, nodes: nodes}
	app.reconcileNodeAfterReconnect(ctx, "fs1")

	deadline = time.Now().Add(time.Second)
	for calls.Count() > 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if calls.Count() != 0 {
		t.Fatal("stale call was not closed")
	}
	select {
	case info := <-forced:
		t.Fatalf("force hangup should be skipped: %+v", info)
	default:
	}
}

func TestCleanupOrphanChannelsHangsUpOnlyWindowMatches(t *testing.T) {
	server, err := fake.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	var hung []string
	server.SendMsgHandler = func(uuid string, headers map[string]string) error {
		hung = append(hung, uuid)
		return nil
	}

	ctx := t.Context()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	client := esl.NewClient(esl.Options{
		Name: "fs1", Addr: server.Addr(), Password: "test",
		EventBuffer: 8, WriterPool: 1, CommandTimeout: time.Second, Logger: logger,
	})
	if err = client.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	calls := telephony.NewManager(ctx, logger)
	defer calls.Close()
	cfg := config.Default()
	cfg.FreeSWITCH.Reconnect.OrphanPolicy = config.OrphanPolicyHangup
	cfg.FreeSWITCH.Reconnect.OrphanLookback = config.Duration{Duration: 2 * time.Second}
	cfg.FreeSWITCH.Reconnect.OrphanSettle = config.Duration{Duration: 0}
	app := &App{cfg: cfg, logger: logger, calls: calls}

	now := time.Unix(1700000000, 0)
	stats := esl.Stats{
		LastEventAt:    now.Add(-time.Second),
		ConnectedAt:    now.Add(5 * time.Second),
		DisconnectedAt: now.Add(-time.Second),
	}
	channels := []esl.ChannelInfo{
		{UUID: "orphan", CreatedEpoch: now.Add(time.Second).Unix()},
		{UUID: "new", CreatedEpoch: now.Add(5 * time.Second).Unix()},
	}
	app.cleanupOrphanChannels(ctx, "fs1", client, channels, stats, stats.ConnectedAt)
	if len(hung) != 1 || hung[0] != "orphan" {
		t.Fatalf("hung = %v, want [orphan]", hung)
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
		if got := isGoneChannelError(tc.err); got != tc.want {
			t.Fatalf("isGoneChannelError(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
}

func TestReconcileNodeAfterReconnectRetriesChannelListing(t *testing.T) {
	server, err := fake.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()

	var attempts atomic.Int32
	server.APIHandler = func(command string) (string, error) {
		if command == "show channels as json" {
			if attempts.Add(1) == 1 {
				return "", fmt.Errorf("temporary channel query failure")
			}
			return `{"row_count":0}`, nil
		}
		return "OK", nil
	}

	ctx := t.Context()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	previousDelay := reconnectChannelQueryRetryDelay
	reconnectChannelQueryRetryDelay = time.Millisecond
	t.Cleanup(func() { reconnectChannelQueryRetryDelay = previousDelay })
	client := esl.NewClient(esl.Options{
		Name: "fs1", Addr: server.Addr(), Password: "test",
		EventBuffer: 8, WriterPool: 1, CommandTimeout: time.Second, Logger: logger,
	})
	if err = client.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	calls := telephony.NewManager(ctx, logger)
	defer calls.Close()
	app := &App{cfg: config.Default(), logger: logger, calls: calls, nodes: nil}
	channels, err := app.queryNodeChannelsWithRetry(ctx, client)
	if err != nil {
		t.Fatalf("channel query retry failed: %v", err)
	}
	if len(channels) != 0 {
		t.Fatalf("channels = %d, want 0", len(channels))
	}
	if attempts.Load() < 2 {
		t.Fatalf("attempts = %d, want at least 2", attempts.Load())
	}
}

func TestStaleCallKeysMarksOnlyCallsWithMissingActiveLegs(t *testing.T) {
	calls := []telephony.CallInfo{
		{CallID: "missing", Node: "fs1", Legs: []telephony.LegInfo{{LegID: "missing-leg", State: string(telephony.LegBridged)}}},
		{CallID: "live", Node: "fs1", Legs: []telephony.LegInfo{{LegID: "live-leg", State: string(telephony.LegBridged)}}},
		{CallID: "partial", Node: "fs1", Legs: []telephony.LegInfo{
			{LegID: "missing-leg-2", State: string(telephony.LegBridged)},
			{LegID: "live-leg-2", State: string(telephony.LegBridged)},
		}},
		{CallID: "ended", Node: "fs1", Legs: []telephony.LegInfo{{LegID: "ended-leg", State: string(telephony.LegEnded)}}},
	}
	stale := staleCallKeys(calls, map[string]struct{}{"live-leg": {}, "live-leg-2": {}})
	if len(stale) != 1 {
		t.Fatalf("stale = %v, want only missing", stale)
	}
	if _, ok := stale[telephony.CallKey{Node: "fs1", ID: "missing"}]; !ok {
		t.Fatalf("missing call not marked: %v", stale)
	}
}
