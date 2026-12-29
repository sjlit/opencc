package ivr

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/acd"
	"github.com/sjlit/opencc/internal/metrics"
	tpcontrol "github.com/sjlit/opencc/internal/telephony/control"
)

// playbackFlow plays a.wav, then b.wav, and ends the call. Every outcome of
// a playback leads on, so a test decides what each playback reports.
const playbackFlow = `{
 "id":"t","name":"t","version":1,"start":"a",
 "nodes":[
  {"id":"a","runnable":"playback","arguments":{"sound":"spec/a.wav"},
   "transitions":[{"result":"@success","next":"b"},{"result":"@timeout","next":"b"},{"result":"@error","next":"b"}]},
  {"id":"b","runnable":"playback","arguments":{"sound":"spec/b.wav"},
   "transitions":[{"result":"@success","next":"bye"},{"result":"@timeout","next":"bye"},{"result":"@error","next":"bye"}]},
  {"id":"bye","runnable":"hangup"}]}`

// menuFlow routes each outcome of an input node to a hangup with its own
// cause, so the command FreeSWITCH received tells where the flow went.
const menuFlow = `{
 "id":"t","name":"t","version":1,"start":"menu",
 "nodes":[
  {"id":"menu","runnable":"input","arguments":{"sound":"spec/menu.wav","min":1,"max":4},
   "transitions":[
    {"result":"1","next":"pressed"},{"result":"@success","next":"other"},
    {"result":"@timeout","next":"silent"},{"result":"@invalid","next":"wrong"},{"result":"@error","next":"failed"}]},
  {"id":"pressed","runnable":"hangup","arguments":{"cause":"USER_BUSY"}},
  {"id":"other","runnable":"hangup","arguments":{"cause":"NO_ANSWER"}},
  {"id":"silent","runnable":"hangup","arguments":{"cause":"CALL_REJECTED"}},
  {"id":"wrong","runnable":"hangup","arguments":{"cause":"EXCHANGE_ROUTING_ERROR"}},
  {"id":"failed","runnable":"hangup","arguments":{"cause":"SERVICE_UNAVAILABLE"}}]}`

const queueFlow = `{
 "id":"t","name":"t","version":1,"start":"q",
 "nodes":[
  {"id":"q","runnable":"queue","arguments":{"queue_name":"support"},
   "transitions":[{"result":"@timeout","next":"silent"},{"result":"@overflow","next":"full"},{"result":"@error","next":"failed"}]},
  {"id":"silent","runnable":"hangup","arguments":{"cause":"NO_ANSWER"}},
  {"id":"full","runnable":"hangup","arguments":{"cause":"USER_BUSY"}},
  {"id":"failed","runnable":"hangup","arguments":{"cause":"CALL_REJECTED"}}]}`

const transferFlow = `{
 "id":"t","name":"t","version":1,"start":"x",
 "nodes":[
  {"id":"x","runnable":"transfer","arguments":{"target":"1002","transfer_mode":"device"},
   "transitions":[{"result":"@no_answer","next":"silent"},{"result":"@busy","next":"busy"},{"result":"@error","next":"failed"}]},
  {"id":"silent","runnable":"hangup","arguments":{"cause":"NO_ANSWER"}},
  {"id":"busy","runnable":"hangup","arguments":{"cause":"USER_BUSY"}},
  {"id":"failed","runnable":"hangup","arguments":{"cause":"CALL_REJECTED"}}]}`

// swap replaces a package setting for the duration of the test.
func swap[T any](t *testing.T, target *T, value T) {
	t.Helper()
	previous := *target
	*target = value
	t.Cleanup(func() { *target = previous })
}

// apiIndex returns the position of the nth command that starts with prefix,
// counting from zero, or -1.
func apiIndex(commands []string, prefix string, nth int) int {
	for i, command := range commands {
		if strings.HasPrefix(command, prefix) {
			if nth == 0 {
				return i
			}
			nth--
		}
	}
	return -1
}

// assertResults waits for the flow to end and compares the recorded results.
func assertResults(t *testing.T, h *flowHarness, want string) {
	t.Helper()
	h.awaitIdle()
	if got := h.results(); got != want {
		t.Fatalf("results = %q, want %q", got, want)
	}
}

// completedCount is how often flows ended with result.
func completedCount(flow *Flow, result string) uint64 {
	return metrics.Counter("ivr_flow_completed_total", map[string]string{
		"domain": testDomain, "flow_id": flow.ID, "flow_version": strconv.Itoa(flow.Version), "result": result,
	}).Load()
}

func TestPlaybackPlayedToTheEndRoutesSuccess(t *testing.T) {
	h := newFlowHarness(t)
	h.call(mustCompile(t, playbackFlow))
	h.awaitApp("playback spec/a.wav")
	h.playbackDone()
	h.awaitApp("playback spec/b.wav")
	h.playbackDone()
	h.awaitAPI(hangupCommand("NORMAL_CLEARING"))
	assertResults(t, h, "a:@success b:@success bye:@hangup")
}

func TestPlaybackFailureRoutesError(t *testing.T) {
	h := newFlowHarness(t)
	h.call(mustCompile(t, `{
	 "id":"t","name":"t","version":1,"start":"a",
	 "nodes":[
	  {"id":"a","runnable":"playback","arguments":{"sound":"spec/missing.wav"},
	   "transitions":[{"result":"@success","next":"bye"},{"result":"@timeout","next":"sorry"},{"result":"@error","next":"sorry"}]},
	  {"id":"sorry","runnable":"playback","arguments":{"sound":"spec/sorry.wav"},
	   "transitions":[{"result":"@success","next":"bye"},{"result":"@timeout","next":"bye"},{"result":"@error","next":"bye"}]},
	  {"id":"bye","runnable":"hangup"}]}`))
	h.awaitApp("playback spec/missing.wav")
	// No PLAYBACK_STOP, and a response other than FILE PLAYED.
	h.playbackFailed("FILE NOT FOUND")
	h.awaitApp("playback spec/sorry.wav")
	h.playbackDone()
	assertResults(t, h, "a:@error sorry:@success bye:@hangup")
}

func TestPlaybackWatchdogBreaksTheAppBeforeTheNextNode(t *testing.T) {
	flow := mustCompile(t, playbackFlow)
	flow.Node("a").Args.(*playbackArgs).TimeoutS = Seconds(80 * time.Millisecond)
	h := newFlowHarness(t)
	h.call(flow)
	h.awaitApp("playback spec/a.wav")
	// Nothing reports the end of a.wav. The watchdog breaks it, and the
	// completion FreeSWITCH then emits is consumed before b starts.
	h.awaitApp("playback spec/b.wav")
	apis := h.apiCommands()
	breakAt := slices.Index(apis, "uuid_break leg-1 all")
	nextAt := apiIndex(apis, "uuid_setvar "+testLeg+" "+execTokenVariable+" ", 1)
	if breakAt < 0 || nextAt < 0 || breakAt > nextAt {
		t.Fatalf("b started before a was broken: %q", apis)
	}
	h.playbackDone()
	assertResults(t, h, "a:@timeout b:@success bye:@hangup")
}

func TestPlaybackWatchdogWaitsAgainForAMissingCompletion(t *testing.T) {
	flow := mustCompile(t, playbackFlow)
	flow.Node("a").Args.(*playbackArgs).TimeoutS = Seconds(60 * time.Millisecond)
	swap(t, &completionGrace, 150*time.Millisecond)
	h := newFlowHarness(t)
	h.holdBreak = true
	h.call(flow)
	h.awaitApp("playback spec/a.wav")
	stale := h.token()
	// The break produced no completion in time. The next node breaks again
	// and keeps waiting under the old token before it sets its own.
	h.tWait(func() bool { return h.countAPI("uuid_break leg-1 all") >= 2 })
	if nextAt := apiIndex(h.apiCommands(), "uuid_setvar "+testLeg+" "+execTokenVariable+" ", 1); nextAt >= 0 {
		t.Fatal("b started while a's completion was still outstanding")
	}
	h.emitPlaybackStop(stale, "break")
	h.emitComplete("playback", stale, nil)
	h.awaitApp("playback spec/b.wav")
	h.playbackDone()
	assertResults(t, h, "a:@timeout b:@success bye:@hangup")
}

func TestPlaybackWatchdogMovesOnWhenNoCompletionEverArrives(t *testing.T) {
	flow := mustCompile(t, playbackFlow)
	flow.Node("a").Args.(*playbackArgs).TimeoutS = Seconds(60 * time.Millisecond)
	swap(t, &completionGrace, 40*time.Millisecond)
	h := newFlowHarness(t)
	h.holdBreak = true
	h.call(flow)
	// Two grace periods pass; the flow must not be stuck on them.
	h.awaitApp("playback spec/b.wav")
	h.playbackDone()
	assertResults(t, h, "a:@timeout b:@success bye:@hangup")
}

func TestLateCompletionOfAnEarlierNodeIsIgnored(t *testing.T) {
	flow := mustCompile(t, playbackFlow)
	flow.Node("a").Args.(*playbackArgs).TimeoutS = Seconds(200 * time.Millisecond)
	swap(t, &completionGrace, 40*time.Millisecond)
	h := newFlowHarness(t)
	h.holdBreak = true
	h.call(flow)
	h.awaitApp("playback spec/a.wav")
	stale := h.token()
	h.awaitApp("playback spec/b.wav")
	// a's completion finally shows up, still carrying a's token.
	h.emitPlaybackStop(stale, "break")
	h.emitComplete("playback", stale, nil)
	time.Sleep(150 * time.Millisecond)
	if got := h.countHangups(); got != 0 {
		t.Fatalf("b ended on a's late completion: %d hangup commands", got)
	}
	h.playbackDone()
	assertResults(t, h, "a:@timeout b:@success bye:@hangup")
}

func TestPlaybackCommandFailureRoutesError(t *testing.T) {
	t.Run("token cannot be set", func(t *testing.T) {
		h := newFlowHarness(t)
		h.fail("uuid_setvar", errFakeCommand)
		h.call(mustCompile(t, playbackFlow))
		assertResults(t, h, "a:@error b:@error bye:@hangup")
		if got := h.countAPI("uuid_break"); got != 0 {
			t.Fatalf("nothing was started, but %d breaks were sent", got)
		}
	})

	t.Run("app refused", func(t *testing.T) {
		h := newFlowHarness(t)
		h.rejectApps()
		started := time.Now()
		h.call(mustCompile(t, playbackFlow))
		assertResults(t, h, "a:@error b:@error bye:@hangup")
		// The generic break is still sent, and the flow does not sit out a
		// grace period it has no completion to wait for.
		if got := h.countAPI("uuid_break leg-1 all"); got != 2 {
			t.Fatalf("breaks = %d, want 2", got)
		}
		if elapsed := time.Since(started); elapsed > time.Second {
			t.Fatalf("refused apps cost %s", elapsed)
		}
	})
}

