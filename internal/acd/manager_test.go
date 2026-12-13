package acd

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/esl/fake"
	"github.com/sjlit/opencc/internal/telephony"
)

var connectIDPattern = regexp.MustCompile(`cc_connect_id=([^,}]+)`)

type fakeQueueProvider struct {
	mutex  sync.Mutex
	queues map[queueKey]*QueueDefinition
	loads  int
	fail   bool
}

func newFakeQueueProvider() *fakeQueueProvider {
	return &fakeQueueProvider{queues: make(map[queueKey]*QueueDefinition)}
}

func (p *fakeQueueProvider) set(t *testing.T, def QueueDefinition) {
	t.Helper()
	def.Domain = telephony.NormalizeDomain(def.Domain)
	if def.Domain == "" {
		def.Domain = "ssa.dialme.cn"
	}
	if def.Name == "" {
		def.Name = "support"
	}
	if def.Strategy == "" {
		def.Strategy = StrategyLongestIdle
	}
	if def.Members == nil {
		def.Members = []QueueMember{}
	}
	if err := NormalizeQueueDefinition(&def); err != nil {
		t.Fatal(err)
	}
	p.mutex.Lock()
	p.queues[queueKey{Domain: def.Domain, Name: def.Name}] = &def
	p.mutex.Unlock()
}

func (p *fakeQueueProvider) LoadQueue(_ context.Context, domain, name string) (*QueueDefinition, error) {
	p.mutex.Lock()
	defer p.mutex.Unlock()
	p.loads++
	if p.fail {
		return nil, errors.New("provider is down")
	}
	def := p.queues[queueKey{Domain: telephony.NormalizeDomain(domain), Name: name}]
	if def == nil {
		return nil, ErrQueueNotFound
	}
	clone := *def
	clone.Members = append([]QueueMember(nil), def.Members...)
	return &clone, nil
}

func (p *fakeQueueProvider) setFail(fail bool) {
	p.mutex.Lock()
	defer p.mutex.Unlock()
	p.fail = fail
}

func (p *fakeQueueProvider) loadCount() int {
	p.mutex.Lock()
	defer p.mutex.Unlock()
	return p.loads
}

func (p *fakeQueueProvider) resetLoads() {
	p.mutex.Lock()
	defer p.mutex.Unlock()
	p.loads = 0
}

func (p *fakeQueueProvider) remove(domain, name string) {
	p.mutex.Lock()
	defer p.mutex.Unlock()
	delete(p.queues, queueKey{Domain: telephony.NormalizeDomain(domain), Name: name})
}

type collectingQueueAttemptSink struct {
	mutex    sync.Mutex
	attempts []QueueAttempt
}

func (s *collectingQueueAttemptSink) EnqueueQueueAttempt(attempt QueueAttempt) {
	s.mutex.Lock()
	s.attempts = append(s.attempts, attempt)
	s.mutex.Unlock()
}

func (s *collectingQueueAttemptSink) all() []QueueAttempt {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return append([]QueueAttempt(nil), s.attempts...)
}

type queueHarness struct {
	server      *fake.Server
	calls       *telephony.Manager
	connect     *telephony.ConnectManager
	acd         Manager
	provider    *fakeQueueProvider
	attemptSink *collectingQueueAttemptSink
	ctx         context.Context
	cancel      context.CancelFunc

	mutex    sync.Mutex
	apiCmds  []string
	bgapiCmd string
}

