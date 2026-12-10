package acd

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"sync"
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
	def := p.queues[queueKey{Domain: telephony.NormalizeDomain(domain), Name: name}]
	if def == nil {
		return nil, ErrQueueNotFound
	}
	clone := *def
	clone.Members = append([]QueueMember(nil), def.Members...)
	return &clone, nil
}

func (p *fakeQueueProvider) ListQueues(_ context.Context, domain string) ([]QueueDefinition, error) {
	p.mutex.Lock()
	defer p.mutex.Unlock()
	result := make([]QueueDefinition, 0)
	for key, def := range p.queues {
		if key.Domain != telephony.NormalizeDomain(domain) {
			continue
		}
		clone := *def
		clone.Members = append([]QueueMember(nil), def.Members...)
		result = append(result, clone)
	}
	return result, nil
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
	h.provider = newFakeQueueProvider()
	h.attemptSink = &collectingQueueAttemptSink{}
	media := telephony.NewQueueMedia(nodes, logger)
	h.acd = NewManager(h.ctx, h.calls, h.connect, logger,
		WithQueueProvider(h.provider),
		WithQueueMedia(media),
		WithQueueAttemptSink(h.attemptSink),
	)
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

func enabledMembers(extensions ...string) []QueueMember {
	members := make([]QueueMember, 0, len(extensions))
	for _, extension := range extensions {
		members = append(members, QueueMember{Extension: extension, Enabled: true})
	}
	return members
}

func (h *queueHarness) setQueue(t *testing.T, def QueueDefinition) {
	t.Helper()
	def.Domain = "ssa.dialme.cn"
	def.Name = "support"
	def.Enabled = true
	h.provider.set(t, def)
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
	h.setQueue(t, QueueDefinition{
		MaxWait:     2 * time.Second,
		RingTimeout: time.Second,
		Members:     enabledMembers("1001", "1002"),
	})
	h.login(t, "1001", "1002")
	h.createCaller(t, "call-queue", "caller-leg")
	done := make(chan error, 1)
	if _, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:   telephony.CallKey{Node: "fs1", ID: "call-queue"},
		CallerLeg: "caller-leg",
		Domain:    "ssa.dialme.cn",
		Queue:     "support",
		OnDone:    func(err error) { done <- err },
	}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, time.Second, func() bool { return strings.Contains(h.bgapi(), "cc_extension=1001") })
	state, err := h.acd.QueueState(h.ctx, "ssa.dialme.cn", "support")
	if err != nil {
		t.Fatal(err)
	}
	if state.Waiting != 0 || state.Assigned != 1 || state.Agents.Busy != 1 {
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
	if state.Stats.Offered != 1 || state.Stats.Answered != 1 || state.Stats.Timeout != 0 {
		t.Fatalf("unexpected queue stats: %+v", state.Stats)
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
		CallKey:   telephony.CallKey{Node: "fs1", ID: "call-attempt"},
		CallerLeg: "caller-leg",
		Domain:    "ssa.dialme.cn",
		Queue:     "support",
		OnDone:    func(err error) { done <- err },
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
			if attempt.Final && attempt.Result == QueueAttemptAnswered {
				return attempt.AnsweredLeg == "agent-leg" && attempt.Wait >= 0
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
		CallKey:   telephony.CallKey{Node: "fs1", ID: "call-state"},
		CallerLeg: "caller-state",
		Domain:    "ssa.dialme.cn",
		Queue:     "support",
		OnDone:    func(error) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Cancel()

	state, err := h.acd.QueueState(h.ctx, "ssa.dialme.cn", "support")
	if err != nil {
		t.Fatal(err)
	}
	if state.Waiting != 1 {
		t.Fatalf("waiting = %d, want 1", state.Waiting)
	}
	if state.Stats.Offered != 1 {
		t.Fatalf("offered = %d, want 1", state.Stats.Offered)
	}
	if state.Agents.Total != 0 || state.Agents.Available != 0 {
		t.Fatalf("unexpected agent counts: %+v", state.Agents)
	}
	if state.LongestWaitSeconds < 0 {
		t.Fatalf("longest wait = %d", state.LongestWaitSeconds)
	}
}

func TestQueueStateCountsAgentStates(t *testing.T) {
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

	if _, err := h.calls.Devices().Pause("ssa.dialme.cn", "1001", "break"); err != nil {
		t.Fatal(err)
	}
	state, err = h.acd.QueueState(h.ctx, "ssa.dialme.cn", "support")
	if err != nil {
		t.Fatal(err)
	}
	if state.Agents.Paused != 1 || state.Agents.Available != 0 {
		t.Fatalf("unexpected paused state: %+v", state.Agents)
	}

	if _, err := h.calls.Devices().Resume("ssa.dialme.cn", "1001"); err != nil {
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
		Node:      "kamailio-1",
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
		CallKey:   telephony.CallKey{Node: "fs1", ID: "call-moh"},
		CallerLeg: "caller-moh",
		Domain:    "ssa.dialme.cn",
		Queue:     "support",
		OnDone:    func(error) {},
	}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, time.Second, func() bool {
		return slices.Contains(h.apiCommands(), "uuid_broadcast caller-moh local_stream://default aleg")
	})
	waitFor(t, time.Second, func() bool { return strings.Contains(h.bgapi(), "cc_extension=1001") })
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
		CallKey:   telephony.CallKey{Node: "fs1", ID: "call-tts"},
		CallerLeg: "caller-tts",
		Domain:    "ssa.dialme.cn",
		Queue:     "support",
		OnDone:    func(error) {},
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
	e.Set("variable_cc_call_uuid", "call-tts")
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
		CallKey:   telephony.CallKey{Node: "fs1", ID: "call-timeout"},
		CallerLeg: "caller-timeout",
		Domain:    "ssa.dialme.cn",
		Queue:     "support",
		OnDone:    func(err error) { done <- err },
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
	if state.Stats.Offered != 1 || state.Stats.Timeout != 1 || state.Stats.Answered != 0 {
		t.Fatalf("unexpected queue stats: %+v", state.Stats)
	}
	if h.calls.IsExtensionBusy("ssa.dialme.cn", "1003") {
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
	if err := h.calls.TryReserveExtension("ssa.dialme.cn", "1001", "direct-call", "fs1"); err != nil {
		t.Fatal(err)
	}
	h.createCaller(t, "call-busy", "caller-busy")
	if _, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:   telephony.CallKey{Node: "fs1", ID: "call-busy"},
		CallerLeg: "caller-busy",
		Domain:    "ssa.dialme.cn",
		Queue:     "support",
		OnDone:    func(error) {},
	}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, time.Second, func() bool { return strings.Contains(h.bgapi(), "cc_extension=1002") })
	if strings.Contains(h.bgapi(), "cc_extension=1001") {
		t.Fatalf("busy device must not be offered: %s", h.bgapi())
	}
}