func TestInputRoutesTheDigitsAndTheFailures(t *testing.T) {
	const app = `play_and_get_digits 1 4 1 5000 # spec/menu.wav silence_stream://250 result ^[0-9*#]+$ 5000`
	cases := []struct {
		name, readResult, digits, cause, results string
	}{
		{"a key with an edge", "success", "1", "USER_BUSY", "menu:input pressed:@hangup"},
		{"a value without an edge", "success", "4821", "NO_ANSWER", "menu:input other:@hangup"},
		// read_result is "failure" when no digits were collected in time.
		{"no input", "failure", "", "CALL_REJECTED", "menu:@timeout silent:@hangup"},
		// read_result stays "success" when the regexp fails; the variable is unset.
		{"a value outside the regexp", "success", "", "EXCHANGE_ROUTING_ERROR", "menu:@invalid wrong:@hangup"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newFlowHarness(t)
			h.call(mustCompile(t, menuFlow))
			h.awaitApp(app)
			h.inputDone(tc.readResult, tc.digits)
			h.awaitAPI(hangupCommand(tc.cause))
			assertResults(t, h, tc.results)
		})
	}
}

func TestInputWatchdogDiscardsTheFillerDigits(t *testing.T) {
	flow := mustCompile(t, `{
	 "id":"t","name":"t","version":1,"start":"menu",
	 "nodes":[
	  {"id":"menu","runnable":"input",
	   "arguments":{"sound":"spec/menu.wav","min":4,"max":4,"timeout_seconds":1},
	   "transitions":[{"result":"@success","next":"leaked"},{"result":"@timeout","next":"check"},
	    {"result":"@invalid","next":"check"},{"result":"@error","next":"check"}]},
	  {"id":"check","runnable":"assignment","arguments":{"variable":"seen","value":"${result}"},
	   "transitions":[{"result":"@success","next":"leaked"},{"result":"@error","next":"silent"}]},
	  {"id":"leaked","runnable":"hangup","arguments":{"cause":"SERVICE_UNAVAILABLE"}},
	  {"id":"silent","runnable":"hangup","arguments":{"cause":"NO_ANSWER"}}]}`)
	flow.Node("menu").Args.(*inputArgs).TimeoutS = Seconds(80 * time.Millisecond)
	h := newFlowHarness(t)
	h.call(flow)
	h.awaitApp(`play_and_get_digits 4 4 1 5000 # spec/menu.wav silence_stream://250 result ^[0-9*#]+$ 5000`)
	// With a terminator configured, reaching min does not end the
	// collection; the filler ends with the terminator so that it does.
	h.awaitAPI("uuid_recv_dtmf leg-1 0000#")
	h.awaitAPI(hangupCommand("NO_ANSWER"))
	// The filler digits completed the collection, but as far as the flow is
	// concerned nothing was entered.
	assertResults(t, h, "menu:@timeout check:@error silent:@hangup")
}

func TestInputWatchdogFillerIsMinDigitsAndTheTerminator(t *testing.T) {
	flow := mustCompile(t, menuFlow)
	flow.Node("menu").Args.(*inputArgs).TimeoutS = Seconds(80 * time.Millisecond)
	h := newFlowHarness(t)
	h.call(flow)
	h.awaitAPI("uuid_recv_dtmf leg-1 0#")
	assertResults(t, h, "menu:@timeout silent:@hangup")
}

func TestInputWatchdogRepeatsTheAbortBeforeTheNextNode(t *testing.T) {
	flow := mustCompile(t, `{
	 "id":"t","name":"t","version":1,"start":"menu",
	 "nodes":[
	  {"id":"menu","runnable":"input","arguments":{"sound":"spec/menu.wav","min":2,"max":4},
	   "transitions":[{"result":"@success","next":"play"},{"result":"@timeout","next":"play"},
	    {"result":"@invalid","next":"play"},{"result":"@error","next":"play"}]},
	  {"id":"play","runnable":"playback","arguments":{"sound":"spec/a.wav"},
	   "transitions":[{"result":"@success","next":"bye"},{"result":"@timeout","next":"bye"},{"result":"@error","next":"bye"}]},
	  {"id":"bye","runnable":"hangup"}]}`)
	flow.Node("menu").Args.(*inputArgs).TimeoutS = Seconds(80 * time.Millisecond)
	swap(t, &completionGrace, 40*time.Millisecond)
	h := newFlowHarness(t)
	h.holdDigits = 1 // the first filler is lost
	h.call(flow)
	// The next node sends the filler again before it starts, and the
	// completion it produces is consumed there.
	h.awaitApp("playback spec/a.wav")
	if got := h.countAPI("uuid_recv_dtmf leg-1 00#"); got != 2 {
		t.Fatalf("filler sent %d times, want 2", got)
	}
	h.playbackDone()
	assertResults(t, h, "menu:@timeout play:@success bye:@hangup")
}

func TestInputWatchdogWorksWithStrictRegexp(t *testing.T) {
	flow := mustCompile(t, `{
	 "id":"t","name":"t","version":1,"start":"menu",
	 "nodes":[
	  {"id":"menu","runnable":"input",
	   "arguments":{"sound":"spec/menu.wav","min":4,"max":4,"regexp":"[1-9][0-9]{3}","timeout_seconds":1},
	   "transitions":[{"result":"@timeout","next":"next"},{"result":"@success","next":"bad"},
	    {"result":"@invalid","next":"bad"},{"result":"@error","next":"bad"}]},
	  {"id":"next","runnable":"playback","arguments":{"sound":"spec/after.wav"},
	   "transitions":[{"result":"@success","next":"bye"},{"result":"@timeout","next":"bye"},{"result":"@error","next":"bye"}]},
	  {"id":"bad","runnable":"hangup","arguments":{"cause":"SERVICE_UNAVAILABLE"}},
	  {"id":"bye","runnable":"hangup"}]}`)
	flow.Node("menu").Args.(*inputArgs).TimeoutS = Seconds(80 * time.Millisecond)
	h := newFlowHarness(t)
	h.call(flow)
	// FreeSWITCH gets a permissive pattern, so the filler always completes
	// the collection even though the authored regexp rejects zeros.
	h.awaitApp(`play_and_get_digits 4 4 1 5000 # spec/menu.wav silence_stream://250 result ^[0-9*#]+$ 5000`)
	h.awaitAPI("uuid_recv_dtmf leg-1 0000#")
	h.awaitApp("playback spec/after.wav")
	h.playbackDone()
	assertResults(t, h, "menu:@timeout next:@success bye:@hangup")
}

func TestInputRetriesInvalidValueAndPlaysInvalidSound(t *testing.T) {
	flow := mustCompile(t, `{
	 "id":"t","name":"t","version":1,"start":"menu",
	 "nodes":[
	  {"id":"menu","runnable":"input",
	   "arguments":{"sound":"spec/menu.wav","invalid_sound":"spec/wrong.wav","min":1,"max":1,"tries":2,"regexp":"[12]"},
	   "transitions":[{"result":"1","next":"one"},{"result":"@timeout","next":"bad"},
	    {"result":"@invalid","next":"bad"},{"result":"@error","next":"bad"}]},
	  {"id":"one","runnable":"hangup","arguments":{"cause":"USER_BUSY"}},
	  {"id":"bad","runnable":"hangup","arguments":{"cause":"NO_ANSWER"}}]}`)
	const app = `play_and_get_digits 1 1 1 5000 # spec/menu.wav spec/wrong.wav result ^[0-9*#]+$ 5000`
	h := newFlowHarness(t)
	h.call(flow)
	h.awaitApp(app)
	h.inputDone("success", "9")
	h.awaitApp("playback spec/wrong.wav")
	h.playbackDone()
	h.awaitAppCount(app, 2)
	h.inputDone("success", "1")
	h.awaitAPI(hangupCommand("USER_BUSY"))
	assertResults(t, h, "menu:input one:@hangup")
}

func TestCallerHangupEndsTheFlowWithoutAHangupCommand(t *testing.T) {
	h := newFlowHarness(t)
	flow := mustCompile(t, playbackFlow)
	before := completedCount(flow, "hangup")
	h.call(flow)
	h.awaitApp("playback spec/a.wav")
	h.hangUp("NORMAL_CLEARING")
	assertResults(t, h, "a:@hangup")
	if got := h.countHangups(); got != 0 {
		t.Fatalf("a hung-up call received %d hangup commands", got)
	}
	if after := completedCount(flow, "hangup"); after != before+1 {
		t.Fatalf("completed hangup = %d, want %d", after, before+1)
	}
}

func TestCallerHangupIsReportedEvenWhenTheEventIsDropped(t *testing.T) {
	flow := mustCompile(t, playbackFlow)
	flow.Node("a").Args.(*playbackArgs).TimeoutS = Seconds(5 * time.Second)
	before := completedCount(flow, "hangup")
	h := newFlowHarness(t)
	h.calls.HandleEvent(h.event("CHANNEL_CREATE"))
	waitFor(t, time.Second, func() bool {
		_, ok := h.calls.Get(testKey())
		return ok
	})
	actor := newActor(h.flow, flowLeg{key: testKey(), call: CallAttributes{ID: testCallID, Domain: testDomain},
		legID: testLeg, binding: "t@1", client: h.client}, flow)
	actor.inbox = make(chan actorMessage, 1)
	h.flow.mutex.Lock()
	h.flow.actors[testKey()] = actor
	h.flow.mutex.Unlock()
	actor.Start()
	h.awaitApp("playback spec/a.wav")
	// The hangup event itself is lost; closing the call still ends the flow,
	// and as the caller hanging up rather than as a shutdown.
	for range 3 {
		actor.Send(h.event("CHANNEL_EXECUTE_COMPLETE"))
	}
	h.hangUp("NORMAL_CLEARING")
	select {
	case <-actor.done:
	case <-time.After(3 * time.Second):
		t.Fatal("flow did not end with its call")
	}
	if got := completedCount(flow, "hangup"); got != before+1 {
		t.Fatalf("completed hangup = %d, want %d", got, before+1)
	}
	if got := completedCount(flow, "canceled"); got != 0 {
		t.Fatalf("a hung-up call was reported as canceled %d times", got)
	}
}

func TestHangupRetriesThenForceClosesTheCall(t *testing.T) {
	swap(t, &hangupRetryDelays, []time.Duration{0, 0})
	h := newFlowHarness(t)
	h.fail(hangupPrefix, errFakeCommand)
	failed := metrics.Counter("ivr_flow_hangup_failed_total", map[string]string{"domain": testDomain})
	before := failed.Load()
	h.call(mustCompile(t, `{"id":"t","name":"t","version":1,"start":"bye","nodes":[{"id":"bye","runnable":"hangup"}]}`))
	h.awaitIdle()
	waitFor(t, time.Second, func() bool {
		return h.countAPI(hangupCommand("NORMAL_CLEARING")) == hangupAttempts
	})
	// The caller must not stay parked: the call's own teardown takes over.
	waitFor(t, time.Second, func() bool {
		info, _ := h.endInfo()
		return info.EndReason == forceCloseReason
	})
	if info, _ := h.endInfo(); info.ActiveLegCount != 0 {
		t.Fatalf("legs still active after the force close: %+v", info.Legs)
	}
	if got := failed.Load(); got != before+1 {
		t.Fatalf("hangup failed counter = %d, want %d", got, before+1)
	}
}