func newQueueHarness(t *testing.T, extra ...Option) *queueHarness {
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
	h.provider = newFakeQueueProvider()
	h.attemptSink = &collectingQueueAttemptSink{}
	media := telephony.NewQueueMedia(nodes, logger)
	options := []Option{
		WithQueueProvider(h.provider),
		WithQueueMedia(media),
		WithQueueAttemptSink(h.attemptSink),
	}
	options = append(options, extra...)
	h.acd = NewManager(h.ctx, h.calls, h.connect, logger, options...)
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

func userIDFor(extension string) uint64 {
	value, _ := strconv.ParseUint(extension, 10, 64)
	return value
}

func enabledMembers(extensions ...string) []QueueMember {
	members := make([]QueueMember, 0, len(extensions))
	for _, extension := range extensions {
		members = append(members, QueueMember{UserID: userIDFor(extension), Enabled: true})
	}
	return members
}

func (h *queueHarness) setQueue(t *testing.T, def QueueDefinition) {
	t.Helper()
	def.Domain = "ssa.dialme.cn"
	def.Name = "support"
	def.Enabled = true
	h.provider.set(t, def)
	// Queue definitions are memory-only now: Enqueue no longer loads them.
	if err := h.acd.ReloadQueue(h.ctx, "ssa.dialme.cn", "support"); err != nil {
		t.Fatal(err)
	}
}

func (h *queueHarness) login(t *testing.T, extensions ...string) {
	t.Helper()
	for _, extension := range extensions {
		if _, err := h.calls.Devices().AgentLogin("ssa.dialme.cn", userIDFor(extension), extension); err != nil {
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
	e.Set("variable_cc_call_id", callID)
	e.Set("variable_cc_call_id", callID)
	e.Set("variable_cc_domain", "ssa.dialme.cn")
	e.Set("variable_cc_device_number", "1000")
	e.Set("variable_cc_primary_leg", "true")
	e.Set("Caller-Caller-ID-Number", "1000")
	e.Set("Caller-Destination-Number", "9999")
	e.Set("Call-Direction", "inbound")
	h.calls.HandleEvent(e)
	waitFor(t, time.Second, func() bool {
		call, ok := h.calls.Get(telephony.CallKey{Node: "fs1", ID: callID})
		return ok && call.Snapshot().ActiveLegCount == 1
	})
}

func (h *queueHarness) answerAgent(t *testing.T, callID, leg, extension, connectID string) {
	t.Helper()
	for _, name := range []string{"CHANNEL_CREATE", "CHANNEL_ANSWER"} {
		e := esl.NewEvent()
		e.Node = "fs1"
		e.Set("Event-Name", name)
		e.Set("Unique-ID", leg)
		e.Set("variable_cc_call_id", callID)
		e.Set("variable_cc_call_id", callID)
		e.Set("variable_cc_domain", "ssa.dialme.cn")
		e.Set("variable_cc_device_number", extension)
		e.Set("variable_cc_leg_role", "agent")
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
	e.Set("variable_cc_call_id", callID)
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
	h.setQueue(t, QueueDefinition{
		MaxWait:     2 * time.Second,
		RingTimeout: time.Second,
		Members:     enabledMembers("1001", "1002"),
	})
	h.login(t, "1001", "1002")
	h.createCaller(t, "call-queue", "caller-leg")
	done := make(chan error, 1)
	if _, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:     telephony.CallKey{Node: "fs1", ID: "call-queue"},
		CallerLegID: "caller-leg",
		Domain:      "ssa.dialme.cn",
		QueueName:   "support",
		OnDone:      func(err error) { done <- err },
	}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, time.Second, func() bool { return strings.Contains(h.bgapi(), "cc_device_number=1001") })
	state, err := h.acd.QueueState(h.ctx, "ssa.dialme.cn", "support")
	if err != nil {
		t.Fatal(err)
	}
	if state.WaitingCalls != 0 || state.AssignedAgents != 1 || state.Agents.Busy != 1 {
		t.Fatalf("unexpected ringing state: %+v", state)
	}
	command := h.bgapi()
	match := connectIDPattern.FindStringSubmatch(command)
	if len(match) != 2 {
		t.Fatalf("connect id missing from command: %s", command)
	}
	h.answerAgent(t, "call-queue", "agent-leg", "1001", match[1])
	waitFor(t, time.Second, func() bool {
		return slices.Contains(h.apiCommands(), "uuid_bridge caller-leg agent-leg")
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
	state, err = h.acd.QueueState(h.ctx, "ssa.dialme.cn", "support")
	if err != nil {
		t.Fatal(err)
	}
	if state.Stats.Enqueued != 1 || state.Stats.Answered != 1 || state.Stats.Timeout != 0 {
		t.Fatalf("unexpected queue stats: %+v", state.Stats)
	}
	if binding, ok := h.calls.DeviceBinding("ssa.dialme.cn", "1001"); !ok || binding.LegID != "agent-leg" {
		t.Fatalf("agent binding = %+v, ok=%v", binding, ok)
	}
	// The agent is bridged now: still assigned to the queue until the call ends.
	waitFor(t, time.Second, func() bool {
		st, err := h.acd.QueueState(h.ctx, "ssa.dialme.cn", "support")
		return err == nil && st.WaitingCalls == 0 && st.AssignedAgents == 1 && st.Agents.Busy == 1
	})
}

func TestQueueAttemptLifecycle(t *testing.T) {
	h := newQueueHarness(t)
	h.setQueue(t, QueueDefinition{
		MaxWait:     2 * time.Second,
		RingTimeout: time.Second,
		Members:     enabledMembers("1001"),
	})
	h.login(t, "1001")
	h.createCaller(t, "call-attempt", "caller-leg")
	done := make(chan error, 1)
	if _, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:     telephony.CallKey{Node: "fs1", ID: "call-attempt"},
		CallerLegID: "caller-leg",
		Domain:      "ssa.dialme.cn",
		QueueName:   "support",
		OnDone:      func(err error) { done <- err },
	}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, time.Second, func() bool {
		for _, attempt := range h.attemptSink.all() {
			if attempt.Result == QueueAttemptInProgress && attempt.ID != "" {
				return true
			}
		}
		return false
	})
	waitFor(t, time.Second, func() bool { return strings.Contains(h.bgapi(), "cc_queue_attempt_id=") })
	command := h.bgapi()
	if !strings.Contains(command, "cc_queue_name=support") {
		t.Fatalf("queue name missing from originate: %s", command)
	}
	match := connectIDPattern.FindStringSubmatch(command)
	if len(match) != 2 {
		t.Fatalf("connect id missing from command: %s", command)
	}
	h.answerAgent(t, "call-attempt", "agent-leg", "1001", match[1])
	waitFor(t, time.Second, func() bool {
		return slices.Contains(h.apiCommands(), "uuid_bridge caller-leg agent-leg")
	})
	h.bridge("call-attempt", "caller-leg", "agent-leg")
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("queue connect failed: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("queue OnDone not called")
	}
	waitFor(t, time.Second, func() bool {
		for _, attempt := range h.attemptSink.all() {
			if attempt.Finished && attempt.Result == QueueAttemptAnswered {
				return attempt.AnsweredLegID == "agent-leg" && attempt.Wait >= 0
			}
		}
		return false
	})
}

func TestQueueStateSnapshot(t *testing.T) {
	h := newQueueHarness(t)
	h.setQueue(t, QueueDefinition{
		MaxWait:     2 * time.Second,
		RingTimeout: time.Second,
		Members:     []QueueMember{},
	})
	h.createCaller(t, "call-state", "caller-state")
	handle, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:     telephony.CallKey{Node: "fs1", ID: "call-state"},
		CallerLegID: "caller-state",
		Domain:      "ssa.dialme.cn",
		QueueName:   "support",
		OnDone:      func(error) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Cancel(CancelByFlow)

	state, err := h.acd.QueueState(h.ctx, "ssa.dialme.cn", "support")
	if err != nil {
		t.Fatal(err)
	}
	if state.WaitingCalls != 1 {
		t.Fatalf("waiting = %d, want 1", state.WaitingCalls)
	}
	if state.Stats.Enqueued != 1 {
		t.Fatalf("offered = %d, want 1", state.Stats.Enqueued)
	}
	if state.Agents.Total != 0 || state.Agents.Available != 0 {
		t.Fatalf("unexpected agent counts: %+v", state.Agents)
	}
	if state.LongestWaitSeconds < 0 {
		t.Fatalf("longest wait = %d", state.LongestWaitSeconds)
	}
}

func TestQueueStateCountsAcdStates(t *testing.T) {
	h := newQueueHarness(t)
	h.setQueue(t, QueueDefinition{
		MaxWait:     2 * time.Second,
		RingTimeout: time.Second,
		Members:     enabledMembers("1001"),
	})
	h.login(t, "1001")

	state, err := h.acd.QueueState(h.ctx, "ssa.dialme.cn", "support")
	if err != nil {
		t.Fatal(err)
	}
	if state.Agents.Total != 1 || state.Agents.Available != 1 {
		t.Fatalf("unexpected available state: %+v", state.Agents)
	}

	if _, err := h.calls.Devices().AgentPause("ssa.dialme.cn", userIDFor("1001"), "break"); err != nil {
		t.Fatal(err)
	}
	state, err = h.acd.QueueState(h.ctx, "ssa.dialme.cn", "support")
	if err != nil {
		t.Fatal(err)
	}
	if state.Agents.Paused != 1 || state.Agents.Available != 0 {
		t.Fatalf("unexpected paused state: %+v", state.Agents)
	}

	if _, err := h.calls.Devices().AgentResume("ssa.dialme.cn", userIDFor("1001")); err != nil {
		t.Fatal(err)
	}
	state, err = h.acd.QueueState(h.ctx, "ssa.dialme.cn", "support")
	if err != nil {
		t.Fatal(err)
	}
	if state.Agents.Available != 1 || state.Agents.Paused != 0 {
		t.Fatalf("unexpected resumed state: %+v", state.Agents)
	}
}

func TestQueueStateCountsNotReadyAgents(t *testing.T) {
	h := newQueueHarness(t)
	h.calls.Devices().SetRequireRegistration(true)
	h.setQueue(t, QueueDefinition{
		MaxWait:     2 * time.Second,
		RingTimeout: time.Second,
		Members:     enabledMembers("1001"),
	})
	h.login(t, "1001")

	state, err := h.acd.QueueState(h.ctx, "ssa.dialme.cn", "support")
	if err != nil {
		t.Fatal(err)
	}
	if state.Agents.NotReady != 1 || state.Agents.Available != 0 {
		t.Fatalf("unexpected not-ready state: %+v", state.Agents)
	}

	expires := time.Now().Add(time.Minute)
	h.calls.Devices().SetRegistration("ssa.dialme.cn", "1001", telephony.Registration{
		Registrar: "kamailio-1",
		ExpiresAt: &expires,
	})
	state, err = h.acd.QueueState(h.ctx, "ssa.dialme.cn", "support")
	if err != nil {
		t.Fatal(err)
	}
	if state.Agents.Available != 1 || state.Agents.NotReady != 0 {
		t.Fatalf("unexpected registered state: %+v", state.Agents)
	}
}

func TestQueueStateReturnsNotFound(t *testing.T) {
	h := newQueueHarness(t)
	if _, err := h.acd.QueueState(h.ctx, "ssa.dialme.cn", "missing"); !errors.Is(err, ErrQueueNotFound) {
		t.Fatalf("expected queue not found, got %v", err)
	}
}

func TestQueueMOHStartsAndStops(t *testing.T) {
	h := newQueueHarness(t)
	h.setQueue(t, QueueDefinition{
		MaxWait:     2 * time.Second,
		RingTimeout: time.Second,
		Members:     enabledMembers("1001"),
	})
	h.login(t, "1001")
	h.createCaller(t, "call-moh", "caller-moh")
	if _, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:     telephony.CallKey{Node: "fs1", ID: "call-moh"},
		CallerLegID: "caller-moh",
		Domain:      "ssa.dialme.cn",
		QueueName:   "support",
		OnDone:      func(error) {},
	}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, time.Second, func() bool {
		return slices.Contains(h.apiCommands(), "uuid_broadcast caller-moh local_stream://default aleg")
	})
	waitFor(t, time.Second, func() bool { return strings.Contains(h.bgapi(), "cc_device_number=1001") })
	match := connectIDPattern.FindStringSubmatch(h.bgapi())
	if len(match) != 2 {
		t.Fatalf("connect id missing from command: %s", h.bgapi())
	}
	h.answerAgent(t, "call-moh", "agent-moh", "1001", match[1])
	waitFor(t, time.Second, func() bool {
		return slices.Contains(h.apiCommands(), "uuid_bridge caller-moh agent-moh")
	})
	h.bridge("call-moh", "caller-moh", "agent-moh")
	waitFor(t, time.Second, func() bool {
		return slices.Contains(h.apiCommands(), "uuid_break caller-moh all")
	})
}

func TestQueueTTSAnnouncementRestartsMOH(t *testing.T) {
	h := newQueueHarness(t)
	h.setQueue(t, QueueDefinition{
		MaxWait:          2 * time.Second,
		RingTimeout:      time.Second,
		AnnounceInterval: 50 * time.Millisecond,
		TTSVoice:         "zh",
		AnnounceTemplate: "您当前排在第{position}位",
		Members:          []QueueMember{},
	})
	h.createCaller(t, "call-tts", "caller-tts")
	if _, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:     telephony.CallKey{Node: "fs1", ID: "call-tts"},
		CallerLegID: "caller-tts",
		Domain:      "ssa.dialme.cn",
		QueueName:   "support",
		OnDone:      func(error) {},
	}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, time.Second, func() bool {
		for _, command := range h.apiCommands() {
			if strings.Contains(command, `"speak:tts_commandline|zh|您当前排在第1位"`) {
				return true
			}
		}
		return false
	})

	// Simulate the PLAYBACK_STOP event for speak; ACD should restart MOH.
	e := esl.NewEvent()
	e.Node = "fs1"
	e.Set("Event-Name", "PLAYBACK_STOP")
	e.Set("Unique-ID", "caller-tts")
	e.Set("variable_cc_call_id", "call-tts")
	e.Set("Application", "speak")
	h.calls.HandleEvent(e)

	waitFor(t, 2*time.Second, func() bool {
		count := 0
		for _, command := range h.apiCommands() {
			if command == "uuid_broadcast caller-tts local_stream://default aleg" {
				count++
			}
		}
		return count >= 2
	})
}

