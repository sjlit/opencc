package noderecovery

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/config"
	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/esl/fake"
	tpruntime "github.com/sjlit/opencc/internal/telephony/runtime"
	tptypes "github.com/sjlit/opencc/internal/telephony/types"
)

type fakeNodeChannels struct {
	mu       sync.Mutex
	channels map[string]struct{}
	hangups  []string
	listErr  error
}

func newFakeNodeChannels(ids ...string) *fakeNodeChannels {
	f := &fakeNodeChannels{channels: make(map[string]struct{}, len(ids))}
	for _, id := range ids {
		f.channels[id] = struct{}{}
	}
	return f
}

func (f *fakeNodeChannels) handler(command string) (string, error) {
	if command != "show channels as json" {
		return "OK", nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listErr != nil {
		return "", f.listErr
	}
	if len(f.channels) == 0 {
		return `{"row_count":0}`, nil
	}
	body := "["
	first := true
	for id := range f.channels {
		if !first {
			body += ","
		}
		first = false
		body += fmt.Sprintf(`{"uuid":%q}`, id)
	}
	return body + "]", nil
}

func (f *fakeNodeChannels) hangup(uuid string, _ map[string]string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hangups = append(f.hangups, uuid)
	delete(f.channels, uuid)
	return nil
}

func (f *fakeNodeChannels) addChannel(id string) {
	f.mu.Lock()
	f.channels[id] = struct{}{}
	f.mu.Unlock()
}

func (f *fakeNodeChannels) setListError(err error) {
	f.mu.Lock()
	f.listErr = err
	f.mu.Unlock()
}

func (f *fakeNodeChannels) snapshotHangups() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.hangups...)
}

type recoveryTestApp struct {
	recovery *NodeRecovery
	calls    *tpruntime.Manager
}

func newRecoveryTestApp(t *testing.T, channels *fakeNodeChannels) (*recoveryTestApp, *esl.NodeManager) {
	t.Helper()
	server, err := fake.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server.APIHandler = channels.handler
	server.SendMsgHandler = func(uuid string, headers map[string]string) error {
		return channels.hangup(uuid, headers)
	}
	ctx := t.Context()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	client := esl.NewClient(esl.Options{
		Name: "fs1", Addr: server.Addr(), Password: "test",
		EventBuffer: 16, WriterPool: 2, CommandTimeout: time.Second, Logger: logger,
	})
	nodes := esl.NewNodeManager(16, client)
	if err := nodes.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		nodes.Close()
		_ = server.Close()
	})
	calls := tpruntime.NewManager(ctx, logger)
	t.Cleanup(calls.Close)
	cfg := config.Default()
	cfg.FreeSWITCH.Nodes = []config.Node{{Name: "fs1", Addr: server.Addr(), Password: "test"}}
	recovery := New(cfg, logger, nodes, calls, nil)
	app := &recoveryTestApp{recovery: recovery, calls: calls}
	return app, nodes
}

func withFastRecovery(t *testing.T) {
	t.Helper()
	oldPoll, oldQuiet, oldDelay, oldStatus := recoveryPollInterval, recoveryQuietPeriod, recoveryRetryDelay, recoveryStatusInterval
	recoveryPollInterval = 5 * time.Millisecond
	recoveryQuietPeriod = 15 * time.Millisecond
	recoveryRetryDelay = 5 * time.Millisecond
	recoveryStatusInterval = 10 * time.Millisecond
	t.Cleanup(func() {
		recoveryPollInterval, recoveryQuietPeriod, recoveryRetryDelay, recoveryStatusInterval = oldPoll, oldQuiet, oldDelay, oldStatus
	})
}