func TestHangupSucceedsFirstTimeIsNotRetried(t *testing.T) {
	h := newFlowHarness(t)
	h.call(mustCompile(t, `{"id":"t","name":"t","version":1,"start":"bye","nodes":[{"id":"bye","runnable":"hangup","arguments":{"cause":"USER_BUSY"}}]}`))
	assertResults(t, h, "bye:@hangup")
	if got := h.countAPI(hangupCommand("USER_BUSY")); got != 1 {
		t.Fatalf("hangup commands = %d, want 1", got)
	}
}

// syncBuffer is a log sink that can be read while it is written.
type syncBuffer struct {
	mutex  sync.Mutex
	buffer bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	return b.buffer.Write(p)
}

func (b *syncBuffer) String() string {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	return b.buffer.String()
}

func TestInboxOverflowDropsEventsNotTheCall(t *testing.T) {
	flow := mustCompile(t, `{
	 "id":"t","name":"t","version":1,"start":"wait",
	 "nodes":[
	  {"id":"wait","runnable":"sleep","arguments":{"seconds":1},"transitions":[{"result":"@success","next":"bye"}]},
	  {"id":"bye","runnable":"hangup"}]}`)
	flow.Node("wait").Args.(*sleepArgs).Seconds = Seconds(200 * time.Millisecond)
	h := newFlowHarness(t)
	h.calls.HandleEvent(h.event("CHANNEL_CREATE"))
	waitFor(t, time.Second, func() bool {
		_, ok := h.calls.Get(testKey())
		return ok
	})
	var logs syncBuffer
	actor := newActor(h.flow, flowLeg{key: testKey(), call: CallAttributes{ID: testCallID, Domain: testDomain},
		legID: testLeg, binding: "t@1", client: h.client}, flow)
	actor.logger = slog.New(slog.NewTextHandler(&logs, nil))
	actor.inbox = make(chan actorMessage, 2)
	h.flow.mutex.Lock()
	h.flow.actors[testKey()] = actor
	h.flow.mutex.Unlock()
	dropped := metrics.Counter("ivr_flow_events_dropped_total", map[string]string{"domain": testDomain})
	before := dropped.Load()
	for range 20 {
		actor.Send(h.event("CHANNEL_EXECUTE_COMPLETE"))
	}
	if !strings.Contains(logs.String(), "flow inbox full") {
		t.Fatal("overflow was not reported")
	}
	// Two fit in the inbox; the rest are counted as dropped.
	if got := dropped.Load(); got != before+18 {
		t.Fatalf("dropped = %d, want %d", got, before+18)
	}
	actor.Start()
	// The flow runs to its end and hangs up exactly once, on its own terms.
	h.awaitAPI(hangupCommand("NORMAL_CLEARING"))
	assertResults(t, h, "wait:@success bye:@hangup")
	if got := h.countHangups(); got != 1 {
		t.Fatalf("hangup commands = %d, want 1", got)
	}
}

func TestQueueNodeRoutesTheQueueOutcomes(t *testing.T) {
	cases := []struct {
		name, cause, results string
		reject, done         error
	}{
		{"wait timed out", "NO_ANSWER", "q:@timeout silent:@hangup", nil, acd.ErrQueueTimeout},
		{"queue full", "USER_BUSY", "q:@overflow full:@hangup", nil, acd.ErrQueueFull},
		{"queue missing", "CALL_REJECTED", "q:@error failed:@hangup", acd.ErrQueueNotFound, nil},
		{"queue unavailable", "CALL_REJECTED", "q:@error failed:@hangup", nil, acd.ErrQueueUnavailable},
		{"queue full at enqueue", "USER_BUSY", "q:@overflow full:@hangup", acd.ErrQueueFull, nil},
		{"wait canceled", "CALL_REJECTED", "q:@error failed:@hangup", nil, acd.ErrQueueCanceled},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newFlowHarness(t)
			h.queue.reject = tc.reject
			h.call(mustCompile(t, queueFlow))
			h.queue.awaitEnqueued(t)
			if tc.done != nil {
				h.queue.finish(tc.done)
			}
			h.awaitAPI(hangupCommand(tc.cause))
			assertResults(t, h, tc.results)
		})
	}
}

func TestQueueNodeHandsTheCallOverWhenAnAgentAnswers(t *testing.T) {
	h := newFlowHarness(t)
	h.call(mustCompile(t, queueFlow))
	h.queue.awaitEnqueued(t)
	if got := h.countAPI("uuid_setvar " + testLeg + " " + parkAfterBridgeVariable); got != 0 {
		t.Fatalf("a handoff-only queue armed park_after_bridge %d times", got)
	}
	req := h.queue.sentRequest()
	if req.QueueName != "support" || req.Domain != testDomain || req.CallerLegID != testLeg ||
		req.CallKey != testKey() || req.MaxWait != 0 {
		t.Fatalf("unexpected queue request: %+v", req)
	}
	h.queue.finish(nil)
	assertResults(t, h, "q:@success")
	if got := h.countHangups(); got != 0 {
		t.Fatalf("a connected call received %d hangup commands", got)
	}
}

func TestQueueNodeWatchdogCancelsTheWait(t *testing.T) {
	flow := mustCompile(t, queueFlow)
	flow.Node("q").Args.(*queueArgs).MaxWaitS = Seconds(40 * time.Millisecond)
	swap(t, &queueWaitMargin, 40*time.Millisecond)
	h := newFlowHarness(t)
	h.call(flow)
	h.queue.awaitEnqueued(t)
	h.awaitAPI(hangupCommand("NO_ANSWER"))
	assertResults(t, h, "q:@timeout silent:@hangup")
	if !h.queue.canceled() {
		t.Fatal("the queue wait was left standing after the node gave up")
	}
}

func TestQueueNodeEndsWhenTheCallerHangsUp(t *testing.T) {
	h := newFlowHarness(t)
	h.call(mustCompile(t, queueFlow))
	h.queue.awaitEnqueued(t)
	h.hangUp("NORMAL_CLEARING")
	assertResults(t, h, "q:@hangup")
	if !h.queue.canceled() {
		t.Fatal("the queue wait was left standing after the caller hung up")
	}
	if got := h.countHangups(); got != 0 {
		t.Fatalf("a hung-up call received %d hangup commands", got)
	}
}

func TestQueueNodePassesHangupCancelReason(t *testing.T) {
	t.Run("caller hangup passes CancelCallerHangup", func(t *testing.T) {
		h := newFlowHarness(t)
		h.call(mustCompile(t, queueFlow))
		h.queue.awaitEnqueued(t)
		h.hangUp("NORMAL_CLEARING")
		assertResults(t, h, "q:@hangup")
		if got := h.queue.cancelReason(); got != acd.CancelCallerHangup {
			t.Fatalf("cancel reason = %v, want CancelCallerHangup", got)
		}
	})
	t.Run("watchdog passes CancelByFlow", func(t *testing.T) {
		flow := mustCompile(t, queueFlow)
		flow.Node("q").Args.(*queueArgs).MaxWaitS = Seconds(40 * time.Millisecond)
		swap(t, &queueWaitMargin, 40*time.Millisecond)
		h := newFlowHarness(t)
		h.call(flow)
		h.queue.awaitEnqueued(t)
		h.awaitAPI(hangupCommand("NO_ANSWER"))
		assertResults(t, h, "q:@timeout silent:@hangup")
		if got := h.queue.cancelReason(); got != acd.CancelByFlow {
			t.Fatalf("cancel reason = %v, want CancelByFlow", got)
		}
	})
}

func TestTransferDeviceWaitsForTheAnswer(t *testing.T) {
	cases := []struct {
		name, cause, results string
		done, reject         error
	}{
		{"target busy", "USER_BUSY", "x:@busy busy:@hangup", tpcontrol.ErrConnectTargetBusy, nil},
		{"target did not answer", "NO_ANSWER", "x:@no_answer silent:@hangup", tpcontrol.ErrConnectTargetNoAnswer, nil},
		{"connect timed out", "NO_ANSWER", "x:@no_answer silent:@hangup", tpcontrol.ErrConnectTimeout, nil},
		{"connect failed", "CALL_REJECTED", "x:@error failed:@hangup",
			fmt.Errorf("%w: originate failed", tpcontrol.ErrConnectFailed), nil},
		{"connect not submitted", "CALL_REJECTED", "x:@error failed:@hangup", nil, errors.New("node unavailable")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newFlowHarness(t)
			h.connect.reject = tc.reject
			h.call(mustCompile(t, transferFlow))
			h.connect.awaitEnqueued(t)
			if tc.done != nil {
				h.connect.finish(tc.done)
			}
			h.awaitAPI(hangupCommand(tc.cause))
			assertResults(t, h, tc.results)
			if got := h.connect.cancels.Load(); got != 0 {
				t.Fatalf("a settled connect was canceled %d times", got)
			}
		})
	}
}

func TestTransferDeviceHandsTheCallOverWhenTheTargetAnswers(t *testing.T) {
	h := newFlowHarness(t)
	h.call(mustCompile(t, transferFlow))
	h.connect.awaitEnqueued(t)
	if got := h.countAPI("uuid_setvar " + testLeg + " " + parkAfterBridgeVariable); got != 0 {
		t.Fatalf("a handoff-only transfer armed park_after_bridge %d times", got)
	}
	req := h.connect.sentRequest()
	if req.TargetDeviceNumber != "1002" || req.TargetDomain != testDomain || req.SourceLegID != testLeg ||
		req.LegRole != "callee" || req.Timeout != 30*time.Second || req.CallKey != testKey() {
		t.Fatalf("unexpected connect request: %+v", req)
	}
	h.connect.finish(nil)
	assertResults(t, h, "x:@success")
	if got := h.countHangups(); got != 0 {
		t.Fatalf("a connected call received %d hangup commands", got)
	}
}

func TestTransferDeviceArmsParkAfterBridgeWhenFlowWaits(t *testing.T) {
	const flowDef = `{
	 "id":"t","name":"t","version":1,"start":"x",
	 "nodes":[
	  {"id":"x","runnable":"transfer","arguments":{"target":"1002","transfer_mode":"device"},
	   "transitions":[
	    {"result":"@success","next":"wait"},
	    {"result":"@no_answer","next":"bye"},{"result":"@busy","next":"bye"},{"result":"@error","next":"bye"}]},
	  {"id":"wait","runnable":"wait_bridge_end",
	   "transitions":[{"result":"@ended","next":"survey"},{"result":"@timeout","next":"bye"}]},
	  {"id":"survey","runnable":"playback","arguments":{"sound":"spec/survey.wav"},
	   "transitions":[{"result":"@success","next":"bye"},{"result":"@timeout","next":"bye"},{"result":"@error","next":"bye"}]},
	  {"id":"bye","runnable":"hangup"}]}`
	h := newFlowHarness(t)
	h.call(mustCompile(t, flowDef))
	h.connect.awaitEnqueued(t)
	if !slices.Contains(h.apiCommands(), "uuid_setvar "+testLeg+" "+parkAfterBridgeVariable+" true") {
		t.Fatal("transfer did not arm park_after_bridge before the bridge")
	}
	h.connect.finish(nil)
	h.tWait(func() bool {
		runs, err := h.flow.runStore.ListRuns(context.Background(), FlowRunFilter{CallID: testCallID})
		if err != nil {
			return false
		}
		for _, run := range runs {
			if run.Status == RunRunning && run.CurrentNode == "wait" {
				return true
			}
		}
		return false
	})
	unbridge := h.event("CHANNEL_UNBRIDGE")
	unbridge.Set("Bridge-A-Unique-ID", testLeg)
	unbridge.Set("Bridge-B-Unique-ID", "callee-leg")
	h.calls.HandleEvent(unbridge)
	// The bridge really ended: nothing re-bridged the caller.
	h.reply("uuid_getvar "+testLeg+" bridge_uuid", "_undef_")
	h.awaitApp("playback spec/survey.wav")
	h.playbackDone()
	assertResults(t, h, "x:@success wait:@ended survey:@success bye:@hangup")
	if !slices.Contains(h.apiCommands(), "uuid_setvar "+testLeg+" "+parkAfterBridgeVariable) {
		t.Fatal("wait_bridge_end did not clear park_after_bridge")
	}
}