func TestQueueTimeoutReleasesAgent(t *testing.T) {
	h := newQueueHarness(t)
	h.setQueue(t, QueueDefinition{
		MaxWait:     100 * time.Millisecond,
		RingTimeout: 50 * time.Millisecond,
		Members:     enabledMembers("1003"),
	})
	h.login(t, "1003")
	h.createCaller(t, "call-timeout", "caller-timeout")
	done := make(chan error, 1)
	if _, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:     telephony.CallKey{Node: "fs1", ID: "call-timeout"},
		CallerLegID: "caller-timeout",
		Domain:      "ssa.dialme.cn",
		QueueName:   "support",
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
	state, err := h.acd.QueueState(h.ctx, "ssa.dialme.cn", "support")
	if err != nil {
		t.Fatal(err)
	}
	if state.Stats.Enqueued != 1 || state.Stats.Timeout != 1 || state.Stats.Answered != 0 {
		t.Fatalf("unexpected queue stats: %+v", state.Stats)
	}
	if h.calls.IsDeviceBusy("ssa.dialme.cn", "1003") {
		t.Fatal("agent reservation leaked after timeout")
	}
}

func TestQueueSkipsBusyDevice(t *testing.T) {
	h := newQueueHarness(t)
	h.setQueue(t, QueueDefinition{
		MaxWait:     2 * time.Second,
		RingTimeout: time.Second,
		Members:     enabledMembers("1001", "1002"),
	})
	h.login(t, "1001", "1002")
	if err := h.calls.TryReserveDevice("ssa.dialme.cn", "1001", "direct-call", "fs1"); err != nil {
		t.Fatal(err)
	}
	h.createCaller(t, "call-busy", "caller-busy")
	if _, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:     telephony.CallKey{Node: "fs1", ID: "call-busy"},
		CallerLegID: "caller-busy",
		Domain:      "ssa.dialme.cn",
		QueueName:   "support",
		OnDone:      func(error) {},
	}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, time.Second, func() bool { return strings.Contains(h.bgapi(), "cc_device_number=1002") })
	if strings.Contains(h.bgapi(), "cc_device_number=1001") {
		t.Fatalf("busy device must not be offered: %s", h.bgapi())
	}
}

func TestQueuePenaltyChoosesLowerGroup(t *testing.T) {
	h := newQueueHarness(t)
	h.setQueue(t, QueueDefinition{
		MaxWait:     2 * time.Second,
		RingTimeout: time.Second,
		Members: []QueueMember{
			{UserID: userIDFor("1001"), Penalty: 1, Enabled: true},
			{UserID: userIDFor("1002"), Penalty: 0, Enabled: true},
		},
	})
	h.login(t, "1001", "1002")
	h.createCaller(t, "call-penalty", "caller-penalty")
	if _, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:     telephony.CallKey{Node: "fs1", ID: "call-penalty"},
		CallerLegID: "caller-penalty",
		Domain:      "ssa.dialme.cn",
		QueueName:   "support",
		OnDone:      func(error) {},
	}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, time.Second, func() bool { return strings.Contains(h.bgapi(), "cc_device_number=1002") })
	if strings.Contains(h.bgapi(), "cc_device_number=1001") {
		t.Fatalf("higher penalty agent must not be chosen first: %s", h.bgapi())
	}
}

func TestQueuePausedAgentStaysQueued(t *testing.T) {
	h := newQueueHarness(t)
	h.setQueue(t, QueueDefinition{
		MaxWait:     120 * time.Millisecond,
		RingTimeout: time.Second,
		Members:     enabledMembers("1001"),
	})
	h.login(t, "1001")
	if _, err := h.calls.Devices().AgentPause("ssa.dialme.cn", userIDFor("1001"), "break"); err != nil {
		t.Fatal(err)
	}
	h.createCaller(t, "call-paused", "caller-paused")
	done := make(chan error, 1)
	if _, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:     telephony.CallKey{Node: "fs1", ID: "call-paused"},
		CallerLegID: "caller-paused",
		Domain:      "ssa.dialme.cn",
		QueueName:   "support",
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
	h.setQueue(t, QueueDefinition{
		MaxWait:     3 * time.Second,
		RingTimeout: time.Second,
		Members:     enabledMembers("1001"),
	})
	h.login(t, "1001")
	if err := h.calls.TryReserveDevice("ssa.dialme.cn", "1001", "direct-call", "fs1"); err != nil {
		t.Fatal(err)
	}
	h.createCaller(t, "call-wake", "caller-wake")
	if _, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:     telephony.CallKey{Node: "fs1", ID: "call-wake"},
		CallerLegID: "caller-wake",
		Domain:      "ssa.dialme.cn",
		QueueName:   "support",
		OnDone:      func(error) {},
	}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if h.bgapi() != "" {
		t.Fatalf("busy agent was offered: %s", h.bgapi())
	}
	h.calls.ReleaseDeviceReservation("ssa.dialme.cn", "1001", "direct-call")
	waitFor(t, 2*time.Second, func() bool { return strings.Contains(h.bgapi(), "cc_device_number=1001") })
}

func TestQueueNotFound(t *testing.T) {
	h := newQueueHarness(t)
	if _, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:     telephony.CallKey{Node: "fs1", ID: "call-missing"},
		CallerLegID: "caller-missing",
		Domain:      "ssa.dialme.cn",
		QueueName:   "missing",
		OnDone:      func(error) {},
	}); !errors.Is(err, ErrQueueNotFound) {
		t.Fatalf("expected queue not found, got %v", err)
	}
}

func TestQueueDisabled(t *testing.T) {
	h := newQueueHarness(t)
	h.provider.set(t, QueueDefinition{
		Domain:  "ssa.dialme.cn",
		Name:    "disabled",
		Enabled: false,
	})
	if err := h.acd.ReloadQueue(h.ctx, "ssa.dialme.cn", "disabled"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:     telephony.CallKey{Node: "fs1", ID: "call-disabled"},
		CallerLegID: "caller-disabled",
		Domain:      "ssa.dialme.cn",
		QueueName:   "disabled",
		OnDone:      func(error) {},
	}); !errors.Is(err, ErrQueueUnavailable) {
		t.Fatalf("expected queue unavailable, got %v", err)
	}
}

func TestQueueFull(t *testing.T) {
	h := newQueueHarness(t)
	h.setQueue(t, QueueDefinition{
		MaxWait:         time.Second,
		MaxWaitingCalls: 1,
		Members:         enabledMembers("1001"),
	})
	if _, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:     telephony.CallKey{Node: "fs1", ID: "call-full-1"},
		CallerLegID: "caller-full-1",
		Domain:      "ssa.dialme.cn",
		QueueName:   "support",
		OnDone:      func(error) {},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:     telephony.CallKey{Node: "fs1", ID: "call-full-2"},
		CallerLegID: "caller-full-2",
		Domain:      "ssa.dialme.cn",
		QueueName:   "support",
		OnDone:      func(error) {},
	}); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("expected queue full, got %v", err)
	}
}

func TestQueueReloadAddsMember(t *testing.T) {
	h := newQueueHarness(t)
	h.setQueue(t, QueueDefinition{
		MaxWait:     2 * time.Second,
		RingTimeout: time.Second,
		Members:     []QueueMember{},
	})
	h.login(t, "1002")
	h.createCaller(t, "call-reload", "caller-reload")
	if _, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:     telephony.CallKey{Node: "fs1", ID: "call-reload"},
		CallerLegID: "caller-reload",
		Domain:      "ssa.dialme.cn",
		QueueName:   "support",
		OnDone:      func(error) {},
	}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if h.bgapi() != "" {
		t.Fatalf("queue with no members should not offer: %s", h.bgapi())
	}
	h.provider.set(t, QueueDefinition{
		Domain:      "ssa.dialme.cn",
		Name:        "support",
		MaxWait:     2 * time.Second,
		RingTimeout: time.Second,
		Enabled:     true,
		Members:     enabledMembers("1002"),
	})
	if err := h.acd.ReloadQueue(h.ctx, "ssa.dialme.cn", "support"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, time.Second, func() bool { return strings.Contains(h.bgapi(), "cc_device_number=1002") })
}

