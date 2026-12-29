package ivr

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/acd"
	"github.com/sjlit/opencc/internal/cdr"
	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/esl/fake"
	tpcontrol "github.com/sjlit/opencc/internal/telephony/control"
	tpruntime "github.com/sjlit/opencc/internal/telephony/runtime"
	tptypes "github.com/sjlit/opencc/internal/telephony/types"
)

const (
	testDomain = "test.local"
	testCallID = "call-1"
	testLeg    = "leg-1"
	testCaller = "15626585645"
)

func testManagerLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func testKey() tptypes.CallKey {
	return tptypes.CallKey{Node: "fs1", ID: testCallID}
}

// flowHarness runs the engine against a fake FreeSWITCH that answers the way
// the real one was measured to (see docs/spike0-events.md): breaking a
// playback produces its completion event, and filler digits end digit
// collection. Call events travel through the real call manager.
type flowHarness struct {
	t       *testing.T
	server  *fake.Server
	nodes   *esl.NodeManager
	client  *esl.Client
	calls   *tpruntime.Manager
	flow    *Manager
	sink    *recordingFlowSink
	closed  *closedCallSink
	queue   *fakeQueueService
	connect *fakeConnectService
	ctx     context.Context
	cancel  context.CancelFunc

	mutex   sync.Mutex
	apis    []string
	apps    []string
	running map[string]string // leg -> the application it is executing
	tokens  map[string]string // leg -> its current execution token
	failing map[string]error  // api command prefix -> error to answer with
	replies map[string]string // api command prefix -> response
	// rejectExecute makes FreeSWITCH refuse every application.
	rejectExecute bool
	// holdBreak keeps uuid_break from producing the completion event.
	holdBreak bool
	// holdDigits is how many filler-digit commands are ignored before one
	// ends the digit collection.
	holdDigits int
}

func newFlowHarness(t *testing.T, opts ...Option) *flowHarness {
	t.Helper()
	server, err := fake.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	h := &flowHarness{
		t:       t,
		server:  server,
		sink:    &recordingFlowSink{},
		closed:  &closedCallSink{},
		queue:   &fakeQueueService{},
		connect: &fakeConnectService{},
		running: make(map[string]string),
		tokens:  make(map[string]string),
		failing: make(map[string]error),
		replies: make(map[string]string),
	}
	h.ctx, h.cancel = context.WithCancel(context.Background())
	server.APIHandler = h.api
	server.SendMsgHandler = h.execute
	h.client = esl.NewClient(esl.Options{
		Name: "fs1", Addr: server.Addr(), Password: "test",
		EventBuffer: 64, WriterPool: 1, CommandTimeout: time.Second, Logger: testManagerLogger(),
	})
	h.nodes = esl.NewNodeManager(64, h.client)
	if err := h.nodes.Start(h.ctx); err != nil {
		t.Fatal(err)
	}
	h.calls = tpruntime.NewManager(h.ctx, testManagerLogger(), tpruntime.ManagerOptions{
		DefaultDomain: testDomain, Sink: h.closed,
	})
	h.flow = NewManager(h.ctx, h.calls, h.nodes, testManagerLogger(), append([]Option{
		WithDefaultDomain(testDomain), WithFlowSink(h.sink),
		WithQueueService(h.queue), WithConnectService(h.connect),
	}, opts...)...)
	h.calls.SetEventSink(h.flow)
	t.Cleanup(func() {
		h.cancel()
		h.flow.Close()
		h.calls.Close()
		h.nodes.Close()
		_ = server.Close()
	})
	waitFor(t, 3*time.Second, func() bool { return h.client.Connected() })
	return h
}

// decodeDef decodes a JSON definition or fails the test.
func decodeDef(t *testing.T, definition string) *FlowDef {
	t.Helper()
	var def FlowDef
	if err := json.Unmarshal([]byte(definition), &def); err != nil {
		t.Fatalf("decode definition: %v", err)
	}
	return &def
}

// mustCompile compiles a JSON definition or fails the test.
func mustCompile(t *testing.T, definition string) *Flow {
	t.Helper()
	def := decodeDef(t, definition)
	flow, lint := Compile(def)
	if flow == nil {
		t.Fatalf("definition does not compile: %v", lint.Errors)
	}
	return flow
}