func TestTransferDeviceWatchdogCancelsTheConnect(t *testing.T) {
	flow := mustCompile(t, transferFlow)
	flow.Node("x").Args.(*transferArgs).TimeoutS = Seconds(40 * time.Millisecond)
	swap(t, &connectWaitMargin, 40*time.Millisecond)
	h := newFlowHarness(t)
	h.call(flow)
	h.connect.awaitEnqueued(t)
	h.awaitAPI(hangupCommand("NO_ANSWER"))
	assertResults(t, h, "x:@no_answer silent:@hangup")
	if got := h.connect.cancels.Load(); got != 1 {
		t.Fatalf("connect canceled %d times, want 1", got)
	}
}

func TestTransferDeviceEndsWhenTheCallerHangsUp(t *testing.T) {
	h := newFlowHarness(t)
	h.call(mustCompile(t, transferFlow))
	h.connect.awaitEnqueued(t)
	h.hangUp("NORMAL_CLEARING")
	assertResults(t, h, "x:@hangup")
	if got := h.countHangups(); got != 0 {
		t.Fatalf("a hung-up call received %d hangup commands", got)
	}
}

func TestTransferDialplanHandsTheCallToTheDialplan(t *testing.T) {
	const flowDef = `{
	 "id":"t","name":"t","version":1,"start":"x",
	 "nodes":[
	  {"id":"x","runnable":"transfer","arguments":{"target":"9999","transfer_mode":"dialplan"},
	   "transitions":[{"result":"@no_answer","next":"bye"},{"result":"@busy","next":"bye"},{"result":"@error","next":"bye"}]},
	  {"id":"bye","runnable":"hangup","arguments":{"cause":"CALL_REJECTED"}}]}`

	t.Run("transferred", func(t *testing.T) {
		h := newFlowHarness(t)
		h.call(mustCompile(t, flowDef))
		assertResults(t, h, "x:@success")
		apis := h.apiCommands()
		// The marker is unset by leaving the value out, not by "_undef_".
		if !slices.Contains(apis, "uuid_setvar "+testLeg+" cc_flow_id") {
			t.Fatalf("flow marker not cleared: %q", apis)
		}
		if !slices.Contains(apis, "uuid_transfer "+testLeg+" 9999 XML default") {
			t.Fatalf("transfer command missing: %q", apis)
		}
		if got := h.countHangups(); got != 0 {
			t.Fatalf("a transferred call received %d hangup commands", got)
		}
	})

	t.Run("transfer refused", func(t *testing.T) {
		h := newFlowHarness(t)
		h.fail("uuid_transfer", errFakeCommand)
		h.call(mustCompile(t, flowDef))
		assertResults(t, h, "x:@error bye:@hangup")
		if got := h.countAPI(hangupCommand("CALL_REJECTED")); got != 1 {
			t.Fatalf("hangup commands = %d, want 1", got)
		}
	})
}

func TestTemplatesReadFlowVariablesAndCallAttributes(t *testing.T) {
	h := newFlowHarness(t)
	h.call(mustCompile(t, `{
	 "id":"t","name":"t","version":1,"start":"menu",
	 "nodes":[
	  {"id":"menu","runnable":"input",
	   "arguments":{"sound":"spec/menu.wav","store_variable":"account","min":3,"max":8},
	   "transitions":[{"result":"@success","next":"greet"},{"result":"@timeout","next":"bye"},
	    {"result":"@invalid","next":"bye"},{"result":"@error","next":"bye"}]},
	  {"id":"greet","runnable":"assignment",
	   "arguments":{"variable":"hello","value":"spec/hello_${account}_${call.caller_number}.wav"},
	   "transitions":[{"result":"@success","next":"play"},{"result":"@error","next":"bye"}]},
	  {"id":"play","runnable":"playback","arguments":{"sound":"${hello}"},
	   "transitions":[{"result":"@success","next":"hand"},{"result":"@timeout","next":"hand"},{"result":"@error","next":"hand"}]},
	  {"id":"hand","runnable":"transfer","arguments":{"target":"${account}","transfer_mode":"dialplan"},
	   "transitions":[{"result":"@no_answer","next":"bye"},{"result":"@busy","next":"bye"},{"result":"@error","next":"bye"}]},
	  {"id":"bye","runnable":"hangup"}]}`))
	h.awaitApp(`play_and_get_digits 3 8 1 5000 # spec/menu.wav silence_stream://250 account ^[0-9*#]+$ 5000`)
	h.inputDone("success", "4821")
	h.awaitApp("playback spec/hello_4821_" + testCaller + ".wav")
	h.playbackDone()
	assertResults(t, h, "menu:input greet:@success play:@success hand:@success")
	if !slices.Contains(h.apiCommands(), "uuid_transfer "+testLeg+" 4821 XML default") {
		t.Fatalf("transfer did not use the stored value: %q", h.apiCommands())
	}
}

func TestInputDigitsAreNotPersistedInFlowSteps(t *testing.T) {
	h := newFlowHarness(t)
	flow := mustCompile(t, `{
	 "id":"t","name":"t","version":1,"start":"menu",
	 "variables":[{"name":"code","type":"string","default":""}],
	 "nodes":[
	  {"id":"menu","runnable":"input",
	   "arguments":{"sound":"spec/menu.wav","store_variable":"code","min":4,"max":4},
	   "transitions":[{"result":"@success","next":"bye"},{"result":"@timeout","next":"bye"},
	    {"result":"@invalid","next":"bye"},{"result":"@error","next":"bye"}]},
	  {"id":"bye","runnable":"hangup"}]}`)
	h.call(flow)
	h.awaitApp(`play_and_get_digits 4 4 1 5000 # spec/menu.wav silence_stream://250 code ^[0-9*#]+$ 5000`)
	h.inputDone("success", "4821")
	assertResults(t, h, "menu:input bye:@hangup")
	var run FlowRun
	waitFor(t, 3*time.Second, func() bool {
		runs, err := h.flow.runStore.ListRuns(context.Background(), FlowRunFilter{CallID: testCallID})
		if err != nil || len(runs) != 1 || runs[0].Status != RunCompleted {
			return false
		}
		run = runs[0]
		return true
	})
	if strings.Contains(run.CurrentNode, "4821") || strings.Contains(run.EndReason, "4821") {
		t.Fatalf("run leaked input digits: %+v", run)
	}
	steps := h.flowSteps()
	if len(steps) != 2 || steps[0].Result != "input" {
		t.Fatalf("steps = %+v", steps)
	}
	for _, record := range steps {
		fields := map[string]string{
			"node": record.Node, "flow_node_id": record.FlowNodeID,
			"title": record.Title, "runnable": record.Runnable,
			"arguments": record.Arguments, "result": record.Result, "error": record.Error,
		}
		for name, value := range fields {
			if strings.Contains(value, "4821") {
				t.Fatalf("flow step field %s leaked input digits: %q", name, value)
			}
		}
	}
}

func TestInputExpandsItsInvalidSoundTemplate(t *testing.T) {
	h := newFlowHarness(t)
	h.call(mustCompile(t, `{
	 "id":"t","name":"t","version":1,"start":"set",
	 "nodes":[
	  {"id":"set","runnable":"assignment","arguments":{"variable":"wrong","value":"spec/wrong.wav"},
	   "transitions":[{"result":"@success","next":"menu"},{"result":"@error","next":"menu"}]},
	  {"id":"menu","runnable":"input",
	   "arguments":{"sound":"spec/menu.wav","invalid_sound":"${wrong}"},
	   "transitions":[{"result":"@success","next":"bye"},{"result":"@timeout","next":"bye"},
	    {"result":"@invalid","next":"bye"},{"result":"@error","next":"bye"}]},
	  {"id":"bye","runnable":"hangup"}]}`))
	h.awaitApp(`play_and_get_digits 1 1 1 5000 # spec/menu.wav spec/wrong.wav result ^[0-9*#]+$ 5000`)
	h.inputDone("success", "1")
	assertResults(t, h, "set:@success menu:input bye:@hangup")
}

func TestInputRejectsAValueItsOwnRuleRejects(t *testing.T) {
	h := newFlowHarness(t)
	h.call(mustCompile(t, `{
	 "id":"t","name":"t","version":1,"start":"menu",
	 "nodes":[
	  {"id":"menu","runnable":"input","arguments":{"sound":"spec/menu.wav","regexp":"[12]"},
	   "transitions":[{"result":"1","next":"one"},{"result":"@success","next":"other"},
	    {"result":"@timeout","next":"bye"},{"result":"@invalid","next":"wrong"},{"result":"@error","next":"bye"}]},
	  {"id":"one","runnable":"hangup","arguments":{"cause":"USER_BUSY"}},
	  {"id":"other","runnable":"hangup","arguments":{"cause":"NO_ANSWER"}},
	  {"id":"wrong","runnable":"hangup","arguments":{"cause":"CALL_REJECTED"}},
	  {"id":"bye","runnable":"hangup"}]}`))
	h.awaitApp(`play_and_get_digits 1 1 1 5000 # spec/menu.wav silence_stream://250 result ^[0-9*#]+$ 5000`)
	// FreeSWITCH accepted it; the node's own rule must still decide.
	h.inputDone("success", "9")
	assertResults(t, h, "menu:@invalid wrong:@hangup")
}

func TestAssignmentOfAnUnsetVariableRoutesError(t *testing.T) {
	h := newFlowHarness(t)
	h.call(mustCompile(t, `{
	 "id":"t","name":"t","version":1,"start":"ask",
	 "nodes":[
	  {"id":"ask","runnable":"condition","arguments":{"variable":"language","empty":true},
	   "transitions":[{"result":"@true","next":"set"},{"result":"@false","next":"greet"}]},
	  {"id":"set","runnable":"assignment","arguments":{"variable":"language","value":"en"},
	   "transitions":[{"result":"@success","next":"greet"},{"result":"@error","next":"sorry"}]},
	  {"id":"greet","runnable":"assignment","arguments":{"variable":"file","value":"spec/${missing}.wav"},
	   "transitions":[{"result":"@success","next":"sorry"},{"result":"@error","next":"late"}]},
	  {"id":"late","runnable":"assignment","arguments":{"variable":"missing","value":"1"},
	   "transitions":[{"result":"@success","next":"end"},{"result":"@error","next":"sorry"}]},
	  {"id":"end","runnable":"hangup","arguments":{"cause":"EXCHANGE_ROUTING_ERROR"}},
	  {"id":"sorry","runnable":"hangup","arguments":{"cause":"SERVICE_UNAVAILABLE"}}]}`))
	// missing is written later in the flow, so the definition compiles; at
	// the time greet reads it, it has no value.
	assertResults(t, h, "ask:@true set:@success greet:@error late:@success end:@hangup")
}