func TestQueuePenaltyChoosesLowerGroup(t *testing.T) {
	h := newQueueHarness(t)
	h.setQueue(t, QueueDefinition{
		MaxWait:     2 * time.Second,
		RingTimeout: time.Second,
		Members: []QueueMember{
			{Extension: "1001", Penalty: 1, Enabled: true},
			{Extension: "1002", Penalty: 0, Enabled: true},
		},
	})
	h.login(t, "1001", "1002")
	h.createCaller(t, "call-penalty", "caller-penalty")
	if _, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:   telephony.CallKey{Node: "fs1", ID: "call-penalty"},
		CallerLeg: "caller-penalty",
		Domain:    "ssa.dialme.cn",
		Queue:     "support",
		OnDone:    func(error) {},
	}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, time.Second, func() bool { return strings.Contains(h.bgapi(), "cc_extension=1002") })
	if strings.Contains(h.bgapi(), "cc_extension=1001") {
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
	if _, err := h.calls.Devices().Pause("ssa.dialme.cn", "1001", "break"); err != nil {
		t.Fatal(err)
	}
	h.createCaller(t, "call-paused", "caller-paused")
	done := make(chan error, 1)
	if _, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:   telephony.CallKey{Node: "fs1", ID: "call-paused"},
		CallerLeg: "caller-paused",
		Domain:    "ssa.dialme.cn",
		Queue:     "support",
		OnDone:    func(err error) { done <- err },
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
	if err := h.calls.TryReserveExtension("ssa.dialme.cn", "1001", "direct-call", "fs1"); err != nil {
		t.Fatal(err)
	}
	h.createCaller(t, "call-wake", "caller-wake")
	if _, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:   telephony.CallKey{Node: "fs1", ID: "call-wake"},
		CallerLeg: "caller-wake",
		Domain:    "ssa.dialme.cn",
		Queue:     "support",
		OnDone:    func(error) {},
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

func TestQueueNotFound(t *testing.T) {
	h := newQueueHarness(t)
	if _, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:   telephony.CallKey{Node: "fs1", ID: "call-missing"},
		CallerLeg: "caller-missing",
		Domain:    "ssa.dialme.cn",
		Queue:     "missing",
		OnDone:    func(error) {},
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
	if _, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:   telephony.CallKey{Node: "fs1", ID: "call-disabled"},
		CallerLeg: "caller-disabled",
		Domain:    "ssa.dialme.cn",
		Queue:     "disabled",
		OnDone:    func(error) {},
	}); !errors.Is(err, ErrQueueUnavailable) {
		t.Fatalf("expected queue unavailable, got %v", err)
	}
}