func TestNodeRecoveryCleansStartupChannelsBeforeReady(t *testing.T) {
	withFastRecovery(t)
	channels := newFakeNodeChannels("startup-1", "startup-2")
	app, _ := newRecoveryTestApp(t, channels)
	ctx := t.Context()
	go app.recovery.Run(ctx)

	// Node is blocked while recovery is running.
	if app.recovery.AllReady() {
		t.Fatal("node must not be ready before startup cleanup")
	}
	event := esl.NewEvent()
	event.Node = "fs1"
	event.Set("Event-Name", "CHANNEL_CREATE")
	event.Set("Unique-ID", "new-while-recovering")
	event.Set("variable_cc_call_id", "new-while-recovering")
	app.calls.HandleEvent(event)
	if app.calls.Count() != 0 {
		t.Fatal("events must be ignored while node is recovering")
	}

	deadline := time.Now().Add(2 * time.Second)
	for !app.recovery.AllReady() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !app.recovery.AllReady() {
		t.Fatalf("node did not become ready: state=%s", app.recovery.NodeState("fs1"))
	}
	hangups := channels.snapshotHangups()
	if len(hangups) != 2 {
		t.Fatalf("hangups = %v, want 2 channels", hangups)
	}
	if app.calls.NodeReady("fs1") != true {
		t.Fatal("manager did not re-enable the node")
	}
}

func TestNodeRecoveryClosesCallsAndReleasesDevices(t *testing.T) {
	withFastRecovery(t)
	channels := newFakeNodeChannels("leg-old")
	app, _ := newRecoveryTestApp(t, channels)
	ctx := t.Context()

	// Simulate an established call on the node before recovery.
	app.calls.SetNodeReady("fs1", true)
	create := esl.NewEvent()
	create.Node = "fs1"
	create.Set("Event-Name", "CHANNEL_CREATE")
	create.Set("Unique-ID", "leg-old")
	create.Set("variable_cc_call_id", "call-old")
	create.Set("variable_cc_domain", "example.com")
	create.Set("variable_cc_device_number", "1001")
	app.calls.HandleEvent(create)
	if app.calls.Count() != 1 {
		t.Fatalf("calls = %d, want 1", app.calls.Count())
	}
	if _, ok := app.calls.DeviceBinding("example.com", "1001"); !ok {
		t.Fatal("device binding was not created")
	}

	closed := make(chan tptypes.CallKey, 1)
	app.calls.AddEventSink(closedSink{ch: closed})
	if err := app.recovery.recoverNodeOnce(ctx, "fs1"); err != nil {
		t.Fatalf("recoverNodeOnce: %v", err)
	}
	if app.calls.Count() != 0 {
		t.Fatalf("calls after cleanup = %d, want 0", app.calls.Count())
	}
	if _, ok := app.calls.DeviceBinding("example.com", "1001"); ok {
		t.Fatal("device binding survived cleanup")
	}
	select {
	case key := <-closed:
		if key.ID != "call-old" {
			t.Fatalf("closed key = %+v", key)
		}
	default:
		t.Fatal("call close was not published")
	}
	hangups := channels.snapshotHangups()
	if len(hangups) != 1 || hangups[0] != "leg-old" {
		t.Fatalf("hangups = %v, want [leg-old]", hangups)
	}
	if app.recovery.NodeState("fs1") == "ready" {
		t.Fatal("recoverNodeOnce must not mark ready by itself")
	}
}

type closedSink struct {
	ch chan tptypes.CallKey
}

func (s closedSink) CallEvent(tptypes.CallKey, *esl.Event) {}
func (s closedSink) CallClosed(key tptypes.CallKey)        { s.ch <- key }

func TestNodeRecoveryStaysRecoveringWhenChannelQueryFails(t *testing.T) {
	withFastRecovery(t)
	channels := newFakeNodeChannels("stuck")
	channels.setListError(fmt.Errorf("temporary esl failure"))
	app, _ := newRecoveryTestApp(t, channels)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go app.recovery.Run(ctx)

	time.Sleep(50 * time.Millisecond)
	if app.recovery.AllReady() {
		t.Fatal("node became ready while channel listing failed")
	}
	if app.calls.NodeReady("fs1") {
		t.Fatal("manager must stay blocked while recovery is failing")
	}

	channels.setListError(nil)
	deadline := time.Now().Add(2 * time.Second)
	for !app.recovery.AllReady() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !app.recovery.AllReady() {
		t.Fatalf("node did not recover after query succeeded: state=%s", app.recovery.NodeState("fs1"))
	}
	hangups := channels.snapshotHangups()
	if len(hangups) != 1 || hangups[0] != "stuck" {
		t.Fatalf("hangups = %v, want [stuck]", hangups)
	}
}