func TestQueueReloadDisabledCancelsWaiter(t *testing.T) {
	h := newQueueHarness(t)
	h.setQueue(t, QueueDefinition{
		MaxWait:     2 * time.Second,
		RingTimeout: time.Second,
		Members:     []QueueMember{},
	})
	h.createCaller(t, "call-disable", "caller-disable")
	done := make(chan error, 1)
	if _, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:     telephony.CallKey{Node: "fs1", ID: "call-disable"},
		CallerLegID: "caller-disable",
		Domain:      "ssa.dialme.cn",
		QueueName:   "support",
		OnDone:      func(err error) { done <- err },
	}); err != nil {
		t.Fatal(err)
	}
	h.provider.set(t, QueueDefinition{
		Domain:  "ssa.dialme.cn",
		Name:    "support",
		Enabled: false,
	})
	if err := h.acd.ReloadQueue(h.ctx, "ssa.dialme.cn", "support"); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, ErrQueueUnavailable) {
			t.Fatalf("expected queue unavailable, got %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("disabled queue did not cancel waiter")
	}
}

func TestQueueDomainIsolation(t *testing.T) {
	h := newQueueHarness(t)
	h.provider.set(t, QueueDefinition{
		Domain:  "other.example.com",
		Name:    "support",
		Enabled: true,
		Members: enabledMembers("1001"),
	})
	if _, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:     telephony.CallKey{Node: "fs1", ID: "call-domain"},
		CallerLegID: "caller-domain",
		Domain:      "ssa.dialme.cn",
		QueueName:   "support",
		OnDone:      func(error) {},
	}); !errors.Is(err, ErrQueueNotFound) {
		t.Fatalf("expected domain-scoped queue not found, got %v", err)
	}
}

func TestQueueRetriesNextAgent(t *testing.T) {
	h := newQueueHarness(t)
	h.setQueue(t, QueueDefinition{
		MaxWait:     2 * time.Second,
		RingTimeout: 500 * time.Millisecond,
		Members:     enabledMembers("1001", "1002"),
	})
	h.login(t, "1001", "1002")
	h.createCaller(t, "call-retry", "caller-retry")
	done := make(chan error, 1)
	if _, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:     telephony.CallKey{Node: "fs1", ID: "call-retry"},
		CallerLegID: "caller-retry",
		Domain:      "ssa.dialme.cn",
		QueueName:   "support",
		OnDone:      func(err error) { done <- err },
	}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, time.Second, func() bool { return strings.Contains(h.bgapi(), "cc_device_number=1001") })
	first := h.bgapi()
	match := connectIDPattern.FindStringSubmatch(first)
	if len(match) != 2 {
		t.Fatalf("connect id missing from command: %s", first)
	}
	target := esl.NewEvent()
	target.Node = "fs1"
	target.Set("Event-Name", "CHANNEL_CREATE")
	target.Set("Unique-ID", "agent-leg-1")
	target.Set("variable_cc_call_id", "call-retry")
	target.Set("variable_cc_domain", "ssa.dialme.cn")
	target.Set("variable_cc_device_number", "1001")
	target.Set("variable_cc_connect_id", match[1])
	h.calls.HandleEvent(target)
	hangup := esl.NewEvent()
	hangup.Node = "fs1"
	hangup.Set("Event-Name", "CHANNEL_HANGUP_COMPLETE")
	hangup.Set("Unique-ID", "agent-leg-1")
	hangup.Set("variable_cc_call_id", "call-retry")
	hangup.Set("variable_cc_domain", "ssa.dialme.cn")
	hangup.Set("variable_cc_device_number", "1001")
	hangup.Set("variable_cc_connect_id", match[1])
	hangup.Set("Hangup-Cause", "NO_ANSWER")
	h.calls.HandleEvent(hangup)

	waitFor(t, time.Second, func() bool { return strings.Contains(h.bgapi(), "cc_device_number=1002") })
	second := h.bgapi()
	match = connectIDPattern.FindStringSubmatch(second)
	if len(match) != 2 {
		t.Fatalf("second connect id missing from command: %s", second)
	}
	h.answerAgent(t, "call-retry", "agent-leg-2", "1002", match[1])
	waitFor(t, time.Second, func() bool {
		return slices.Contains(h.apiCommands(), "uuid_bridge caller-retry agent-leg-2")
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

func TestQueueStopsTTSOnAgentAnswer(t *testing.T) {
	h := newQueueHarness(t)
	h.setQueue(t, QueueDefinition{
		MaxWait:          2 * time.Second,
		RingTimeout:      time.Second,
		AnnounceInterval: 50 * time.Millisecond,
		TTSVoice:         "zh",
		AnnounceTemplate: "您当前排在第{position}位",
		Members:          enabledMembers("1001"),
	})
	h.login(t, "1001")
	h.createCaller(t, "call-tts-answer", "caller-tts-answer")
	if _, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:     telephony.CallKey{Node: "fs1", ID: "call-tts-answer"},
		CallerLegID: "caller-tts-answer",
		Domain:      "ssa.dialme.cn",
		QueueName:   "support",
		OnDone:      func(error) {},
	}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, time.Second, func() bool {
		for _, command := range h.apiCommands() {
			if strings.Contains(command, `"speak:tts_commandline|zh|您当前排在第1位"`) {
				return true
			}
		}
		return false
	})
	waitFor(t, time.Second, func() bool { return strings.Contains(h.bgapi(), "cc_device_number=1001") })
	match := connectIDPattern.FindStringSubmatch(h.bgapi())
	if len(match) != 2 {
		t.Fatalf("connect id missing from command: %s", h.bgapi())
	}
	h.answerAgent(t, "call-tts-answer", "agent-tts-answer", "1001", match[1])
	waitFor(t, time.Second, func() bool {
		return slices.Contains(h.apiCommands(), "uuid_bridge caller-tts-answer agent-tts-answer")
	})
	waitFor(t, time.Second, func() bool {
		return slices.Contains(h.apiCommands(), "uuid_break caller-tts-answer all")
	})
	h.bridge("call-tts-answer", "caller-tts-answer", "agent-tts-answer")
	time.Sleep(200 * time.Millisecond)
	speaks := 0
	for _, command := range h.apiCommands() {
		if strings.Contains(command, `"speak:`) {
			speaks++
		}
	}
	if speaks != 1 {
		t.Fatalf("TTS continued after answer: %d speak commands", speaks)
	}
}

func TestQueueTTSFailureRestoresMOH(t *testing.T) {
	h := newQueueHarness(t)
	h.setQueue(t, QueueDefinition{
		MaxWait:          2 * time.Second,
		RingTimeout:      time.Second,
		AnnounceInterval: 50 * time.Millisecond,
		TTSVoice:         "zh",
		AnnounceTemplate: "您当前排在第{position}位",
		Members:          []QueueMember{},
	})
	h.server.APIHandler = func(command string) (string, error) {
		h.mutex.Lock()
		h.apiCmds = append(h.apiCmds, command)
		h.mutex.Unlock()
		if strings.Contains(command, "speak:") {
			return "", errors.New("tts failed")
		}
		return "+OK", nil
	}
	h.createCaller(t, "call-tts-fail", "caller-tts-fail")
	if _, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:     telephony.CallKey{Node: "fs1", ID: "call-tts-fail"},
		CallerLegID: "caller-tts-fail",
		Domain:      "ssa.dialme.cn",
		QueueName:   "support",
		OnDone:      func(error) {},
	}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 2*time.Second, func() bool {
		count := 0
		for _, command := range h.apiCommands() {
			if command == "uuid_broadcast caller-tts-fail local_stream://default aleg" {
				count++
			}
		}
		return count >= 2
	})
}

func (h *queueHarness) hangupCaller(t *testing.T, callID, leg string) {
	t.Helper()
	e := esl.NewEvent()
	e.Node = "fs1"
	e.Set("Event-Name", "CHANNEL_HANGUP_COMPLETE")
	e.Set("Unique-ID", leg)
	e.Set("variable_cc_call_id", callID)
	e.Set("variable_cc_domain", "ssa.dialme.cn")
	e.Set("Hangup-Cause", "NORMAL_CLEARING")
	h.calls.HandleEvent(e)
}