// install makes flow the compiled version the manager loads.
func (h *flowHarness) install(flow *Flow) {
	h.flow.flowMutex.Lock()
	h.flow.flows.put(flowKey{domain: testDomain, id: flow.ID, version: flow.Version}, flow)
	h.flow.flowMutex.Unlock()
}

// call creates the test call and parks it on flow.
func (h *flowHarness) call(flow *Flow) {
	h.install(flow)
	h.calls.HandleEvent(h.event("CHANNEL_CREATE"))
	h.repark(flow.ID, flow.Version, nil)
}

// event builds an event of the flow leg.
func (h *flowHarness) event(name string) *esl.Event {
	event := esl.NewEvent()
	event.Node = "fs1"
	event.Set("Event-Name", name)
	event.Set("Unique-ID", testLeg)
	event.Set("variable_cc_call_id", testCallID)
	event.Set("variable_cc_domain", testDomain)
	event.Set("Caller-Caller-Id-Number", testCaller)
	return event
}

// token is the leg's current execution token.
func (h *flowHarness) token() string {
	h.mutex.Lock()
	defer h.mutex.Unlock()
	return h.tokens[testLeg]
}

// api answers an api command. Beyond recording it, it reproduces the two
// behaviours the engine's abort path depends on.
func (h *flowHarness) api(command string) (string, error) {
	h.mutex.Lock()
	h.apis = append(h.apis, command)
	for prefix, err := range h.failing {
		if strings.HasPrefix(command, prefix) {
			h.mutex.Unlock()
			return "", err
		}
	}
	for prefix, reply := range h.replies {
		if strings.HasPrefix(command, prefix) {
			h.mutex.Unlock()
			return reply, nil
		}
	}
	fields := strings.Fields(command)
	switch {
	case strings.HasPrefix(command, "uuid_setvar ") && len(fields) == 4 && fields[2] == execTokenVariable:
		h.tokens[fields[1]] = fields[3]
	case strings.HasPrefix(command, "uuid_exists "):
		h.mutex.Unlock()
		return "true", nil
	case strings.HasPrefix(command, "uuid_break ") && len(fields) == 3 && h.running[fields[1]] != "":
		running, token := h.running[fields[1]], h.tokens[fields[1]]
		if app := strings.Fields(running)[0]; (app == "playback" || app == "speak") && !h.holdBreak {
			// uuid_break ends a playback/speak at once. It does not end digit
			// collection, which keeps running.
			h.running[fields[1]] = ""
			h.mutex.Unlock()
			if app == "playback" {
				h.emitPlaybackStop(token, "break")
			}
			h.emitComplete(app, token, nil)
			return "+OK", nil
		}
	case strings.HasPrefix(command, "uuid_recv_dtmf ") && len(fields) == 3 && h.running[fields[1]] != "":
		running, token := h.running[fields[1]], h.tokens[fields[1]]
		h.running[fields[1]] = ""
		if strings.Fields(running)[0] == "play_and_get_digits" {
			// Digit collection ends when the terminator, or max digits, are
			// injected. Reaching min alone leaves it waiting, and FreeSWITCH
			// is not asked to wait here: no completion is emitted at all.
			args := strings.Fields(running)
			if h.holdDigits > 0 {
				h.holdDigits--
				h.mutex.Unlock()
				return "+OK", nil
			}
			h.mutex.Unlock()
			if digits, ended := collected(args, fields[2]); ended {
				h.emitComplete("play_and_get_digits", token, map[string]string{
					"variable_read_result": "success",
					"variable_" + args[8]:  digits,
				})
			}
			return "+OK", nil
		}
	}
	h.mutex.Unlock()
	return "+OK", nil
}