func TestQueueFull(t *testing.T) {
	h := newQueueHarness(t)
	h.setQueue(t, QueueDefinition{
		MaxWait:    time.Second,
		MaxWaiting: 1,
		Members:    enabledMembers("1001"),
	})
	if _, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:   telephony.CallKey{Node: "fs1", ID: "call-full-1"},
		CallerLeg: "caller-full-1",
		Domain:    "ssa.dialme.cn",
		Queue:     "support",
		OnDone:    func(error) {},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.acd.Enqueue(h.ctx, Request{
		CallKey:   telephony.CallKey{Node: "fs1", ID: "call-full-2"},
		CallerLeg: "caller-full-2",
		Domain:    "ssa.dialme.cn",
		Queue:     "support",
		OnDone:    func(error) {},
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
		CallKey:   telephony.CallKey{Node: "fs1", ID: "call-reload"},
		CallerLeg: "caller-reload",
		Domain:    "ssa.dialme.cn",
		Queue:     "support",
		OnDone:    func(error) {},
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
	waitFor(t, time.Second, func() bool { return strings.Contains(h.bgapi(), "cc_extension=1002") })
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
		CallKey:   telephony.CallKey{Node: "fs1", ID: "call-disable"},
		CallerLeg: "caller-disable",
		Domain:    "ssa.dialme.cn",
		Queue:     "support",
		OnDone:    func(err error) { done <- err },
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
		CallKey:   telephony.CallKey{Node: "fs1", ID: "call-domain"},
		CallerLeg: "caller-domain",
		Domain:    "ssa.dialme.cn",
		Queue:     "support",
		OnDone:    func(error) {},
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
		CallKey:   telephony.CallKey{Node: "fs1", ID: "call-retry"},
		CallerLeg: "caller-retry",
		Domain:    "ssa.dialme.cn",
		Queue:     "support",
		OnDone:    func(err error) { done <- err },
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
		CallKey:   telephony.CallKey{Node: "fs1", ID: "call-tts-answer"},
		CallerLeg: "caller-tts-answer",
		Domain:    "ssa.dialme.cn",
		Queue:     "support",
		OnDone:    func(error) {},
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
	waitFor(t, time.Second, func() bool { return strings.Contains(h.bgapi(), "cc_extension=1001") })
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
		CallKey:   telephony.CallKey{Node: "fs1", ID: "call-tts-fail"},
		CallerLeg: "caller-tts-fail",
		Domain:    "ssa.dialme.cn",
		Queue:     "support",
		OnDone:    func(error) {},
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
