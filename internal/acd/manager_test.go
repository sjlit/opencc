package acd

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/esl/fake"
	"github.com/sjlit/opencc/internal/telephony"
)

var connectIDPattern = regexp.MustCompile(`cc_connect_id=([^,}]+)`)

type queueHarness struct {
	server  *fake.Server
	calls   *telephony.Manager
	connect *telephony.ConnectManager
	acd     Manager
	ctx     context.Context
	cancel  context.CancelFunc

	mutex    sync.Mutex
	apiCmds  []string
	bgapiCmd string
}

func newQueueHarness(t *testing.T) *queueHarness {
	t.Helper()
	server, err := fake.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	h := &queueHarness{server: server}
	server.APIHandler = func(command string) (string, error) {
		h.mutex.Lock()
		h.apiCmds = append(h.apiCmds, command)
		h.mutex.Unlock()
		return "+OK", nil
	}
	server.BGAPIHandler = func(command string) (string, error) {
		h.mutex.Lock()
		h.bgapiCmd = command
		h.mutex.Unlock()
		return "job-queue-1", nil
	}
	h.ctx, h.cancel = context.WithCancel(context.Background())
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	client := esl.NewClient(esl.Options{
		Name: "fs1", Addr: server.Addr(), Password: "test",
		EventBuffer: 32, WriterPool: 1, CommandTimeout: time.Second, Logger: logger,
	})
	nodes := esl.NewNodeManager(32, client)
	if err := nodes.Start(h.ctx); err != nil {
		t.Fatal(err)
	}
	h.calls = telephony.NewManager(h.ctx, logger, telephony.ManagerOptions{DefaultDomain: "ssa.dialme.cn"})
	domains := telephony.NewDomainRouter("ssa.dialme.cn", nil, []string{"fs1"})
	h.connect = telephony.NewConnectManager(h.ctx, h.calls, nodes, domains, logger)
	h.acd = NewManager(h.ctx, h.calls, h.connect, logger)
	h.calls.SetEventSink(h.connect)
	h.calls.AddEventSink(h.acd)
	t.Cleanup(func() {
		h.acd.Close()
		h.connect.Close()
		h.calls.Close()
		nodes.Close()
		h.cancel()
		server.Close()
	})
	return h
}

func (h *queueHarness) apiCommands() []string {
	h.mutex.Lock()
	defer h.mutex.Unlock()
	return append([]string(nil), h.apiCmds...)
}

func (h *queueHarness) bgapi() string {
	h.mutex.Lock()
	defer h.mutex.Unlock()
	return h.bgapiCmd
}

func (h *queueHarness) login(t *testing.T, extensions ...string) {
	t.Helper()
	for _, extension := range extensions {
		if _, err := h.calls.Devices().Login("ssa.dialme.cn", extension); err != nil {
			t.Fatalf("login %s: %v", extension, err)
		}
	}
}

func (h *queueHarness) createCaller(t *testing.T, callID, leg string) {
	t.Helper()
	e := esl.NewEvent()
	e.Node = "fs1"
	e.Set("Event-Name", "CHANNEL_CREATE")
	e.Set("Unique-ID", leg)
	e.Set("variable_cc_call_uuid", callID)
	e.Set("variable_cc_call_id", callID)
	e.Set("variable_cc_domain", "ssa.dialme.cn")
	e.Set("variable_cc_extension", "1000")
	e.Set("variable_cc_primary", "true")
	e.Set("Caller-Caller-ID-Number", "1000")
	e.Set("Caller-Destination-Number", "9999")
	e.Set("Call-Direction", "inbound")
	h.calls.HandleEvent(e)
	waitFor(t, time.Second, func() bool {
		call, ok := h.calls.Get(telephony.CallKey{Node: "fs1", ID: callID})
		return ok && call.Snapshot().ActiveLegs == 1
	})
}

func (h *queueHarness) answerAgent(t *testing.T, callID, leg, extension, connectID string) {
	t.Helper()
	for _, name := range []string{"CHANNEL_CREATE", "CHANNEL_ANSWER"} {
		e := esl.NewEvent()
		e.Node = "fs1"
		e.Set("Event-Name", name)
		e.Set("Unique-ID", leg)
		e.Set("variable_cc_call_uuid", callID)
		e.Set("variable_cc_call_id", callID)
		e.Set("variable_cc_domain", "ssa.dialme.cn")
		e.Set("variable_cc_extension", extension)
		e.Set("variable_cc_role", "agent")
		e.Set("variable_cc_connect_id", connectID)
		e.Set("Caller-Caller-ID-Number", "1000")
		e.Set("Caller-Destination-Number", extension)
		e.Set("Call-Direction", "outbound")
		h.calls.HandleEvent(e)
	}
}