func TestConditionOperators(t *testing.T) {
	const flowDef = `{
	 "id":"t","name":"t","version":1,"start":"menu",
	 "nodes":[
	  {"id":"menu","runnable":"input","arguments":{"sound":"spec/menu.wav","store_variable":"code","max":8},
	   "transitions":[{"result":"@success","next":"test"},{"result":"@timeout","next":"no"},
	    {"result":"@invalid","next":"no"},{"result":"@error","next":"no"}]},
	  {"id":"test","runnable":"condition","arguments":{"variable":"code",%s},
	   "transitions":[{"result":"@true","next":"yes"},{"result":"@false","next":"no"}]},
	  {"id":"yes","runnable":"hangup","arguments":{"cause":"USER_BUSY"}},
	  {"id":"no","runnable":"assignment","arguments":{"variable":"later","value":"1"},
	   "transitions":[{"result":"@success","next":"end"},{"result":"@error","next":"end"}]},
	  {"id":"end","runnable":"hangup","arguments":{"cause":"NO_ANSWER"}}]}`
	const app = `play_and_get_digits 1 8 1 5000 # spec/menu.wav silence_stream://250 code ^[0-9*#]+$ 5000`
	cases := []struct {
		operator, digits, results string
	}{
		{`"equals":1`, "1", "menu:input test:@true yes:@hangup"},
		{`"equals":2`, "1", "menu:input test:@false no:@success end:@hangup"},
		{`"not_equals":9`, "1", "menu:input test:@true yes:@hangup"},
		{`"in":[7,8,9]`, "8", "menu:input test:@true yes:@hangup"},
		{`"in":[7,8,9]`, "5", "menu:input test:@false no:@success end:@hangup"},
		{`"matches":"^1[0-9]{2}$"`, "123", "menu:input test:@true yes:@hangup"},
		{`"matches":"^1[0-9]{2}$"`, "12", "menu:input test:@false no:@success end:@hangup"},
		// later is only set after the condition, so it reads as empty here.
		{`"variable":"later","empty":true`, "1", "menu:input test:@true yes:@hangup"},
		{`"variable":"later","empty":false`, "1", "menu:input test:@false no:@success end:@hangup"},
		{`"variable":"call.caller_number","equals":"` + testCaller + `"`, "1", "menu:input test:@true yes:@hangup"},
		{`"variable":"call.caller_number","equals":"1001"`, "1", "menu:input test:@false no:@success end:@hangup"},
		{`"variable":"call.destination","empty":true`, "1", "menu:input test:@true yes:@hangup"},
	}
	for _, tc := range cases {
		t.Run(tc.operator+" "+tc.digits, func(t *testing.T) {
			h := newFlowHarness(t)
			h.call(mustCompile(t, fmt.Sprintf(flowDef, tc.operator)))
			h.awaitApp(app)
			h.inputDone("success", tc.digits)
			assertResults(t, h, tc.results)
		})
	}
}

// stubbedResult is what a stubbed node returns.
type stubbedResult struct {
	step Step
	err  error
}

// runStubbed runs flow with node execution replaced by results. It returns
// the nodes that ran and the commands that reached FreeSWITCH.
func runStubbed(t *testing.T, flow *Flow, results map[string]stubbedResult) (ran []string, apis []string) {
	t.Helper()
	h := newFlowHarness(t)
	actor := newActor(h.flow, flowLeg{key: testKey(), call: CallAttributes{ID: testCallID, Domain: testDomain},
		legID: testLeg, binding: "t@1", client: h.client}, flow)
	var mutex sync.Mutex
	actor.execute = func(_ *Run, node *Node) (Step, error) {
		mutex.Lock()
		ran = append(ran, node.ID)
		mutex.Unlock()
		result := results[node.ID]
		return result.step, result.err
	}
	actor.Start()
	select {
	case <-actor.done:
	case <-time.After(3 * time.Second):
		t.Fatal("flow did not end")
	}
	mutex.Lock()
	defer mutex.Unlock()
	return ran, h.apiCommands()
}

// stubChain goes s -> fix -> bye, with nothing to fall back to.
const stubChain = `{
 "id":"t","name":"t","version":1,"start":"s",
 "nodes":[
  {"id":"s","runnable":"sleep","arguments":{"seconds":1},"transitions":[{"result":"@success","next":"fix"}]},
  {"id":"fix","runnable":"input","arguments":{"sound":"spec/fix.wav"},
   "transitions":[{"result":"@success","next":"bye"},{"result":"@timeout","next":"bye"},
    {"result":"@invalid","next":"bye"},{"result":"@error","next":"bye"}]},
  {"id":"bye","runnable":"hangup"}]}`

// stubLoop lets s lead back to itself. With a fallback, bye is where an
// unroutable result is sent.
const stubLoop = `{
 "id":"t","name":"t","version":1,"start":"s"%s,
 "nodes":[
  {"id":"s","runnable":"sleep","arguments":{"seconds":1},"transitions":[{"result":"@success","next":"s"}]}%s]}`

func TestActorFallbackAndLimits(t *testing.T) {
	const (
		withFallback = `,"fallback":"bye"`
		fallbackNode = `,{"id":"bye","runnable":"hangup"}`
	)
	weird := stubbedResult{step: Step{Result: "weird"}}
	ends := stubbedResult{step: Step{Result: ResultHangup, Call: CallHungUp}}
	fine := stubbedResult{step: Step{Result: ResultSuccess}}
	cases := []struct {
		name, def, completed, fallbackReason string
		fallback                             uint64
		results                              map[string]stubbedResult
		// sRuns is how many times s loops before wantRan; zero means the
		// nodes that ran are exactly wantRan.
		sRuns       int
		wantRan     []string
		wantHangups int
	}{
		{
			name: "an unroutable result ends the call", def: stubChain,
			completed: "no_route", results: map[string]stubbedResult{"s": weird},
			wantRan: []string{"s"}, wantHangups: 1,
		},
		{
			name: "an unroutable result goes to the fallback", def: fmt.Sprintf(stubLoop, withFallback, fallbackNode),
			completed: "hangup", fallbackReason: "no_route", fallback: 1,
			results: map[string]stubbedResult{"s": weird, "bye": ends},
			wantRan: []string{"s", "bye"},
		},
		{
			name: "the fallback runs once", def: fmt.Sprintf(stubLoop, withFallback, fallbackNode),
			completed: "fallback_failed", fallbackReason: "no_route", fallback: 1,
			results: map[string]stubbedResult{"s": weird, "bye": weird},
			wantRan: []string{"s", "bye"}, wantHangups: 1,
		},
		{
			name: "a failed node takes its error edge", def: stubChain,
			completed: "hangup",
			results:   map[string]stubbedResult{"s": fine, "fix": {err: errors.New("kind blew up")}, "bye": ends},
			wantRan:   []string{"s", "fix", "bye"},
		},
		{
			name: "steps are bounded", def: fmt.Sprintf(stubLoop, "", ""),
			completed: "max_steps", results: map[string]stubbedResult{"s": fine},
			sRuns: maxFlowSteps, wantHangups: 1,
		},
		{
			name:      "steps are bounded, and a failing fallback still ends the call",
			def:       fmt.Sprintf(stubLoop, withFallback, fallbackNode),
			completed: "fallback_failed", fallbackReason: "max_steps", fallback: 1,
			results: map[string]stubbedResult{"s": fine, "bye": weird},
			sRuns:   maxFlowSteps, wantRan: []string{"bye"}, wantHangups: 1,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			flow := mustCompile(t, tc.def)
			flow.ID = "stub-" + strings.ReplaceAll(tc.name, " ", "-")
			before := completedCount(flow, tc.completed)
			fallbackLabels := map[string]string{
				"domain": testDomain, "flow_id": flow.ID, "flow_version": "1", "reason": tc.fallbackReason,
			}
			var beforeFallback uint64
			if tc.fallbackReason != "" {
				beforeFallback = metrics.Counter("ivr_flow_fallback_total", fallbackLabels).Load()
			}
			ran, apis := runStubbed(t, flow, tc.results)
			want := append(slices.Repeat([]string{"s"}, tc.sRuns), tc.wantRan...)
			if !slices.Equal(ran, want) {
				t.Fatalf("ran %d nodes %q, want %q", len(ran), ran, want)
			}
			hangups := slices.DeleteFunc(slices.Clone(apis), func(c string) bool {
				return !strings.HasPrefix(c, hangupPrefix)
			})
			if len(hangups) != tc.wantHangups {
				t.Fatalf("hangup commands = %d, want %d: %q", len(hangups), tc.wantHangups, apis)
			}
			if after := completedCount(flow, tc.completed); after != before+1 {
				t.Fatalf("completed %s = %d, want %d", tc.completed, after, before+1)
			}
			if tc.fallbackReason != "" {
				after := metrics.Counter("ivr_flow_fallback_total", fallbackLabels).Load()
				if after != beforeFallback+tc.fallback {
					t.Fatalf("fallback %s = %d, want %d", tc.fallbackReason, after, beforeFallback+tc.fallback)
				}
			}
		})
	}
}

func TestQueueConnectedCanContinueAfterBridgeEnds(t *testing.T) {
	const flowDef = `{
	 "id":"t","name":"t","version":1,"start":"q",
	 "nodes":[
	  {"id":"q","runnable":"queue","arguments":{"queue_name":"support"},
	   "transitions":[
	    {"result":"@success","next":"wait"},
	    {"result":"@timeout","next":"bye"},{"result":"@overflow","next":"bye"},{"result":"@error","next":"bye"}]},
	  {"id":"wait","runnable":"wait_bridge_end",
	   "transitions":[{"result":"@ended","next":"survey"},{"result":"@timeout","next":"bye"}]},
	  {"id":"survey","runnable":"playback","arguments":{"sound":"spec/survey.wav"},
	   "transitions":[{"result":"@success","next":"bye"},{"result":"@timeout","next":"bye"},{"result":"@error","next":"bye"}]},
	  {"id":"bye","runnable":"hangup"}]}`
	h := newFlowHarness(t)
	h.call(mustCompile(t, flowDef))
	h.queue.awaitEnqueued(t)
	if !slices.Contains(h.apiCommands(), "uuid_setvar "+testLeg+" "+parkAfterBridgeVariable+" true") {
		t.Fatal("queue did not arm park_after_bridge before the bridge")
	}
	h.queue.finish(nil)
	h.tWait(func() bool {
		runs, err := h.flow.runStore.ListRuns(context.Background(), FlowRunFilter{CallID: testCallID})
		if err != nil {
			return false
		}
		for _, run := range runs {
			if run.Status == RunRunning && run.CurrentNode == "wait" {
				return true
			}
		}
		return false
	})
	unbridge := h.event("CHANNEL_UNBRIDGE")
	unbridge.Set("Bridge-A-Unique-ID", testLeg)
	unbridge.Set("Bridge-B-Unique-ID", "agent-leg")
	h.calls.HandleEvent(unbridge)
	// The bridge really ended: nothing re-bridged the caller.
	h.reply("uuid_getvar "+testLeg+" bridge_uuid", "_undef_")
	h.awaitApp("playback spec/survey.wav")
	h.playbackDone()
	assertResults(t, h, "q:@success wait:@ended survey:@success bye:@hangup")
	if !slices.Contains(h.apiCommands(), "uuid_setvar "+testLeg+" "+parkAfterBridgeVariable) {
		t.Fatal("wait_bridge_end did not clear park_after_bridge")
	}
}