// execute records what reached the leg through sendmsg: an application, or a
// hangup command.
func (h *flowHarness) execute(leg string, headers map[string]string) error {
	h.mutex.Lock()
	defer h.mutex.Unlock()
	var app string
	if headers["execute-app-name"] != "" {
		app = strings.TrimSpace(headers["execute-app-name"] + " " + headers["execute-app-arg"])
	}
	parts := []string{"sendmsg", leg}
	for _, header := range []string{"execute-app-name", "execute-app-arg", "call-command", "hangup-cause"} {
		if headers[header] != "" {
			parts = append(parts, headers[header])
		}
	}
	command := strings.Join(parts, " ")
	h.apis = append(h.apis, command)
	for prefix, err := range h.failing {
		if strings.HasPrefix(command, prefix) {
			return err
		}
	}
	if app == "" || h.rejectExecute {
		if app != "" {
			h.apps = append(h.apps, app)
			return errors.New("command not executed")
		}
		return nil
	}
	h.apps = append(h.apps, app)
	h.running[leg] = app
	return nil
}

func (h *flowHarness) emitComplete(app, token string, fields map[string]string) {
	event := h.event("CHANNEL_EXECUTE_COMPLETE")
	event.Set("Application", app)
	event.Set("variable_cc_flow_exec", token)
	for key, value := range fields {
		event.Set(key, value)
	}
	h.calls.HandleEvent(event)
}

func (h *flowHarness) emitPlaybackStop(token, status string) {
	event := h.event("PLAYBACK_STOP")
	event.Set("Playback-Status", status)
	event.Set("variable_cc_flow_exec", token)
	h.calls.HandleEvent(event)
}

// playbackDone ends a playback that played to its end.
func (h *flowHarness) playbackDone() {
	h.mutex.Lock()
	token := h.tokens[testLeg]
	h.running[testLeg] = ""
	h.mutex.Unlock()
	h.emitPlaybackStop(token, "done")
	h.emitComplete("playback", token, map[string]string{"Application-Response": "FILE PLAYED"})
}

// playbackFailed reports a playback that FreeSWITCH did not play.
func (h *flowHarness) playbackFailed(response string) {
	h.mutex.Lock()
	token := h.tokens[testLeg]
	h.running[testLeg] = ""
	h.mutex.Unlock()
	h.emitComplete("playback", token, map[string]string{"Application-Response": response})
}

// inputDone ends digit collection with read_result and the value FreeSWITCH
// stored under the collection's variable.
func (h *flowHarness) inputDone(readResult, digits string) {
	h.mutex.Lock()
	token := h.tokens[testLeg]
	running := strings.Fields(h.running[testLeg])
	h.running[testLeg] = ""
	h.mutex.Unlock()
	if len(running) < 9 || running[0] != "play_and_get_digits" {
		h.t.Fatalf("inputDone: no digit collection is running, last apps %q", h.executedApps())
	}
	fields := map[string]string{"variable_read_result": readResult}
	if digits != "" {
		fields["variable_"+running[8]] = digits
	}
	h.emitComplete("play_and_get_digits", token, fields)
}

func (h *flowHarness) reply(prefix, response string) {
	h.mutex.Lock()
	h.replies[prefix] = response
	h.mutex.Unlock()
}

func (h *flowHarness) fail(prefix string, err error) {
	h.mutex.Lock()
	h.failing[prefix] = err
	h.mutex.Unlock()
}

// rejectApps makes FreeSWITCH refuse every application.
func (h *flowHarness) rejectApps() {
	h.mutex.Lock()
	h.rejectExecute = true
	h.mutex.Unlock()
}

// hangUp reports that the flow leg hung up.
func (h *flowHarness) hangUp(cause string) {
	event := h.event("CHANNEL_HANGUP_COMPLETE")
	event.Set("Hangup-Cause", cause)
	h.calls.HandleEvent(event)
}

func (h *flowHarness) apiCommands() []string {
	h.mutex.Lock()
	defer h.mutex.Unlock()
	return slices.Clone(h.apis)
}

func (h *flowHarness) executedApps() []string {
	h.mutex.Lock()
	defer h.mutex.Unlock()
	return slices.Clone(h.apps)
}

// hangupCommand is the command that hangs up the test leg with cause.
func hangupCommand(cause string) string { return hangupPrefix + cause }

// hangupPrefix matches every hangup of the test leg.
const hangupPrefix = "sendmsg " + testLeg + " hangup "