func (h *queueHarness) bridge(callID, callerLeg, agentLeg string) {
	e := esl.NewEvent()
	e.Node = "fs1"
	e.Set("Event-Name", "CHANNEL_BRIDGE")
	e.Set("Unique-ID", callerLeg)
	e.Set("variable_cc_call_uuid", callID)
	e.Set("variable_cc_domain", "ssa.dialme.cn")
	e.Set("Bridge-A-Unique-ID", callerLeg)
	e.Set("Bridge-B-Unique-ID", agentLeg)
	h.calls.HandleEvent(e)
}

func waitFor(t *testing.T, d time.Duration, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition not met before timeout")
}

func TestQueueConnectsFirstAvailableAgent(t *testing.T) {
	h := newQueueHarness(t)
	h.login(t, "1001", "1002")
	h.createCaller(t, "call-queue", "caller-leg")
	done := make(chan error, 1)
	if _, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:     telephony.CallKey{Node: "fs1", ID: "call-queue"},
		CallerLeg:   "caller-leg",
		Domain:      "ssa.dialme.cn",
		Queue:       "support",
		Agents:      []string{"1001", "1002"},
		Strategy:    StrategyLongestIdle,
		MaxWait:     2 * time.Second,
		RingTimeout: time.Second,
		OnDone:      func(err error) { done <- err },
	}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, time.Second, func() bool { return strings.Contains(h.bgapi(), "cc_extension=1001") })
	command := h.bgapi()
	match := connectIDPattern.FindStringSubmatch(command)
	if len(match) != 2 {
		t.Fatalf("connect id missing from command: %s", command)
	}
	h.answerAgent(t, "call-queue", "agent-leg", "1001", match[1])
	waitFor(t, time.Second, func() bool {
		for _, command := range h.apiCommands() {
			if command == "uuid_bridge caller-leg agent-leg" {
				return true
			}
		}
		return false
	})
	h.bridge("call-queue", "caller-leg", "agent-leg")
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("queue connect failed: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("queue OnDone not called")
	}
	if binding, ok := h.calls.ExtensionBinding("ssa.dialme.cn", "1001"); !ok || binding.LegID != "agent-leg" {
		t.Fatalf("agent binding = %+v, ok=%v", binding, ok)
	}
	mgr := h.acd.(*manager)
	waitFor(t, time.Second, func() bool {
		mgr.mutex.Lock()
		defer mgr.mutex.Unlock()
		return len(mgr.waiters) == 0
	})
}

func TestQueueTimeoutReleasesAgent(t *testing.T) {
	h := newQueueHarness(t)
	h.login(t, "1003")
	h.createCaller(t, "call-timeout", "caller-timeout")
	done := make(chan error, 1)
	if _, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:     telephony.CallKey{Node: "fs1", ID: "call-timeout"},
		CallerLeg:   "caller-timeout",
		Domain:      "ssa.dialme.cn",
		Queue:       "support",
		Agents:      []string{"1003"},
		MaxWait:     100 * time.Millisecond,
		RingTimeout: 50 * time.Millisecond,
		OnDone:      func(err error) { done <- err },
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, ErrQueueTimeout) {
			t.Fatalf("expected queue timeout, got %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("queue timeout not delivered")
	}
	if h.calls.IsExtensionBusy("ssa.dialme.cn", "1003") {
		t.Fatal("agent reservation leaked after timeout")
	}
}

func TestQueueSkipsBusyDevice(t *testing.T) {
	h := newQueueHarness(t)
	h.login(t, "1001", "1002")
	if err := h.calls.TryReserveExtension("ssa.dialme.cn", "1001", "direct-call", "fs1"); err != nil {
		t.Fatal(err)
	}
	h.createCaller(t, "call-busy", "caller-busy")
	if _, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:     telephony.CallKey{Node: "fs1", ID: "call-busy"},
		CallerLeg:   "caller-busy",
		Domain:      "ssa.dialme.cn",
		Queue:       "support",
		Agents:      []string{"1001", "1002"},
		MaxWait:     2 * time.Second,
		RingTimeout: time.Second,
		OnDone:      func(error) {},
	}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, time.Second, func() bool { return strings.Contains(h.bgapi(), "cc_extension=1002") })
	if strings.Contains(h.bgapi(), "cc_extension=1001") {
		t.Fatalf("busy device must not be offered: %s", h.bgapi())
	}
}