func TestQueueCancelsWaiterWhenCallerHangsUp(t *testing.T) {
	h := newQueueHarness(t)
	h.setQueue(t, QueueDefinition{
		MaxWait:     5 * time.Second,
		RingTimeout: time.Second,
		Members:     enabledMembers("1001"),
	})
	h.createCaller(t, "call-abandon", "caller-abandon")
	done := make(chan error, 1)
	if _, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:     telephony.CallKey{Node: "fs1", ID: "call-abandon"},
		CallerLegID: "caller-abandon",
		Domain:      "ssa.dialme.cn",
		QueueName:   "support",
		OnDone:      func(err error) { done <- err },
	}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, time.Second, func() bool {
		state, err := h.acd.QueueState(h.ctx, "ssa.dialme.cn", "support")
		return err == nil && state.WaitingCalls == 1
	})

	h.hangupCaller(t, "call-abandon", "caller-abandon")

	select {
	case err := <-done:
		if !errors.Is(err, ErrQueueCanceled) {
			t.Fatalf("queue result = %v, want ErrQueueCanceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("waiter was not canceled after caller hangup")
	}
	state, err := h.acd.QueueState(h.ctx, "ssa.dialme.cn", "support")
	if err != nil {
		t.Fatal(err)
	}
	if state.WaitingCalls != 0 || state.Stats.Abandoned != 1 {
		t.Fatalf("unexpected queue state after hangup: %+v", state)
	}
}

func TestQueueReleasesAgentWhenCallerHangsUpWhileRinging(t *testing.T) {
	h := newQueueHarness(t)
	h.setQueue(t, QueueDefinition{
		MaxWait:     5 * time.Second,
		RingTimeout: time.Second,
		Members:     enabledMembers("1001"),
	})
	h.login(t, "1001")
	h.createCaller(t, "call-abandon-ring", "caller-abandon-ring")
	done := make(chan error, 1)
	if _, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:     telephony.CallKey{Node: "fs1", ID: "call-abandon-ring"},
		CallerLegID: "caller-abandon-ring",
		Domain:      "ssa.dialme.cn",
		QueueName:   "support",
		OnDone:      func(err error) { done <- err },
	}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, time.Second, func() bool { return strings.Contains(h.bgapi(), "cc_device_number=1001") })

	h.hangupCaller(t, "call-abandon-ring", "caller-abandon-ring")

	select {
	case err := <-done:
		if !errors.Is(err, ErrQueueCanceled) {
			t.Fatalf("queue result = %v, want ErrQueueCanceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("waiter was not canceled after caller hangup")
	}
	waitFor(t, time.Second, func() bool {
		info, ok := h.calls.Devices().AgentInfo("ssa.dialme.cn", userIDFor("1001"))
		return ok && info.Assignment == nil
	})
}

func TestQueueCountsOverflowWhenFull(t *testing.T) {
	h := newQueueHarness(t)
	h.setQueue(t, QueueDefinition{
		MaxWait:         5 * time.Second,
		RingTimeout:     time.Second,
		MaxWaitingCalls: 1,
		Members:         enabledMembers("1001"),
	})
	h.createCaller(t, "call-overflow-1", "caller-overflow-1")
	h.createCaller(t, "call-overflow-2", "caller-overflow-2")
	first, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:     telephony.CallKey{Node: "fs1", ID: "call-overflow-1"},
		CallerLegID: "caller-overflow-1",
		Domain:      "ssa.dialme.cn",
		QueueName:   "support",
		OnDone:      func(error) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer first.Cancel(CancelByFlow)
	if _, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:     telephony.CallKey{Node: "fs1", ID: "call-overflow-2"},
		CallerLegID: "caller-overflow-2",
		Domain:      "ssa.dialme.cn",
		QueueName:   "support",
		OnDone:      func(error) {},
	}); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("second enqueue error = %v, want ErrQueueFull", err)
	}
	state, err := h.acd.QueueState(h.ctx, "ssa.dialme.cn", "support")
	if err != nil {
		t.Fatal(err)
	}
	if state.Stats.Overflow != 1 || state.Stats.Enqueued != 1 {
		t.Fatalf("unexpected overflow stats: %+v", state.Stats)
	}
}

func queueMembers(count int) []QueueMember {
	members := make([]QueueMember, 0, count)
	for i := 0; i < count; i++ {
		members = append(members, QueueMember{UserID: uint64(1000 + i), Enabled: true})
	}
	return members
}

func TestEffectiveMaxWaitingCalls(t *testing.T) {
	tests := []struct {
		name string
		def  QueueDefinition
		want int
	}{
		{name: "explicit", def: QueueDefinition{MaxWaitingCalls: 42}, want: 42},
		{name: "unlimited", def: QueueDefinition{MaxWaitingCalls: -1}, want: -1},
		{name: "auto small", def: QueueDefinition{Members: queueMembers(10)}, want: 20},
		{name: "auto 50 agents", def: QueueDefinition{Members: queueMembers(50)}, want: 100},
		{name: "auto capped", def: QueueDefinition{Members: queueMembers(600)}, want: 1000},
		{name: "auto empty", def: QueueDefinition{}, want: 20},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := effectiveMaxWaitingCalls(&tt.def); got != tt.want {
				t.Fatalf("effectiveMaxWaitingCalls = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestQueueEnforcesDomainWaitingLimit(t *testing.T) {
	h := newQueueHarness(t, WithMaxWaitingCallsPerDomain(2))
	h.setQueue(t, QueueDefinition{
		MaxWait:     5 * time.Second,
		RingTimeout: time.Second,
		Members:     enabledMembers("1001"),
	})
	h.provider.set(t, QueueDefinition{
		Domain:      "ssa.dialme.cn",
		Name:        "sales",
		MaxWait:     5 * time.Second,
		RingTimeout: time.Second,
		Enabled:     true,
		Members:     enabledMembers("1002"),
	})
	if err := h.acd.ReloadQueue(h.ctx, "ssa.dialme.cn", "sales"); err != nil {
		t.Fatal(err)
	}

	h.createCallerWithExtension(t, "call-domain-1", "caller-domain-1", "2001")
	h.createCallerWithExtension(t, "call-domain-2", "caller-domain-2", "2002")
	h.createCallerWithExtension(t, "call-domain-3", "caller-domain-3", "2003")

	first, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:     telephony.CallKey{Node: "fs1", ID: "call-domain-1"},
		CallerLegID: "caller-domain-1",
		Domain:      "ssa.dialme.cn",
		QueueName:   "support",
		OnDone:      func(error) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer first.Cancel(CancelByFlow)
	second, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:     telephony.CallKey{Node: "fs1", ID: "call-domain-2"},
		CallerLegID: "caller-domain-2",
		Domain:      "ssa.dialme.cn",
		QueueName:   "sales",
		OnDone:      func(error) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer second.Cancel(CancelByFlow)
	if _, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:     telephony.CallKey{Node: "fs1", ID: "call-domain-3"},
		CallerLegID: "caller-domain-3",
		Domain:      "ssa.dialme.cn",
		QueueName:   "support",
		OnDone:      func(error) {},
	}); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("third enqueue error = %v, want ErrQueueFull", err)
	}

	state, err := h.acd.QueueState(h.ctx, "ssa.dialme.cn", "support")
	if err != nil {
		t.Fatal(err)
	}
	if state.MaxWaitingCalls != 20 {
		t.Fatalf("effective max waiting = %d, want 20", state.MaxWaitingCalls)
	}
	if state.Stats.Overflow != 1 {
		t.Fatalf("support overflow = %d, want 1", state.Stats.Overflow)
	}
}