func (h *flowHarness) countHangups() int { return h.countAPI(hangupPrefix) }

func (h *flowHarness) countAPI(prefix string) int {
	count := 0
	for _, command := range h.apiCommands() {
		if strings.HasPrefix(command, prefix) {
			count++
		}
	}
	return count
}

func (h *flowHarness) awaitAPI(prefix string) {
	h.tWait(func() bool {
		return slices.ContainsFunc(h.apiCommands(), func(c string) bool { return strings.HasPrefix(c, prefix) })
	})
}

func (h *flowHarness) awaitApp(app string) {
	h.t.Helper()
	h.awaitAppCount(app, 1)
}

// awaitAppCount waits until app has been executed at least count times.
func (h *flowHarness) awaitAppCount(app string, count int) {
	h.t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		apps := h.executedApps()
		if slices.ContainsFunc([]string{app}, func(string) bool {
			n := 0
			for _, got := range apps {
				if got == app {
					n++
				}
			}
			return n >= count
		}) {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	h.t.Fatalf("FreeSWITCH never ran %q %d times; it ran %q and got %q", app, count, h.executedApps(), h.apiCommands())
}

func (h *flowHarness) tWait(condition func() bool) {
	waitFor(h.t, 3*time.Second, condition)
}

// awaitIdle waits until no actor runs for the test call.
func (h *flowHarness) awaitIdle() {
	h.tWait(func() bool {
		h.flow.mutex.Lock()
		defer h.flow.mutex.Unlock()
		return h.flow.actors[testKey()] == nil && !h.starting()
	})
}

func (h *flowHarness) starting() bool {
	_, ok := h.flow.starting[testKey()]
	return ok
}

// results lists the recorded node results as "node:result".
func (h *flowHarness) flowSteps() []cdr.FlowRecord {
	return h.sink.snapshot()
}

func (h *flowHarness) results() string {
	records := h.sink.snapshot()
	parts := make([]string, 0, len(records))
	for _, record := range records {
		parts = append(parts, record.FlowNodeID+":"+record.Result)
	}
	return strings.Join(parts, " ")
}

func waitFor(t *testing.T, timeout time.Duration, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("condition not met within %s", timeout)
}

// closedCallSink remembers how the test call ended.
type closedCallSink struct {
	mutex  sync.Mutex
	closed map[tptypes.CallKey]tptypes.CallInfo
}

func (s *closedCallSink) CallUpdated(tptypes.CallInfo) {}

func (s *closedCallSink) CallClosed(info tptypes.CallInfo) {
	s.mutex.Lock()
	if s.closed == nil {
		s.closed = make(map[tptypes.CallKey]tptypes.CallInfo)
	}
	s.closed[tptypes.CallKey{Node: info.Node, ID: info.CallID}] = info
	s.mutex.Unlock()
}

// endInfo is how the test call ended, once it has.
func (h *flowHarness) endInfo() (tptypes.CallInfo, bool) {
	h.closed.mutex.Lock()
	defer h.closed.mutex.Unlock()
	info, ok := h.closed.closed[testKey()]
	return info, ok
}

// collected reports whether injected digits end the collection that runs
// with args, and the value FreeSWITCH would store.
func collected(args []string, injected string) (string, bool) {
	min, max, terminator := atoi(args[1]), atoi(args[2]), args[5]
	digits := strings.Trim(injected, terminator)
	if len(digits) > max {
		digits = digits[:max]
	}
	ended := (terminator != "" && strings.ContainsAny(injected, terminator)) ||
		len(digits) >= max || (terminator == "" && len(digits) >= min)
	return digits, ended
}

func atoi(value string) int {
	number, _ := strconv.Atoi(value)
	return number
}

type recordingFlowSink struct {
	mutex   sync.Mutex
	records []cdr.FlowRecord
}

func (s *recordingFlowSink) Enqueue(record cdr.FlowRecord) {
	s.mutex.Lock()
	s.records = append(s.records, record)
	s.mutex.Unlock()
}

func (s *recordingFlowSink) snapshot() []cdr.FlowRecord {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return slices.Clone(s.records)
}

type fakeQueueHandle struct {
	canceled atomic.Bool
	reason   atomic.Int64
}

func (h *fakeQueueHandle) Cancel(reason acd.CancelReason) {
	h.reason.Store(int64(reason))
	h.canceled.Store(true)
}

type fakeQueueService struct {
	mutex    sync.Mutex
	request  acd.Request
	handle   *fakeQueueHandle
	enqueued chan struct{}
	// reject makes Enqueue fail with this error.
	reject error
}

func (q *fakeQueueService) Enqueue(_ context.Context, req acd.Request) (acd.Handle, error) {
	q.mutex.Lock()
	if q.enqueued == nil {
		q.enqueued = make(chan struct{})
		close(q.enqueued)
	}
	q.request = req
	q.handle = &fakeQueueHandle{}
	err := q.reject
	q.mutex.Unlock()
	if err != nil {
		return nil, err
	}
	return q.handle, nil
}

// awaitEnqueued waits for the flow to reach its queue node.
func (q *fakeQueueService) awaitEnqueued(t *testing.T) {
	t.Helper()
	waitFor(t, 3*time.Second, func() bool {
		q.mutex.Lock()
		defer q.mutex.Unlock()
		return q.enqueued != nil
	})
}

// finish reports the queue's outcome to the waiting node.
func (q *fakeQueueService) finish(err error) {
	q.mutex.Lock()
	onDone := q.request.OnDone
	q.mutex.Unlock()
	onDone(err)
}

func (q *fakeQueueService) sentRequest() acd.Request {
	q.mutex.Lock()
	defer q.mutex.Unlock()
	return q.request
}

func (q *fakeQueueService) canceled() bool {
	q.mutex.Lock()
	defer q.mutex.Unlock()
	return q.handle != nil && q.handle.canceled.Load()
}

func (q *fakeQueueService) cancelReason() acd.CancelReason {
	q.mutex.Lock()
	defer q.mutex.Unlock()
	if q.handle == nil {
		return acd.CancelByFlow
	}
	return acd.CancelReason(q.handle.reason.Load())
}

type fakeConnectService struct {
	mutex    sync.Mutex
	request  tpcontrol.ConnectRequest
	enqueued chan struct{}
	// reject makes Connect fail with this error.
	reject  error
	cancels atomic.Int32
}

func (c *fakeConnectService) Connect(_ context.Context, req tpcontrol.ConnectRequest) (tpcontrol.ConnectResult, error) {
	c.mutex.Lock()
	if c.enqueued == nil {
		c.enqueued = make(chan struct{})
		close(c.enqueued)
	}
	c.request = req
	err := c.reject
	c.mutex.Unlock()
	if err != nil {
		return tpcontrol.ConnectResult{}, err
	}
	return tpcontrol.ConnectResult{ConnectID: "connect-1"}, nil
}

func (c *fakeConnectService) CancelCall(tptypes.CallKey) { c.cancels.Add(1) }

func (c *fakeConnectService) awaitEnqueued(t *testing.T) {
	t.Helper()
	waitFor(t, 3*time.Second, func() bool {
		c.mutex.Lock()
		defer c.mutex.Unlock()
		return c.enqueued != nil
	})
}

func (c *fakeConnectService) finish(err error) {
	c.mutex.Lock()
	onComplete := c.request.OnComplete
	c.mutex.Unlock()
	onComplete(tpcontrol.ConnectResult{}, err)
}

func (c *fakeConnectService) sentRequest() tpcontrol.ConnectRequest {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	return c.request
}

var errFakeCommand = errors.New("-ERR command failed")

func (h *flowHarness) speakDone() {
	h.mutex.Lock()
	token := h.tokens[testLeg]
	h.running[testLeg] = ""
	h.mutex.Unlock()
	h.emitComplete("speak", token, map[string]string{"Application-Response": "OK"})
}

func (h *flowHarness) speakFailed(response string) {
	h.mutex.Lock()
	token := h.tokens[testLeg]
	h.running[testLeg] = ""
	h.mutex.Unlock()
	h.emitComplete("speak", token, map[string]string{"Application-Response": response})
}