func TestFlowRunRecordsHandoffAndSteps(t *testing.T) {
	h := newFlowHarness(t)
	flow := mustCompile(t, queueFlow)
	h.call(flow)
	h.queue.awaitEnqueued(t)
	h.queue.finish(nil)
	assertResults(t, h, "q:@success")
	var run *FlowRun
	waitFor(t, 3*time.Second, func() bool {
		runs, err := h.flow.runStore.ListRuns(context.Background(), FlowRunFilter{CallID: testCallID})
		if err != nil || len(runs) != 1 || runs[0].Status != RunHandedOff {
			return false
		}
		run = &runs[0]
		return true
	})
	if run.FlowID != "t" || run.FlowVersion != 1 {
		t.Fatalf("run = %+v", run)
	}
	steps := h.flowSteps()
	if len(steps) != 1 || steps[0].FlowNodeID != "q" || steps[0].Result != ResultSuccess || steps[0].RunID != run.ID {
		t.Fatalf("steps = %+v", steps)
	}
}

func TestDeclaredVariableDefaultsAreAvailableToTemplates(t *testing.T) {
	const flowDef = `{
	 "id":"t","name":"t","version":1,"start":"a",
	 "variables":[{"name":"greeting","type":"string","default":"spec/default.wav"}],
	 "nodes":[
	  {"id":"a","runnable":"playback","arguments":{"sound":"${greeting}"},
	   "transitions":[{"result":"@success","next":"bye"},{"result":"@error","next":"bye"}]},
	  {"id":"bye","runnable":"hangup"}]}`
	h := newFlowHarness(t)
	h.call(mustCompile(t, flowDef))
	h.awaitApp("playback spec/default.wav")
	h.playbackDone()
	assertResults(t, h, "a:@success bye:@hangup")
}

func TestRuntimeContractViolationRoutesError(t *testing.T) {
	before := metrics.Counter("ivr_flow_contract_violation_total", map[string]string{
		"domain": testDomain, "flow_id": "t", "node_id": "a", "runnable": "playback",
	}).Load()
	flow := mustCompile(t, `{"id":"t","name":"t","version":1,"start":"a",
	 "nodes":[
	  {"id":"a","runnable":"playback","arguments":{"sound":"spec/a.wav"},
	   "transitions":[{"result":"@success","next":"done"},{"result":"@timeout","next":"done"},{"result":"@error","next":"done"}]},
	  {"id":"done","runnable":"hangup"}]}`)
	actor := newActor(NewManager(context.Background(), nil, nil, testManagerLogger()),
		flowLeg{key: testKey(), call: CallAttributes{ID: testCallID, Domain: testDomain},
			legID: testLeg, binding: "t@1"}, flow)
	actor.execute = nil
	// Replace the kind execution with a result the playback kind cannot produce.
	original := flow.Node("a").Kind
	flow.Node("a").Kind = stubKind{Kind: original, result: "bogus"}
	actor.execute = executeNode
	actor.Start()
	select {
	case <-actor.done:
	case <-time.After(3 * time.Second):
		t.Fatal("flow did not end")
	}
	after := metrics.Counter("ivr_flow_contract_violation_total", map[string]string{
		"domain": testDomain, "flow_id": "t", "node_id": "a", "runnable": "playback",
	}).Load()
	if after != before+1 {
		t.Fatalf("contract violation counter = %d, want %d", after, before+1)
	}
}

type stubKind struct {
	Kind
	result string
}

func (k stubKind) execute(context.Context, *Run, Args) (Step, error) {
	return Step{Result: k.result}, nil
}

func TestExpressionNodeEvaluatesBooleanConditions(t *testing.T) {
	const flowDef = `{
	 "id":"t","name":"t","version":1,"start":"set",
	 "nodes":[
	  {"id":"set","runnable":"assignment","arguments":{"variable":"account","value":"1"},
	   "transitions":[{"result":"@success","next":"check"},{"result":"@error","next":"no"}]},
	  {"id":"check","runnable":"expression",
	   "arguments":{"expression":"account in [\"1\", \"2\"] and len(account) == 1 and not empty(account)"},
	   "transitions":[{"result":"@true","next":"yes"},{"result":"@false","next":"no"},{"result":"@error","next":"no"}]},
	  {"id":"yes","runnable":"hangup","arguments":{"cause":"USER_BUSY"}},
	  {"id":"no","runnable":"hangup","arguments":{"cause":"NO_ANSWER"}}]}`
	h := newFlowHarness(t)
	h.call(mustCompile(t, flowDef))
	h.awaitAPI(hangupCommand("USER_BUSY"))
	assertResults(t, h, "set:@success check:@true yes:@hangup")

	const falseFlow = `{
	 "id":"t2","name":"t2","version":1,"start":"check",
	 "variables":[{"name":"account","default":"9"}],
	 "nodes":[
	  {"id":"check","runnable":"expression",
	   "arguments":{"expression":"account in [\"1\", \"2\"] or empty(account)"},
	   "transitions":[{"result":"@true","next":"yes"},{"result":"@false","next":"no"},{"result":"@error","next":"no"}]},
	  {"id":"yes","runnable":"hangup","arguments":{"cause":"USER_BUSY"}},
	  {"id":"no","runnable":"hangup","arguments":{"cause":"NO_ANSWER"}}]}`
	h2 := newFlowHarness(t)
	h2.call(mustCompile(t, falseFlow))
	h2.awaitAPI(hangupCommand("NO_ANSWER"))
	assertResults(t, h2, "check:@false no:@hangup")
}

func TestExpressionUsesDeclaredBoolAndNumberTypes(t *testing.T) {
	h := newFlowHarness(t)
	h.call(mustCompile(t, `{"id":"t","name":"t","version":1,"start":"check",
	 "variables":[{"name":"enabled","type":"bool","default":false},{"name":"count","type":"number","default":0}],
	 "nodes":[
	  {"id":"check","runnable":"expression","arguments":{"expression":"not enabled and count == 0"},
	   "transitions":[{"result":"@true","next":"yes"},{"result":"@false","next":"no"},{"result":"@error","next":"no"}]},
	  {"id":"yes","runnable":"hangup","arguments":{"cause":"USER_BUSY"}},
	  {"id":"no","runnable":"hangup","arguments":{"cause":"NO_ANSWER"}}]}`))
	h.awaitAPI(hangupCommand("USER_BUSY"))
	assertResults(t, h, "check:@true yes:@hangup")
}

func TestSwitchRoutesMatchedCaseAndDefault(t *testing.T) {
	flowDef := func(value string) string {
		return `{"id":"t","name":"t","version":1,"start":"set",
		 "nodes":[
		  {"id":"set","runnable":"assignment","arguments":{"variable":"choice","value":"` + value + `"},
		   "transitions":[{"result":"@success","next":"sw"},{"result":"@error","next":"no"}]},
		  {"id":"sw","runnable":"switch","arguments":{"variable":"choice","cases":["1","2"]},
		   "transitions":[{"result":"1","next":"yes"},{"result":"2","next":"yes"},{"result":"@success","next":"no"}]},
		  {"id":"yes","runnable":"hangup","arguments":{"cause":"USER_BUSY"}},
		  {"id":"no","runnable":"hangup","arguments":{"cause":"NO_ANSWER"}}]}`
	}
	h := newFlowHarness(t)
	h.call(mustCompile(t, flowDef("2")))
	h.awaitAPI(hangupCommand("USER_BUSY"))
	assertResults(t, h, "set:@success sw:2 yes:@hangup")

	h2 := newFlowHarness(t)
	h2.call(mustCompile(t, flowDef("9")))
	h2.awaitAPI(hangupCommand("NO_ANSWER"))
	assertResults(t, h2, "set:@success sw:@success no:@hangup")
}

func TestDeclaredVariableTypeIsCheckedAtRuntime(t *testing.T) {
	const badFlow = `{"id":"t","name":"t","version":1,"start":"set",
	 "variables":[{"name":"amount","type":"number","default":1}],
	 "nodes":[
	  {"id":"set","runnable":"assignment","arguments":{"variable":"amount","value":"abc"},
	   "transitions":[{"result":"@success","next":"yes"},{"result":"@error","next":"no"}]},
	  {"id":"yes","runnable":"hangup","arguments":{"cause":"USER_BUSY"}},
	  {"id":"no","runnable":"hangup","arguments":{"cause":"NO_ANSWER"}}]}`
	h := newFlowHarness(t)
	h.call(mustCompile(t, badFlow))
	h.awaitAPI(hangupCommand("NO_ANSWER"))
	assertResults(t, h, "set:@error no:@hangup")

	const goodFlow = `{"id":"t2","name":"t2","version":1,"start":"set",
	 "variables":[{"name":"amount","type":"number","default":1}],
	 "nodes":[
	  {"id":"set","runnable":"assignment","arguments":{"variable":"amount","value":"42"},
	   "transitions":[{"result":"@success","next":"yes"},{"result":"@error","next":"no"}]},
	  {"id":"yes","runnable":"hangup","arguments":{"cause":"USER_BUSY"}},
	  {"id":"no","runnable":"hangup","arguments":{"cause":"NO_ANSWER"}}]}`
	h2 := newFlowHarness(t)
	h2.call(mustCompile(t, goodFlow))
	h2.awaitAPI(hangupCommand("USER_BUSY"))
	assertResults(t, h2, "set:@success yes:@hangup")
}

func TestSubflowIsolatesScopeAndMapsOutputs(t *testing.T) {
	child := mustCompile(t, `{
	 "id":"child","name":"child","version":1,"start":"copy",
	 "variables":[{"name":"name","type":"string","default":""}],
	 "nodes":[
	  {"id":"copy","runnable":"assignment","arguments":{"variable":"name","value":"${call.caller_number}"},
	   "transitions":[{"result":"@success","next":"ret"},{"result":"@error","next":"ret"}]},
	  {"id":"ret","runnable":"return"}]}`)
	parent := mustCompile(t, `{
	 "id":"parent","name":"parent","version":1,"start":"sub",
	 "variables":[{"name":"greeting","type":"string","default":""}],
	 "nodes":[
	  {"id":"sub","runnable":"subflow","arguments":{
	    "flow_id":"child","version":1,
	    "inputs":{"unused":"${call.domain}"},
	    "outputs":{"greeting":"name"}},
	   "transitions":[{"result":"@success","next":"play"},{"result":"@error","next":"bad"}]},
	  {"id":"play","runnable":"playback","arguments":{"sound":"spec/${greeting}.wav"},
	   "transitions":[{"result":"@success","next":"bye"},{"result":"@timeout","next":"bye"},{"result":"@error","next":"bye"}]},
	  {"id":"bad","runnable":"hangup","arguments":{"cause":"NO_ANSWER"}},
	  {"id":"bye","runnable":"hangup"}]}`)
	h := newFlowHarness(t)
	h.install(child)
	h.call(parent)
	h.awaitApp("playback spec/15626585645.wav")
	h.playbackDone()
	assertResults(t, h, "copy:@success ret:@success sub:@success play:@success bye:@hangup")
	var run *FlowRun
	waitFor(t, 3*time.Second, func() bool {
		runs, err := h.flow.runStore.ListRuns(context.Background(), FlowRunFilter{CallID: testCallID})
		if err != nil || len(runs) != 1 || runs[0].Status != RunCompleted {
			return false
		}
		run = &runs[0]
		return true
	})
	if run.FlowID != "parent" {
		t.Fatalf("run = %+v", run)
	}
}