func TestQueueNodeReconnectMarksAttemptNodeRestart(t *testing.T) {
	h := newQueueHarness(t)
	h.setQueue(t, QueueDefinition{
		MaxWait: 5 * time.Second,
		Members: nil,
	})
	h.createCaller(t, "call-node-restart", "leg-node-restart")
	done := make(chan error, 1)
	if _, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:     telephony.CallKey{Node: "fs1", ID: "call-node-restart"},
		CallerLegID: "leg-node-restart",
		Domain:      "ssa.dialme.cn",
		QueueName:   "support",
		OnDone:      func(err error) { done <- err },
	}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, time.Second, func() bool {
		state, err := h.acd.QueueState(h.ctx, "ssa.dialme.cn", "support")
		return err == nil && state.WaitingCalls == 1
	})

	h.acd.CallClosedWithReason(telephony.CallKey{Node: "fs1", ID: "call-node-restart"}, "node_reconnect")
	select {
	case err := <-done:
		if !errors.Is(err, ErrQueueCanceled) {
			t.Fatalf("queue result = %v, want ErrQueueCanceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("waiter was not canceled after node restart")
	}
	state, err := h.acd.QueueState(h.ctx, "ssa.dialme.cn", "support")
	if err != nil {
		t.Fatal(err)
	}
	if state.WaitingCalls != 0 || state.Stats.NodeRestart != 1 || state.Stats.Abandoned != 0 {
		t.Fatalf("unexpected queue state after node restart: %+v", state)
	}
	found := false
	for _, attempt := range h.attemptSink.all() {
		if attempt.Finished && attempt.Result == QueueAttemptNodeRestart {
			found = true
		}
	}
	if !found {
		t.Fatalf("queue attempt did not record node_restart: %+v", h.attemptSink.all())
	}
}

func TestQueueNodeRestartMarkerSurvivesHandleCancel(t *testing.T) {
	h := newQueueHarness(t)
	h.setQueue(t, QueueDefinition{
		MaxWait: 5 * time.Second,
		Members: nil,
	})
	h.createCaller(t, "call-node-cancel", "leg-node-cancel")
	handle, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:     telephony.CallKey{Node: "fs1", ID: "call-node-cancel"},
		CallerLegID: "leg-node-cancel",
		Domain:      "ssa.dialme.cn",
		QueueName:   "support",
		OnDone:      func(error) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	h.acd.MarkNodeRestartCalls(map[telephony.CallKey]struct{}{
		{Node: "fs1", ID: "call-node-cancel"}: {},
	})
	handle.Cancel(CancelByFlow)

	waitFor(t, time.Second, func() bool {
		state, err := h.acd.QueueState(h.ctx, "ssa.dialme.cn", "support")
		return err == nil && state.WaitingCalls == 0
	})
	state, err := h.acd.QueueState(h.ctx, "ssa.dialme.cn", "support")
	if err != nil {
		t.Fatal(err)
	}
	if state.Stats.NodeRestart != 1 || state.Stats.Abandoned != 0 {
		t.Fatalf("unexpected stats after handle cancel: %+v", state.Stats)
	}
}

func (h *queueHarness) hangupAgentLeg(t *testing.T, callID, leg, extension string) {
	t.Helper()
	e := esl.NewEvent()
	e.Node = "fs1"
	e.Set("Event-Name", "CHANNEL_HANGUP_COMPLETE")
	e.Set("Unique-ID", leg)
	e.Set("variable_cc_call_id", callID)
	e.Set("variable_cc_domain", "ssa.dialme.cn")
	e.Set("variable_cc_device_number", extension)
	e.Set("variable_cc_leg_role", "agent")
	e.Set("Hangup-Cause", "NORMAL_CLEARING")
	h.calls.HandleEvent(e)
}

// connectCaller enqueues a caller expected to be answered by extension, then
// answers and bridges it and waits for the queue OnDone.
func (h *queueHarness) connectCaller(t *testing.T, callID, callerLeg, agentLeg, extension string) {
	t.Helper()
	h.createCaller(t, callID, callerLeg)
	done := make(chan error, 1)
	if _, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:     telephony.CallKey{Node: "fs1", ID: callID},
		CallerLegID: callerLeg,
		Domain:      "ssa.dialme.cn",
		QueueName:   "support",
		OnDone:      func(err error) { done <- err },
	}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, time.Second, func() bool {
		info, ok := h.calls.Devices().AgentInfo("ssa.dialme.cn", userIDFor(extension))
		return ok && info.Assignment != nil && strings.Contains(h.bgapi(), "cc_device_number="+extension)
	})
	match := connectIDPattern.FindStringSubmatch(h.bgapi())
	if len(match) != 2 {
		t.Fatalf("connect id missing from command: %s", h.bgapi())
	}
	h.answerAgent(t, callID, agentLeg, extension, match[1])
	waitFor(t, time.Second, func() bool {
		return slices.Contains(h.apiCommands(), "uuid_bridge "+callerLeg+" "+agentLeg)
	})
	h.bridge(callID, callerLeg, agentLeg)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("queue connect failed: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("queue OnDone not called")
	}
}

func (h *queueHarness) enqueueCaller(t *testing.T, callID, callerLeg string) {
	t.Helper()
	h.createCaller(t, callID, callerLeg)
	if _, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:     telephony.CallKey{Node: "fs1", ID: callID},
		CallerLegID: callerLeg,
		Domain:      "ssa.dialme.cn",
		QueueName:   "support",
		OnDone:      func(error) {},
	}); err != nil {
		t.Fatal(err)
	}
}

func (h *queueHarness) waitAssignment(t *testing.T, extension string, assigned bool) {
	t.Helper()
	waitFor(t, time.Second, func() bool {
		info, ok := h.calls.Devices().AgentInfo("ssa.dialme.cn", userIDFor(extension))
		return ok && (info.Assignment != nil) == assigned
	})
}

func TestQueueLongestIdlePrefersLongerIdleAgent(t *testing.T) {
	h := newQueueHarness(t)
	h.setQueue(t, QueueDefinition{
		MaxWait:     5 * time.Second,
		RingTimeout: time.Second,
		Members:     enabledMembers("1001", "1002"),
	})
	h.login(t, "1001", "1002")
	// 1001 takes the first call, 1002 the second (1001 busy).
	h.connectCaller(t, "call-1", "caller-1", "agent-leg-1", "1001")
	h.connectCaller(t, "call-2", "caller-2", "agent-leg-2", "1002")
	// 1002 finishes first, so it has been idle longer — even though 1001 was
	// assigned earlier (the old LastAssignedAt ordering picked 1001 here).
	h.hangupAgentLeg(t, "call-2", "agent-leg-2", "1002")
	h.waitAssignment(t, "1002", false)
	time.Sleep(30 * time.Millisecond)
	h.hangupAgentLeg(t, "call-1", "agent-leg-1", "1001")
	h.waitAssignment(t, "1001", false)

	h.enqueueCaller(t, "call-3", "caller-3")
	h.waitAssignment(t, "1002", true)
	if info, _ := h.calls.Devices().AgentInfo("ssa.dialme.cn", userIDFor("1001")); info.Assignment != nil {
		t.Fatalf("third caller went to 1001, want longest-idle 1002")
	}
}

func TestQueueRoundRobinKeepsMemberOrder(t *testing.T) {
	h := newQueueHarness(t)
	h.setQueue(t, QueueDefinition{
		MaxWait:     5 * time.Second,
		RingTimeout: time.Second,
		Strategy:    StrategyRoundRobin,
		Members:     enabledMembers("1001", "1002", "1003"),
	})
	h.login(t, "1001", "1002", "1003")
	h.connectCaller(t, "call-1", "caller-1", "agent-leg-1", "1001")
	// Cursor sits at member index 1; with 1001 busy the next pick must be
	// 1002 (the old candidate-index cursor jumped straight to 1003).
	h.connectCaller(t, "call-2", "caller-2", "agent-leg-2", "1002")
	// Free 1001 again; the cursor has moved past 1002, so the next caller
	// goes to 1003 even though 1001 is free.
	h.hangupAgentLeg(t, "call-1", "agent-leg-1", "1001")
	h.waitAssignment(t, "1001", false)
	h.enqueueCaller(t, "call-3", "caller-3")
	h.waitAssignment(t, "1003", true)
	if info, _ := h.calls.Devices().AgentInfo("ssa.dialme.cn", userIDFor("1001")); info.Assignment != nil {
		t.Fatalf("third caller went to 1001, want round-robin 1003")
	}
}

func TestQueuePenaltyFallsThroughToNextGroup(t *testing.T) {
	h := newQueueHarness(t)
	h.setQueue(t, QueueDefinition{
		MaxWait:     5 * time.Second,
		RingTimeout: time.Second,
		Members: []QueueMember{
			{UserID: userIDFor("1001"), Penalty: 0, Enabled: true},
			{UserID: userIDFor("1002"), Penalty: 10, Enabled: true},
		},
	})
	h.login(t, "1001", "1002")
	h.connectCaller(t, "call-1", "caller-1", "agent-leg-1", "1001")
	// Lowest penalty group (1001) is busy, so the caller falls through.
	h.enqueueCaller(t, "call-2", "caller-2")
	h.waitAssignment(t, "1002", true)
}

func TestQueueCancelReasonSelectsResult(t *testing.T) {
	h := newQueueHarness(t)
	h.setQueue(t, QueueDefinition{
		MaxWait:     5 * time.Second,
		RingTimeout: time.Second,
		Members:     enabledMembers("1001"),
	})
	// No agent is logged in, so waiters stay queued until cancelled.
	cases := []struct {
		callID string
		reason CancelReason
		want   QueueAttemptResult
	}{
		{"call-hangup-cancel", CancelCallerHangup, QueueAttemptAbandoned},
		{"call-flow-cancel", CancelByFlow, QueueAttemptCanceled},
	}
	for _, tc := range cases {
		h.createCaller(t, tc.callID, tc.callID+"-leg")
		done := make(chan error, 1)
		handle, err := h.acd.Enqueue(h.ctx, Request{
			CallKey:     telephony.CallKey{Node: "fs1", ID: tc.callID},
			CallerLegID: tc.callID + "-leg",
			Domain:      "ssa.dialme.cn",
			QueueName:   "support",
			OnDone:      func(err error) { done <- err },
		})
		if err != nil {
			t.Fatal(err)
		}
		handle.Cancel(tc.reason)
		select {
		case err := <-done:
			if !errors.Is(err, ErrQueueCanceled) {
				t.Fatalf("cancel %s: OnDone err = %v, want ErrQueueCanceled", tc.callID, err)
			}
		case <-time.After(time.Second):
			t.Fatalf("cancel %s: OnDone not called", tc.callID)
		}
		waitFor(t, time.Second, func() bool {
			for _, attempt := range h.attemptSink.all() {
				if attempt.CallID == tc.callID && attempt.Finished && attempt.Result == tc.want {
					return true
				}
			}
			return false
		})
	}
}