func TestQueuePausedAgentStaysQueued(t *testing.T) {
	h := newQueueHarness(t)
	h.login(t, "1001")
	if _, err := h.calls.Devices().Pause("ssa.dialme.cn", "1001", "break"); err != nil {
		t.Fatal(err)
	}
	h.createCaller(t, "call-paused", "caller-paused")
	done := make(chan error, 1)
	if _, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:     telephony.CallKey{Node: "fs1", ID: "call-paused"},
		CallerLeg:   "caller-paused",
		Domain:      "ssa.dialme.cn",
		Queue:       "support",
		Agents:      []string{"1001"},
		MaxWait:     120 * time.Millisecond,
		RingTimeout: time.Second,
		OnDone:      func(err error) { done <- err },
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, ErrQueueTimeout) {
			t.Fatalf("expected queue timeout, got %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("paused agent should not be offered")
	}
	if h.bgapi() != "" {
		t.Fatalf("paused agent was offered: %s", h.bgapi())
	}
}

func TestQueueTickerWakesAfterDirectCall(t *testing.T) {
	h := newQueueHarness(t)
	h.login(t, "1001")
	if err := h.calls.TryReserveExtension("ssa.dialme.cn", "1001", "direct-call", "fs1"); err != nil {
		t.Fatal(err)
	}
	h.createCaller(t, "call-wake", "caller-wake")
	if _, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:     telephony.CallKey{Node: "fs1", ID: "call-wake"},
		CallerLeg:   "caller-wake",
		Domain:      "ssa.dialme.cn",
		Queue:       "support",
		Agents:      []string{"1001"},
		MaxWait:     3 * time.Second,
		RingTimeout: time.Second,
		OnDone:      func(error) {},
	}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if h.bgapi() != "" {
		t.Fatalf("busy agent was offered: %s", h.bgapi())
	}
	h.calls.ReleaseExtensionReservation("ssa.dialme.cn", "1001", "direct-call")
	waitFor(t, 2*time.Second, func() bool { return strings.Contains(h.bgapi(), "cc_extension=1001") })
}

func TestQueueRetriesNextAgent(t *testing.T) {
	h := newQueueHarness(t)
	h.login(t, "1001", "1002")
	h.createCaller(t, "call-retry", "caller-retry")
	done := make(chan error, 1)
	if _, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:     telephony.CallKey{Node: "fs1", ID: "call-retry"},
		CallerLeg:   "caller-retry",
		Domain:      "ssa.dialme.cn",
		Queue:       "support",
		Agents:      []string{"1001", "1002"},
		Strategy:    StrategyLongestIdle,
		MaxWait:     2 * time.Second,
		RingTimeout: 500 * time.Millisecond,
		OnDone:      func(err error) { done <- err },
	}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, time.Second, func() bool { return strings.Contains(h.bgapi(), "cc_extension=1001") })
	first := h.bgapi()
	match := connectIDPattern.FindStringSubmatch(first)
	if len(match) != 2 {
		t.Fatalf("connect id missing from command: %s", first)
	}
	target := esl.NewEvent()
	target.Node = "fs1"
	target.Set("Event-Name", "CHANNEL_CREATE")
	target.Set("Unique-ID", "agent-leg-1")
	target.Set("variable_cc_call_uuid", "call-retry")
	target.Set("variable_cc_domain", "ssa.dialme.cn")
	target.Set("variable_cc_extension", "1001")
	target.Set("variable_cc_connect_id", match[1])
	h.calls.HandleEvent(target)
	hangup := esl.NewEvent()
	hangup.Node = "fs1"
	hangup.Set("Event-Name", "CHANNEL_HANGUP_COMPLETE")
	hangup.Set("Unique-ID", "agent-leg-1")
	hangup.Set("variable_cc_call_uuid", "call-retry")
	hangup.Set("variable_cc_domain", "ssa.dialme.cn")
	hangup.Set("variable_cc_extension", "1001")
	hangup.Set("variable_cc_connect_id", match[1])
	hangup.Set("Hangup-Cause", "NO_ANSWER")
	h.calls.HandleEvent(hangup)

	waitFor(t, time.Second, func() bool { return strings.Contains(h.bgapi(), "cc_extension=1002") })
	second := h.bgapi()
	match = connectIDPattern.FindStringSubmatch(second)
	if len(match) != 2 {
		t.Fatalf("second connect id missing from command: %s", second)
	}
	h.answerAgent(t, "call-retry", "agent-leg-2", "1002", match[1])
	waitFor(t, time.Second, func() bool {
		for _, command := range h.apiCommands() {
			if command == "uuid_bridge caller-retry agent-leg-2" {
				return true
			}
		}
		return false
	})
	h.bridge("call-retry", "caller-retry", "agent-leg-2")
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("queue retry failed: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("queue OnDone not called after retry")
	}
}