func TestRecursiveSubflowSharesStepBudget(t *testing.T) {
	h := newFlowHarness(t)
	flow := mustCompile(t, `{"id":"loop","name":"loop","version":1,"start":"sub",
	 "nodes":[
	  {"id":"sub","runnable":"subflow","arguments":{"flow_id":"loop","version":1},
	   "transitions":[{"result":"@success","next":"bye"},{"result":"@error","next":"sub"}]},
	  {"id":"bye","runnable":"hangup"}]}`)
	h.call(flow)
	h.awaitAPI(hangupCommand("NORMAL_CLEARING"))
	var run FlowRun
	waitFor(t, 3*time.Second, func() bool {
		runs, err := h.flow.runStore.ListRuns(context.Background(), FlowRunFilter{CallID: testCallID})
		if err != nil || len(runs) != 1 || runs[0].Status != RunMaxSteps {
			return false
		}
		run = runs[0]
		return true
	})
	_ = run
	steps := h.flowSteps()
	if len(steps) > maxFlowSteps+maxSubflowDepth+4 {
		t.Fatalf("steps = %d", len(steps))
	}
}

func TestSubflowFallbackDoesNotResetStepBudget(t *testing.T) {
	child := mustCompile(t, `{
	 "id":"child","name":"child","version":1,"start":"loop","fallback":"ret",
	 "nodes":[
	  {"id":"loop","runnable":"assignment","arguments":{"variable":"x","value":"1"},
	   "transitions":[{"result":"@success","next":"loop"}]},
	  {"id":"ret","runnable":"return"}]}`)
	parent := mustCompile(t, `{
	 "id":"parent","name":"parent","version":1,"start":"sub",
	 "nodes":[
	  {"id":"sub","runnable":"subflow","arguments":{"flow_id":"child","version":1},
	   "transitions":[{"result":"@success","next":"sub"},{"result":"@error","next":"sub"}]}]}`)
	h := newFlowHarness(t)
	h.install(child)
	h.call(parent)
	h.awaitAPI(hangupCommand("NORMAL_CLEARING"))
	var run FlowRun
	waitFor(t, 5*time.Second, func() bool {
		runs, err := h.flow.runStore.ListRuns(context.Background(), FlowRunFilter{CallID: testCallID})
		if err != nil || len(runs) != 1 || runs[0].Status != RunMaxSteps {
			return false
		}
		run = runs[0]
		return true
	})
	_ = run
	steps := h.flowSteps()
	if limit := 2*maxFlowSteps + maxSubflowDepth + 8; len(steps) > limit {
		t.Fatalf("steps = %d, want at most %d", len(steps), limit)
	}
}

func TestSubflowOutputsAreAtomicOnError(t *testing.T) {
	child := mustCompile(t, `{
	 "id":"child","name":"child","version":1,"start":"ret",
	 "variables":[{"name":"good","default":"ok"}],
	 "nodes":[{"id":"ret","runnable":"return"}]}`)
	parent := mustCompile(t, `{
	 "id":"parent","name":"parent","version":1,"start":"sub",
	 "variables":[{"name":"outA","default":"old"},{"name":"outB","default":"old"}],
	 "nodes":[
	  {"id":"sub","runnable":"subflow","arguments":{
	    "flow_id":"child","version":1,
	    "outputs":{"outA":"good","outB":"missing"}},
	   "transitions":[{"result":"@success","next":"bad"},{"result":"@error","next":"check"}]},
	  {"id":"check","runnable":"expression","arguments":{"expression":"outA == \"old\" and outB == \"old\""},
	   "transitions":[{"result":"@true","next":"bye"},{"result":"@false","next":"bad"},{"result":"@error","next":"bad"}]},
	  {"id":"bad","runnable":"hangup","arguments":{"cause":"USER_BUSY"}},
	  {"id":"bye","runnable":"hangup","arguments":{"cause":"NO_ANSWER"}}]}`)
	h := newFlowHarness(t)
	h.install(child)
	h.call(parent)
	h.awaitAPI(hangupCommand("NO_ANSWER"))
	assertResults(t, h, "ret:@success sub:@error check:@true bye:@hangup")
}

func TestWaitBridgeEndEndsImmediatelyWhenNoBridgeRemains(t *testing.T) {
	h := newFlowHarness(t)
	h.reply("uuid_getvar leg-1 bridge_uuid", "_undef_")
	h.call(mustCompile(t, `{
	 "id":"t","name":"t","version":1,"start":"wait",
	 "nodes":[
	  {"id":"wait","runnable":"wait_bridge_end","arguments":{"timeout_seconds":3600},
	   "transitions":[{"result":"@ended","next":"survey"},{"result":"@timeout","next":"bad"}]},
	  {"id":"survey","runnable":"playback","arguments":{"sound":"spec/survey.wav"},
	   "transitions":[{"result":"@success","next":"bye"},{"result":"@timeout","next":"bye"},{"result":"@error","next":"bye"}]},
	  {"id":"bad","runnable":"hangup","arguments":{"cause":"NO_ANSWER"}},
	  {"id":"bye","runnable":"hangup"}]}`))
	h.awaitApp("playback spec/survey.wav")
	h.playbackDone()
	assertResults(t, h, "wait:@ended survey:@success bye:@hangup")
}

func TestWaitBridgeEndArmsParkAfterBridgeForExistingBridge(t *testing.T) {
	h := newFlowHarness(t)
	h.call(mustCompile(t, `{
	 "id":"t","name":"t","version":1,"start":"wait",
	 "nodes":[
	  {"id":"wait","runnable":"wait_bridge_end","arguments":{"timeout_seconds":3600},
	   "transitions":[{"result":"@ended","next":"survey"},{"result":"@timeout","next":"failed"}]},
	  {"id":"survey","runnable":"playback","arguments":{"sound":"spec/survey.wav"},
	   "transitions":[{"result":"@success","next":"bye"},{"result":"@timeout","next":"bye"},{"result":"@error","next":"bye"}]},
	  {"id":"failed","runnable":"hangup","arguments":{"cause":"NO_ANSWER"}},
	  {"id":"bye","runnable":"hangup"}]}`))
	h.tWait(func() bool {
		runs, err := h.flow.runStore.ListRuns(context.Background(), FlowRunFilter{CallID: testCallID})
		if err != nil {
			return false
		}
		for _, run := range runs {
			if run.Status == RunRunning && run.CurrentNode == "wait" {
				return true
			}
		}
		return false
	})
	h.awaitAPI("uuid_setvar " + testLeg + " " + parkAfterBridgeVariable + " true")
	unbridge := h.event("CHANNEL_UNBRIDGE")
	unbridge.Set("Bridge-A-Unique-ID", testLeg)
	unbridge.Set("Bridge-B-Unique-ID", "agent-leg")
	h.calls.HandleEvent(unbridge)
	// The bridge really ended: nothing re-bridged the caller.
	h.reply("uuid_getvar "+testLeg+" bridge_uuid", "_undef_")
	h.awaitApp("playback spec/survey.wav")
	h.playbackDone()
	assertResults(t, h, "wait:@ended survey:@success bye:@hangup")
	if !slices.Contains(h.apiCommands(), "uuid_setvar "+testLeg+" "+parkAfterBridgeVariable) {
		t.Fatal("wait_bridge_end did not clear park_after_bridge")
	}
}

func TestWaitBridgeEndSeesUnbridgeDuringQueueWait(t *testing.T) {
	const flowDef = `{
	 "id":"t","name":"t","version":1,"start":"q",
	 "nodes":[
	  {"id":"q","runnable":"queue","arguments":{"queue_name":"support"},
	   "transitions":[
	    {"result":"@success","next":"wait"},
	    {"result":"@timeout","next":"bye"},{"result":"@overflow","next":"bye"},{"result":"@error","next":"bye"}]},
	  {"id":"wait","runnable":"wait_bridge_end",
	   "transitions":[{"result":"@ended","next":"survey"},{"result":"@timeout","next":"bye"}]},
	  {"id":"survey","runnable":"playback","arguments":{"sound":"spec/survey.wav"},
	   "transitions":[{"result":"@success","next":"bye"},{"result":"@timeout","next":"bye"},{"result":"@error","next":"bye"}]},
	  {"id":"bye","runnable":"hangup"}]}`
	h := newFlowHarness(t)
	h.call(mustCompile(t, flowDef))
	h.queue.awaitEnqueued(t)
	h.queue.finish(nil)
	unbridge := h.event("CHANNEL_UNBRIDGE")
	unbridge.Set("Bridge-A-Unique-ID", testLeg)
	unbridge.Set("Bridge-B-Unique-ID", "agent-leg")
	h.calls.HandleEvent(unbridge)
	// The bridge really ended: nothing re-bridged the caller.
	h.reply("uuid_getvar "+testLeg+" bridge_uuid", "_undef_")
	h.awaitApp("playback spec/survey.wav")
	h.playbackDone()
	assertResults(t, h, "q:@success wait:@ended survey:@success bye:@hangup")
}

func TestReturnInRootFlowDoesNotLeaveCallerParked(t *testing.T) {
	h := newFlowHarness(t)
	h.call(mustCompile(t, `{"id":"t","name":"t","version":1,"start":"ret",
	 "nodes":[{"id":"ret","runnable":"return"}]}`))
	h.awaitAPI(hangupCommand("NORMAL_CLEARING"))
	assertResults(t, h, "ret:@success")
	waitFor(t, 3*time.Second, func() bool {
		runs, err := h.flow.runStore.ListRuns(context.Background(), FlowRunFilter{CallID: testCallID})
		return err == nil && len(runs) == 1 && runs[0].Status == RunNoRoute
	})
}

func TestQueueCallerCloseIsCanceledByCallerHangup(t *testing.T) {
	h := newFlowHarness(t)
	h.call(mustCompile(t, `{
	 "id":"t","name":"t","version":1,"start":"q",
	 "nodes":[
	  {"id":"q","runnable":"queue","arguments":{"queue_name":"support"},
	   "transitions":[{"result":"@timeout","next":"bad"},{"result":"@overflow","next":"bad"},{"result":"@error","next":"bad"}]},
	  {"id":"bad","runnable":"hangup"}]}`))
	h.queue.awaitEnqueued(t)
	h.flow.CallClosed(testKey())
	waitFor(t, 3*time.Second, func() bool {
		return h.queue.canceled() && h.queue.cancelReason() == acd.CancelCallerHangup
	})
	h.awaitIdle()
}