func TestQueueHangupResultIsAlwaysAbandoned(t *testing.T) {
	assertAbandoned := func(t *testing.T, h *queueHarness, callID string) {
		t.Helper()
		waitFor(t, time.Second, func() bool {
			for _, attempt := range h.attemptSink.all() {
				if attempt.CallID == callID && attempt.Finished {
					return attempt.Result == QueueAttemptAbandoned
				}
			}
			return false
		})
	}
	enqueue := func(t *testing.T, h *queueHarness, callID, leg string) Handle {
		t.Helper()
		h.createCaller(t, callID, leg)
		handle, err := h.acd.Enqueue(h.ctx, Request{
			CallKey:     telephony.CallKey{Node: "fs1", ID: callID},
			CallerLegID: leg,
			Domain:      "ssa.dialme.cn",
			QueueName:   "support",
			OnDone:      func(error) {},
		})
		if err != nil {
			t.Fatal(err)
		}
		return handle
	}
	newHarness := func(t *testing.T) *queueHarness {
		h := newQueueHarness(t)
		h.setQueue(t, QueueDefinition{
			MaxWait:     5 * time.Second,
			RingTimeout: time.Second,
			Members:     enabledMembers("1001"),
		})
		return h
	}

	t.Run("hangup event first", func(t *testing.T) {
		h := newHarness(t)
		handle := enqueue(t, h, "call-hangup-first", "leg-a")
		h.hangupCaller(t, "call-hangup-first", "leg-a")
		handle.Cancel(CancelCallerHangup)
		assertAbandoned(t, h, "call-hangup-first")
	})
	t.Run("cancel first", func(t *testing.T) {
		h := newHarness(t)
		handle := enqueue(t, h, "call-cancel-first", "leg-b")
		handle.Cancel(CancelCallerHangup)
		h.hangupCaller(t, "call-cancel-first", "leg-b")
		assertAbandoned(t, h, "call-cancel-first")
	})
}

func TestQueueUnavailableRecordsUnavailable(t *testing.T) {
	enqueueWaiting := func(t *testing.T, h *queueHarness, callID, leg string) chan error {
		t.Helper()
		h.createCaller(t, callID, leg)
		done := make(chan error, 1)
		if _, err := h.acd.Enqueue(h.ctx, Request{
			CallKey:     telephony.CallKey{Node: "fs1", ID: callID},
			CallerLegID: leg,
			Domain:      "ssa.dialme.cn",
			QueueName:   "support",
			OnDone:      func(err error) { done <- err },
		}); err != nil {
			t.Fatal(err)
		}
		return done
	}
	assertUnavailable := func(t *testing.T, h *queueHarness, callID string, done chan error, checkStats bool) {
		t.Helper()
		select {
		case err := <-done:
			if !errors.Is(err, ErrQueueUnavailable) {
				t.Fatalf("OnDone err = %v, want ErrQueueUnavailable", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("OnDone not called")
		}
		waitFor(t, time.Second, func() bool {
			for _, attempt := range h.attemptSink.all() {
				if attempt.CallID == callID && attempt.Finished {
					return attempt.Result == QueueAttemptUnavailable
				}
			}
			return false
		})
		if checkStats {
			state, err := h.acd.QueueState(h.ctx, "ssa.dialme.cn", "support")
			if err != nil {
				t.Fatal(err)
			}
			if state.Stats.Unavailable != 1 || state.Stats.Overflow != 0 {
				t.Fatalf("stats = %+v, want Unavailable=1 Overflow=0", state.Stats)
			}
		}
	}

	t.Run("disabled while waiting", func(t *testing.T) {
		h := newQueueHarness(t)
		h.setQueue(t, QueueDefinition{
			MaxWait:     5 * time.Second,
			RingTimeout: time.Second,
			Members:     enabledMembers("1001"),
		})
		done := enqueueWaiting(t, h, "call-disable", "leg-disable")
		h.provider.set(t, QueueDefinition{Domain: "ssa.dialme.cn", Name: "support", Enabled: false})
		if err := h.acd.ReloadQueue(h.ctx, "ssa.dialme.cn", "support"); err != nil {
			t.Fatal(err)
		}
		assertUnavailable(t, h, "call-disable", done, true)
	})
	t.Run("deleted while waiting", func(t *testing.T) {
		h := newQueueHarness(t)
		h.setQueue(t, QueueDefinition{
			MaxWait:     5 * time.Second,
			RingTimeout: time.Second,
			Members:     enabledMembers("1001"),
		})
		done := enqueueWaiting(t, h, "call-delete", "leg-delete")
		h.provider.remove("ssa.dialme.cn", "support")
		if err := h.acd.ReloadQueue(h.ctx, "ssa.dialme.cn", "support"); err != nil {
			t.Fatal(err)
		}
		assertUnavailable(t, h, "call-delete", done, false)
	})
}

func TestOnDoneWaitsForMediaStop(t *testing.T) {
	h := newQueueHarness(t)
	var breakCompleted atomic.Bool
	h.server.APIHandler = func(command string) (string, error) {
		h.mutex.Lock()
		h.apiCmds = append(h.apiCmds, command)
		h.mutex.Unlock()
		if strings.HasPrefix(command, "uuid_break") {
			time.Sleep(100 * time.Millisecond)
			breakCompleted.Store(true)
		}
		return "+OK", nil
	}
	h.setQueue(t, QueueDefinition{
		MaxWait:     300 * time.Millisecond,
		RingTimeout: time.Second,
		Members:     enabledMembers("1001"),
	})
	h.createCaller(t, "call-media-stop", "caller-media-stop")
	done := make(chan error, 1)
	if _, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:     telephony.CallKey{Node: "fs1", ID: "call-media-stop"},
		CallerLegID: "caller-media-stop",
		Domain:      "ssa.dialme.cn",
		QueueName:   "support",
		OnDone:      func(err error) { done <- err },
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, ErrQueueTimeout) {
			t.Fatalf("OnDone err = %v, want ErrQueueTimeout", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("OnDone not called")
	}
	if !breakCompleted.Load() {
		t.Fatal("OnDone fired before uuid_break completed")
	}
}

func TestPlatformFailureDoesNotCountAsMissed(t *testing.T) {
	t.Run("originate submission failure", func(t *testing.T) {
		h := newQueueHarness(t)
		h.setQueue(t, QueueDefinition{
			MaxWait:     5 * time.Second,
			RingTimeout: time.Second,
			RetryDelay:  50 * time.Millisecond,
			Members:     enabledMembers("1001"),
		})
		h.login(t, "1001")
		h.server.BGAPIHandler = func(command string) (string, error) {
			h.mutex.Lock()
			h.bgapiCmd = command
			h.mutex.Unlock()
			return "", errors.New("esl is down")
		}
		h.createCaller(t, "call-platform", "caller-platform")
		done := make(chan error, 1)
		handle, err := h.acd.Enqueue(h.ctx, Request{
			CallKey:     telephony.CallKey{Node: "fs1", ID: "call-platform"},
			CallerLegID: "caller-platform",
			Domain:      "ssa.dialme.cn",
			QueueName:   "support",
			OnDone:      func(err error) { done <- err },
		})
		if err != nil {
			t.Fatal(err)
		}
		defer handle.Cancel(CancelByFlow)
		waitFor(t, 2*time.Second, func() bool {
			info, ok := h.calls.Devices().AgentInfo("ssa.dialme.cn", userIDFor("1001"))
			return ok && info.Assignment == nil && info.NextEligibleAt != nil
		})
		info, _ := h.calls.Devices().AgentInfo("ssa.dialme.cn", userIDFor("1001"))
		if info.Stats.Missed != 0 {
			t.Fatalf("platform failure counted as missed: %d", info.Stats.Missed)
		}
		state, err := h.acd.QueueState(h.ctx, "ssa.dialme.cn", "support")
		if err != nil {
			t.Fatal(err)
		}
		if state.WaitingCalls != 1 {
			t.Fatalf("caller not requeued at head: %+v", state)
		}
	})

	t.Run("no answer counts as missed", func(t *testing.T) {
		h := newQueueHarness(t)
		h.setQueue(t, QueueDefinition{
			MaxWait:     5 * time.Second,
			RingTimeout: time.Second,
			RetryDelay:  50 * time.Millisecond,
			Members:     enabledMembers("1001"),
		})
		h.login(t, "1001")
		h.createCaller(t, "call-noanswer", "caller-noanswer")
		handle, err := h.acd.Enqueue(h.ctx, Request{
			CallKey:     telephony.CallKey{Node: "fs1", ID: "call-noanswer"},
			CallerLegID: "caller-noanswer",
			Domain:      "ssa.dialme.cn",
			QueueName:   "support",
			OnDone:      func(error) {},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer handle.Cancel(CancelByFlow)
		waitFor(t, time.Second, func() bool { return strings.Contains(h.bgapi(), "cc_device_number=1001") })
		match := connectIDPattern.FindStringSubmatch(h.bgapi())
		if len(match) != 2 {
			t.Fatalf("connect id missing: %s", h.bgapi())
		}
		create := esl.NewEvent()
		create.Node = "fs1"
		create.Set("Event-Name", "CHANNEL_CREATE")
		create.Set("Unique-ID", "agent-noanswer")
		create.Set("variable_cc_call_id", "call-noanswer")
		create.Set("variable_cc_domain", "ssa.dialme.cn")
		create.Set("variable_cc_device_number", "1001")
		create.Set("variable_cc_leg_role", "agent")
		create.Set("variable_cc_connect_id", match[1])
		h.calls.HandleEvent(create)
		hangup := esl.NewEvent()
		hangup.Node = "fs1"
		hangup.Set("Event-Name", "CHANNEL_HANGUP_COMPLETE")
		hangup.Set("Unique-ID", "agent-noanswer")
		hangup.Set("variable_cc_call_id", "call-noanswer")
		hangup.Set("variable_cc_domain", "ssa.dialme.cn")
		hangup.Set("variable_cc_device_number", "1001")
		hangup.Set("variable_cc_leg_role", "agent")
		hangup.Set("variable_cc_connect_id", match[1])
		hangup.Set("Hangup-Cause", "NO_ANSWER")
		h.calls.HandleEvent(hangup)
		waitFor(t, 2*time.Second, func() bool {
			info, ok := h.calls.Devices().AgentInfo("ssa.dialme.cn", userIDFor("1001"))
			return ok && info.Stats.Missed == 1
		})
	})
}

func TestEnqueueNeverLoadsFromProvider(t *testing.T) {
	h := newQueueHarness(t)
	h.login(t, "1001")
	def := QueueDefinition{
		Domain: "ssa.dialme.cn", Name: "support", Enabled: true,
		MaxWait: 5 * time.Second, RingTimeout: time.Second,
		Members: enabledMembers("1001"),
	}
	if err := h.acd.ReloadAll(h.ctx, []QueueDefinition{def}, 1); err != nil {
		t.Fatal(err)
	}
	h.provider.setFail(true)
	h.provider.resetLoads()
	h.enqueueCaller(t, "call-noload", "caller-noload")
	h.waitAssignment(t, "1001", true)
	if got := h.provider.loadCount(); got != 0 {
		t.Fatalf("provider loads during Enqueue = %d, want 0", got)
	}
}

func TestStaleReloadIsIgnored(t *testing.T) {
	h := newQueueHarness(t)
	h.provider.set(t, QueueDefinition{
		Domain: "ssa.dialme.cn", Name: "support", Enabled: false, Revision: 2,
		Members: enabledMembers("1001"),
	})
	if err := h.acd.ReloadQueue(h.ctx, "ssa.dialme.cn", "support"); err != nil {
		t.Fatal(err)
	}
	h.provider.set(t, QueueDefinition{
		Domain: "ssa.dialme.cn", Name: "support", Enabled: true, Revision: 1,
		Members: enabledMembers("1001"),
	})
	if err := h.acd.ReloadQueue(h.ctx, "ssa.dialme.cn", "support"); err != nil {
		t.Fatal(err)
	}
	h.createCaller(t, "call-stale", "caller-stale")
	if _, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:     telephony.CallKey{Node: "fs1", ID: "call-stale"},
		CallerLegID: "caller-stale",
		Domain:      "ssa.dialme.cn",
		QueueName:   "support",
		OnDone:      func(error) {},
	}); !errors.Is(err, ErrQueueUnavailable) {
		t.Fatalf("stale revision won: Enqueue err = %v, want ErrQueueUnavailable (revision 2 disabled kept)", err)
	}
	// A newer revision still applies.
	h.provider.set(t, QueueDefinition{
		Domain: "ssa.dialme.cn", Name: "support", Enabled: true, Revision: 3,
		Members: enabledMembers("1001"),
	})
	if err := h.acd.ReloadQueue(h.ctx, "ssa.dialme.cn", "support"); err != nil {
		t.Fatal(err)
	}
	handle, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:     telephony.CallKey{Node: "fs1", ID: "call-stale"},
		CallerLegID: "caller-stale",
		Domain:      "ssa.dialme.cn",
		QueueName:   "support",
		OnDone:      func(error) {},
	})
	if err != nil {
		t.Fatalf("revision 3 not applied: %v", err)
	}
	handle.Cancel(CancelByFlow)
}