func TestNodeRecoveryTriggerCleansReconnectState(t *testing.T) {
	withFastRecovery(t)
	channels := newFakeNodeChannels()
	app, _ := newRecoveryTestApp(t, channels)
	ctx := t.Context()
	go app.recovery.Run(ctx)
	deadline := time.Now().Add(2 * time.Second)
	for !app.recovery.AllReady() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !app.recovery.AllReady() {
		t.Fatal("node did not become ready initially")
	}

	// Establish a call and channel, then simulate a reconnect trigger.
	channels.addChannel("leg-reconnect")
	create := esl.NewEvent()
	create.Node = "fs1"
	create.Set("Event-Name", "CHANNEL_CREATE")
	create.Set("Unique-ID", "leg-reconnect")
	create.Set("variable_cc_call_id", "call-reconnect")
	create.Set("variable_cc_domain", "example.com")
	create.Set("variable_cc_device_number", "1002")
	app.calls.HandleEvent(create)
	if app.calls.Count() != 1 {
		t.Fatalf("calls = %d, want 1", app.calls.Count())
	}

	app.recovery.TriggerRecovery("fs1")
	if app.recovery.AllReady() {
		t.Fatal("node stayed ready after recovery trigger")
	}
	deadline = time.Now().Add(2 * time.Second)
	for !app.recovery.AllReady() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !app.recovery.AllReady() {
		t.Fatalf("node did not recover: state=%s", app.recovery.NodeState("fs1"))
	}
	if app.calls.Count() != 0 {
		t.Fatalf("calls after reconnect cleanup = %d, want 0", app.calls.Count())
	}
	if _, ok := app.calls.DeviceBinding("example.com", "1002"); ok {
		t.Fatal("device binding survived reconnect cleanup")
	}
	hangups := channels.snapshotHangups()
	if len(hangups) != 1 || hangups[0] != "leg-reconnect" {
		t.Fatalf("hangups = %v, want [leg-reconnect]", hangups)
	}
}

func TestNodeRecoveryHonorsOwnership(t *testing.T) {
	withFastRecovery(t)
	channels := newFakeNodeChannels("startup-1")
	app, _ := newRecoveryTestApp(t, channels)
	var owned atomic.Bool
	app.recovery.SetOwnershipCheck(func(node string) bool {
		return node == "fs1" && owned.Load()
	})
	ctx := t.Context()
	go app.recovery.Run(ctx)

	deadline := time.Now().Add(2 * time.Second)
	for app.recovery.NodeState("fs1") != nodeStateUnowned && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if app.recovery.NodeState("fs1") != nodeStateUnowned {
		t.Fatalf("unowned node state = %s", app.recovery.NodeState("fs1"))
	}
	if !app.recovery.AllReady() {
		t.Fatal("unowned nodes must not block readiness")
	}
	if hangups := channels.snapshotHangups(); len(hangups) != 0 {
		t.Fatalf("unowned node had channels hung up: %v", hangups)
	}

	owned.Store(true)
	app.recovery.NotifyOwnershipChanged("fs1")
	deadline = time.Now().Add(2 * time.Second)
	for app.recovery.NodeState("fs1") != nodeStateReady && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if app.recovery.NodeState("fs1") != nodeStateReady {
		t.Fatalf("owned node did not recover: %s", app.recovery.NodeState("fs1"))
	}
	if hangups := channels.snapshotHangups(); len(hangups) != 1 {
		t.Fatalf("owned recovery hangups = %v, want 1", hangups)
	}

	owned.Store(false)
	app.recovery.NotifyOwnershipChanged("fs1")
	deadline = time.Now().Add(2 * time.Second)
	for app.recovery.NodeState("fs1") != nodeStateUnowned && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if app.recovery.NodeState("fs1") != nodeStateUnowned {
		t.Fatalf("lost node state = %s", app.recovery.NodeState("fs1"))
	}
	if app.calls.NodeOwned("fs1") {
		t.Fatal("manager still treats lost node as owned")
	}
	// Even if readiness is forced, an unowned node must not ingest events.
	app.calls.SetNodeReady("fs1", true)
	event := esl.NewEvent()
	event.Node = "fs1"
	event.Set("Event-Name", "CHANNEL_CREATE")
	event.Set("Unique-ID", "unowned-event")
	event.Set("variable_cc_call_id", "unowned-event")
	app.calls.HandleEvent(event)
	if app.calls.Count() != 0 {
		t.Fatal("unowned node processed an ESL event")
	}
}