func TestQueueDTMFExitsWaitAndRoutesDigit(t *testing.T) {
	const flowDef = `{
	 "id":"t","name":"t","version":1,"start":"q",
	 "nodes":[
	  {"id":"q","runnable":"queue","arguments":{"queue_name":"support","dtmf":true},
	   "transitions":[
	    {"result":"@digit","next":"sw"},
	    {"result":"@timeout","next":"bye"},{"result":"@overflow","next":"bye"},{"result":"@error","next":"bye"}]},
	  {"id":"sw","runnable":"switch","arguments":{"variable":"dtmf_digit","cases":["1","2"]},
	   "transitions":[{"result":"1","next":"yes"},{"result":"2","next":"yes"},{"result":"@success","next":"bye"}]},
	  {"id":"yes","runnable":"hangup","arguments":{"cause":"USER_BUSY"}},
	  {"id":"bye","runnable":"hangup","arguments":{"cause":"NO_ANSWER"}}]}`
	h := newFlowHarness(t)
	h.call(mustCompile(t, flowDef))
	h.queue.awaitEnqueued(t)
	dtmf := h.event("DTMF")
	dtmf.Set("DTMF-Digit", "1")
	h.calls.HandleEvent(dtmf)
	h.awaitAPI(hangupCommand("USER_BUSY"))
	assertResults(t, h, "q:@digit sw:1 yes:@hangup")
	if !h.queue.canceled() || h.queue.cancelReason() != acd.CancelByFlow {
		t.Fatalf("queue wait was not canceled by flow: canceled=%v reason=%v",
			h.queue.canceled(), h.queue.cancelReason())
	}
}

func TestFlowExportsReachQueueAndTransferLegs(t *testing.T) {
	const queueExportFlow = `{
	 "id":"t","name":"t","version":1,"start":"set",
	 "exports":[{"variable":"account","name":"cc_var_account"}],
	 "nodes":[
	  {"id":"set","runnable":"assignment","arguments":{"variable":"account","value":"42"},
	   "transitions":[{"result":"@success","next":"q"},{"result":"@error","next":"bye"}]},
	  {"id":"q","runnable":"queue","arguments":{"queue_name":"support"},
	   "transitions":[{"result":"@timeout","next":"bye"},{"result":"@overflow","next":"bye"},{"result":"@error","next":"bye"}]},
	  {"id":"bye","runnable":"hangup"}]}`
	h := newFlowHarness(t)
	h.call(mustCompile(t, queueExportFlow))
	h.queue.awaitEnqueued(t)
	if got := h.queue.sentRequest().Vars["cc_var_account"]; got != "42" {
		t.Fatalf("queue export vars = %+v", h.queue.sentRequest().Vars)
	}
	h.queue.finish(nil)
	assertResults(t, h, "set:@success q:@success")

	const transferExportFlow = `{
	 "id":"t","name":"t","version":1,"start":"set",
	 "exports":[{"variable":"account","name":"cc_var_account"}],
	 "nodes":[
	  {"id":"set","runnable":"assignment","arguments":{"variable":"account","value":"42"},
	   "transitions":[{"result":"@success","next":"x"},{"result":"@error","next":"bye"}]},
	  {"id":"x","runnable":"transfer","arguments":{"target":"1002","transfer_mode":"device"},
	   "transitions":[{"result":"@no_answer","next":"bye"},{"result":"@busy","next":"bye"},{"result":"@error","next":"bye"}]},
	  {"id":"bye","runnable":"hangup"}]}`
	h2 := newFlowHarness(t)
	h2.call(mustCompile(t, transferExportFlow))
	h2.connect.awaitEnqueued(t)
	if got := h2.connect.sentRequest().Vars["cc_var_account"]; got != "42" {
		t.Fatalf("transfer export vars = %+v", h2.connect.sentRequest().Vars)
	}
	h2.connect.finish(nil)
	assertResults(t, h2, "set:@success x:@success")
}

func TestSubflowRunFramesTrackCurrentNode(t *testing.T) {
	child := mustCompile(t, `{
	 "id":"child","name":"child","version":1,"start":"ask",
	 "variables":[{"name":"name","default":""}],
	 "nodes":[
	  {"id":"ask","runnable":"input","arguments":{"sound":"spec/a.wav","store_variable":"name","min":1,"max":1},
	   "transitions":[{"result":"@success","next":"ret"},{"result":"@timeout","next":"ret"},
	    {"result":"@invalid","next":"ret"},{"result":"@error","next":"ret"}]},
	  {"id":"ret","runnable":"return"}]}`)
	parent := mustCompile(t, `{
	 "id":"parent","name":"parent","version":1,"start":"sub",
	 "variables":[{"name":"name","default":""}],
	 "nodes":[
	  {"id":"sub","runnable":"subflow","arguments":{
	    "flow_id":"child","version":1,"outputs":{"name":"name"}},
	   "transitions":[{"result":"@success","next":"bye"},{"result":"@error","next":"bye"}]},
	  {"id":"bye","runnable":"hangup"}]}`)
	h := newFlowHarness(t)
	h.install(child)
	h.call(parent)
	h.awaitApp(`play_and_get_digits 1 1 1 5000 # spec/a.wav silence_stream://250 name ^[0-9*#]+$ 5000`)
	waitFor(t, 3*time.Second, func() bool {
		runs, err := h.flow.runStore.ListRuns(context.Background(), FlowRunFilter{CallID: testCallID})
		if err != nil || len(runs) != 1 {
			return false
		}
		run := runs[0]
		return run.CurrentNode == "sub" && run.Status == RunRunning
	})
	h.inputDone("success", "1")
	assertResults(t, h, "ask:input ret:@success sub:@success bye:@hangup")
	waitFor(t, 3*time.Second, func() bool {
		runs, err := h.flow.runStore.ListRuns(context.Background(), FlowRunFilter{CallID: testCallID})
		return err == nil && len(runs) == 1 && runs[0].Status == RunCompleted
	})
}

func TestSubflowWaitKeepsRootCurrentNode(t *testing.T) {
	child := mustCompile(t, `{
	 "id":"child","name":"child","version":1,"start":"q",
	 "nodes":[
	  {"id":"q","runnable":"queue","arguments":{"queue_name":"support"},
	   "transitions":[{"result":"@success","next":"ret"},{"result":"@timeout","next":"ret"},
	    {"result":"@overflow","next":"ret"},{"result":"@error","next":"ret"}]},
	  {"id":"ret","runnable":"return"}]}`)
	parent := mustCompile(t, `{
	 "id":"parent","name":"parent","version":1,"start":"sub",
	 "nodes":[
	  {"id":"sub","runnable":"subflow","arguments":{"flow_id":"child","version":1},
	   "transitions":[{"result":"@success","next":"bye"},{"result":"@error","next":"bye"}]},
	  {"id":"bye","runnable":"hangup"}]}`)
	h := newFlowHarness(t)
	h.install(child)
	h.call(parent)
	h.queue.awaitEnqueued(t)
	waitFor(t, 3*time.Second, func() bool {
		runs, err := h.flow.runStore.ListRuns(context.Background(), FlowRunFilter{CallID: testCallID})
		if err != nil || len(runs) != 1 {
			return false
		}
		run := runs[0]
		return run.Status == RunRunning && run.CurrentNode == "sub"
	})
	h.queue.finish(nil)
	h.awaitAPI(hangupCommand("NORMAL_CLEARING"))
}

func TestWaitBridgeEndHangupSkipsDisarm(t *testing.T) {
	h := newFlowHarness(t)
	h.reply("uuid_getvar leg-1 bridge_uuid", "agent-leg")
	h.call(mustCompile(t, `{
	 "id":"t","name":"t","version":1,"start":"wait",
	 "nodes":[
	  {"id":"wait","runnable":"wait_bridge_end","arguments":{"timeout_seconds":3600},
	   "transitions":[{"result":"@ended","next":"bye"},{"result":"@timeout","next":"bye"}]},
	  {"id":"bye","runnable":"hangup"}]}`))
	h.tWait(func() bool {
		runs, err := h.flow.runStore.ListRuns(context.Background(), FlowRunFilter{CallID: testCallID})
		if err != nil || len(runs) != 1 {
			return false
		}
		return runs[0].Status == RunRunning && runs[0].CurrentNode == "wait"
	})
	h.hangUp("NORMAL_CLEARING")
	waitFor(t, 3*time.Second, func() bool {
		runs, err := h.flow.runStore.ListRuns(context.Background(), FlowRunFilter{CallID: testCallID})
		return err == nil && len(runs) == 1 && runs[0].Status == RunCompleted
	})
	if slices.Contains(h.apiCommands(), "uuid_setvar "+testLeg+" "+parkAfterBridgeVariable) {
		t.Fatal("a hung-up wait leg was asked to clear park_after_bridge")
	}
}

func TestSpeakNodeUsesTTSAndExpandsText(t *testing.T) {
	h := newFlowHarness(t)
	h.call(mustCompile(t, `{
	 "id":"t","name":"t","version":1,"start":"set",
	 "nodes":[
	  {"id":"set","runnable":"assignment","arguments":{"variable":"name","value":"张三"},
	   "transitions":[{"result":"@success","next":"say"},{"result":"@error","next":"bye"}]},
	  {"id":"say","runnable":"speak","arguments":{"engine":"tts_commandline","voice":"zh","text":"您好 ${name}"},
	   "transitions":[{"result":"@success","next":"bye"},{"result":"@timeout","next":"bye"},{"result":"@error","next":"bye"}]},
	  {"id":"bye","runnable":"hangup"}]}`))
	h.awaitApp("speak tts_commandline|zh|您好 张三")
	h.speakDone()
	assertResults(t, h, "set:@success say:@success bye:@hangup")

	h2 := newFlowHarness(t)
	h2.call(mustCompile(t, `{
	 "id":"t2","name":"t2","version":1,"start":"say",
	 "nodes":[
	  {"id":"say","runnable":"speak","arguments":{"text":"hello"},
	   "transitions":[{"result":"@success","next":"bye"},{"result":"@timeout","next":"bye"},{"result":"@error","next":"bye"}]},
	  {"id":"bye","runnable":"hangup"}]}`))
	h2.awaitApp("speak tts_commandline|zh|hello")
	h2.speakFailed("TTS ERROR")
	assertResults(t, h2, "say:@error bye:@hangup")
}

func TestSpeakRejectsInvalidExpandedText(t *testing.T) {
	h := newFlowHarness(t)
	h.call(mustCompile(t, `{
	 "id":"t","name":"t","version":1,"start":"say",
	 "nodes":[
	  {"id":"say","runnable":"speak","arguments":{"text":"${call.caller_name}"},
	   "transitions":[{"result":"@success","next":"bye"},{"result":"@timeout","next":"bye"},{"result":"@error","next":"bye"}]},
	  {"id":"bye","runnable":"hangup"}]}`))
	// testCallerName isn't set by the harness; use destination as empty? The
	// caller name is empty, so an empty speech is rejected before FreeSWITCH.
	h.awaitAPI(hangupCommand("NORMAL_CLEARING"))
	assertResults(t, h, "say:@error bye:@hangup")
}