func TestCloseCancelsWaitersAndStopsMedia(t *testing.T) {
	h := newQueueHarness(t)
	h.setQueue(t, QueueDefinition{
		MaxWait:     5 * time.Second,
		RingTimeout: time.Second,
		Members:     enabledMembers("1001"),
	})
	h.createCaller(t, "call-close", "caller-close")
	done := make(chan error, 1)
	if _, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:     telephony.CallKey{Node: "fs1", ID: "call-close"},
		CallerLegID: "caller-close",
		Domain:      "ssa.dialme.cn",
		QueueName:   "support",
		OnDone:      func(err error) { done <- err },
	}); err != nil {
		t.Fatal(err)
	}
	h.acd.Close()
	select {
	case err := <-done:
		if !errors.Is(err, ErrQueueCanceled) {
			t.Fatalf("close OnDone err = %v, want ErrQueueCanceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("close did not deliver OnDone")
	}
	waitFor(t, time.Second, func() bool {
		return slices.Contains(h.apiCommands(), "uuid_break caller-close all")
	})
}

func TestStaleReloadAllDoesNotResurrectQueue(t *testing.T) {
	h := newQueueHarness(t)
	def := QueueDefinition{
		Domain: "ssa.dialme.cn", Name: "support", Enabled: true,
		MaxWait: 5 * time.Second, RingTimeout: time.Second,
		Members: enabledMembers("1001"),
	}
	h.setQueue(t, def)
	h.createCaller(t, "call-gen", "caller-gen")
	done := make(chan error, 1)
	if _, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:     telephony.CallKey{Node: "fs1", ID: "call-gen"},
		CallerLegID: "caller-gen",
		Domain:      "ssa.dialme.cn",
		QueueName:   "support",
		OnDone:      func(err error) { done <- err },
	}); err != nil {
		t.Fatal(err)
	}
	// gen=2 full view without the queue removes it and releases the waiter.
	if err := h.acd.ReloadAll(h.ctx, nil, 2); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, ErrQueueUnavailable) {
			t.Fatalf("removal OnDone err = %v, want ErrQueueUnavailable", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("removal did not deliver OnDone")
	}

	tryEnqueue := func(callID, leg string) error {
		h.createCaller(t, callID, leg)
		handle, err := h.acd.Enqueue(h.ctx, Request{
			CallKey:     telephony.CallKey{Node: "fs1", ID: callID},
			CallerLegID: leg,
			Domain:      "ssa.dialme.cn",
			QueueName:   "support",
			OnDone:      func(error) {},
		})
		if handle != nil {
			handle.Cancel(CancelByFlow)
		}
		return err
	}
	// Stale gen=1 must not resurrect the queue.
	if err := h.acd.ReloadAll(h.ctx, []QueueDefinition{def}, 1); err != nil {
		t.Fatal(err)
	}
	if err := tryEnqueue("call-gen-stale", "caller-gen-stale"); !errors.Is(err, ErrQueueNotFound) {
		t.Fatalf("stale ReloadAll resurrected queue: err = %v", err)
	}
	// Same-generation repeat is also ignored.
	if err := h.acd.ReloadAll(h.ctx, []QueueDefinition{def}, 2); err != nil {
		t.Fatal(err)
	}
	if err := tryEnqueue("call-gen-same", "caller-gen-same"); !errors.Is(err, ErrQueueNotFound) {
		t.Fatalf("same-generation ReloadAll resurrected queue: err = %v", err)
	}
	// A newer generation applies again.
	if err := h.acd.ReloadAll(h.ctx, []QueueDefinition{def}, 3); err != nil {
		t.Fatal(err)
	}
	if err := tryEnqueue("call-gen-new", "caller-gen-new"); err != nil {
		t.Fatalf("gen=3 ReloadAll did not restore queue: %v", err)
	}
}
