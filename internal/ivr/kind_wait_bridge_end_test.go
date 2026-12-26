package ivr

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/esl"
)

// waitFlow routes every outcome of wait_bridge_end, including the optional
// @released that hands the caller back to the flow.
const waitFlow = `{
 "id":"t","name":"t","version":1,"start":"wait",
 "nodes":[
  {"id":"wait","runnable":"wait_bridge_end","arguments":{"timeout_seconds":3600},
   "transitions":[{"result":"@ended","next":"survey"},{"result":"@released","next":"again"},{"result":"@timeout","next":"bye"}]},
  {"id":"again","runnable":"playback","arguments":{"sound":"spec/again.wav"},
   "transitions":[{"result":"@success","next":"bye"},{"result":"@timeout","next":"bye"},{"result":"@error","next":"bye"}]},
  {"id":"survey","runnable":"playback","arguments":{"sound":"spec/survey.wav"},
   "transitions":[{"result":"@success","next":"bye"},{"result":"@timeout","next":"bye"},{"result":"@error","next":"bye"}]},
  {"id":"bye","runnable":"hangup"}]}`

func unbridgeEvent(h *flowHarness, peer string) *esl.Event {
	event := h.event("CHANNEL_UNBRIDGE")
	event.Set("Bridge-A-Unique-ID", testLeg)
	event.Set("Bridge-B-Unique-ID", peer)
	return event
}

// awaitUnbridgeProcessed waits until the node has looked at the unbridge and
// started its settle window, then makes sure that window has passed.
func awaitUnbridgeProcessed(h *flowHarness) {
	h.tWait(func() bool {
		return slices.Contains(h.apiCommands(), "uuid_getvar "+testLeg+" "+consultHoldVariable)
	})
}

func assertStillWaiting(h *flowHarness) {
	h.t.Helper()
	time.Sleep(2 * bridgeSettleWindow)
	if apps := h.executedApps(); len(apps) != 0 {
		h.t.Fatalf("the flow left wait_bridge_end early and ran %q", apps)
	}
}

func TestWaitBridgeEndKeepsWaitingWhileCallerIsOnConsultHold(t *testing.T) {
	h := newFlowHarness(t)
	h.call(mustCompile(t, waitFlow))
	h.reply("uuid_getvar "+testLeg+" "+consultHoldVariable, "true")
	h.awaitAPI("uuid_getvar " + testLeg + " bridge_uuid")

	// The agent bridged to the consult party; the caller is only on hold.
	h.calls.HandleEvent(unbridgeEvent(h, "agent-leg"))
	awaitUnbridgeProcessed(h)
	assertStillWaiting(h)

	// The consult ended in a new bridge. When that bridge really ends the flow
	// continues.
	h.reply("uuid_getvar "+testLeg+" "+consultHoldVariable, "_undef_")
	h.calls.HandleEvent(unbridgeEvent(h, "consult-leg"))
	h.reply("uuid_getvar "+testLeg+" bridge_uuid", "_undef_")
	h.awaitApp("playback spec/survey.wav")
	h.playbackDone()
	assertResults(t, h, "wait:@ended survey:@success bye:@hangup")
}

func TestWaitBridgeEndFollowsTheBridgeThatReplacesTheOldOne(t *testing.T) {
	h := newFlowHarness(t)
	h.call(mustCompile(t, waitFlow))
	h.awaitAPI("uuid_getvar " + testLeg + " bridge_uuid")

	// A blind transfer unbridges the caller and bridges it to the new party
	// right away.
	h.calls.HandleEvent(unbridgeEvent(h, "agent-leg"))
	awaitUnbridgeProcessed(h)
	bridge := h.event("CHANNEL_BRIDGE")
	bridge.Set("Bridge-A-Unique-ID", testLeg)
	bridge.Set("Bridge-B-Unique-ID", "transfer-leg")
	h.calls.HandleEvent(bridge)
	assertStillWaiting(h)

	h.calls.HandleEvent(unbridgeEvent(h, "transfer-leg"))
	h.reply("uuid_getvar "+testLeg+" bridge_uuid", "_undef_")
	h.awaitApp("playback spec/survey.wav")
	h.playbackDone()
	assertResults(t, h, "wait:@ended survey:@success bye:@hangup")
}

func TestWaitBridgeEndRoutesACallerReleasedByTheAgent(t *testing.T) {
	h := newFlowHarness(t)
	h.call(mustCompile(t, waitFlow))
	h.tWait(func() bool {
		return slices.Contains(h.apiCommands(), "uuid_setvar "+testLeg+" "+releaseSupportedVariable+" true")
	})

	h.reply("uuid_getvar "+testLeg+" "+releaseRequestedVariable, "true")
	h.calls.HandleEvent(unbridgeEvent(h, "agent-leg"))
	h.awaitApp("playback spec/again.wav")
	h.playbackDone()
	assertResults(t, h, "wait:@released again:@success bye:@hangup")

	apis := h.apiCommands()
	// The request is consumed with the node, and so is the support marker.
	if !slices.Contains(apis, "uuid_setvar "+testLeg+" "+releaseRequestedVariable) {
		t.Fatalf("release request was not cleared: %q", apis)
	}
	if !slices.Contains(apis, "uuid_setvar "+testLeg+" "+releaseSupportedVariable) {
		t.Fatalf("release support marker was not cleared: %q", apis)
	}
}

func TestWaitBridgeEndWithoutReleasedEdgeIgnoresReleaseRequests(t *testing.T) {
	// Flows written before @released keep compiling and never advertise it.
	flow := mustCompile(t, `{
	 "id":"t","name":"t","version":1,"start":"wait",
	 "nodes":[
	  {"id":"wait","runnable":"wait_bridge_end","arguments":{"timeout_seconds":3600},
	   "transitions":[{"result":"@ended","next":"survey"},{"result":"@timeout","next":"bye"}]},
	  {"id":"survey","runnable":"playback","arguments":{"sound":"spec/survey.wav"},
	   "transitions":[{"result":"@success","next":"bye"},{"result":"@timeout","next":"bye"},{"result":"@error","next":"bye"}]},
	  {"id":"bye","runnable":"hangup"}]}`)
	h := newFlowHarness(t)
	h.call(flow)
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
	if apis := h.apiCommands(); slices.Contains(apis, "uuid_setvar "+testLeg+" "+releaseSupportedVariable+" true") {
		t.Fatalf("a flow without @released advertised release support: %q", apis)
	}

	// A stale request on the leg is not read and ends the bridge as before.
	h.reply("uuid_getvar "+testLeg+" "+releaseRequestedVariable, "true")
	h.calls.HandleEvent(unbridgeEvent(h, "agent-leg"))
	h.reply("uuid_getvar "+testLeg+" bridge_uuid", "_undef_")
	h.awaitApp("playback spec/survey.wav")
	h.playbackDone()
	assertResults(t, h, "wait:@ended survey:@success bye:@hangup")
	if apis := h.apiCommands(); slices.Contains(apis, "uuid_getvar "+testLeg+" "+releaseRequestedVariable) {
		t.Fatalf("release request must not be read without the edge: %q", apis)
	}
}

func TestWaitBridgeEndEndsAfterConsultHoldClearsWithoutBridge(t *testing.T) {
	h := newFlowHarness(t)
	h.call(mustCompile(t, waitFlow))
	h.reply("uuid_getvar "+testLeg+" "+consultHoldVariable, "true")
	h.awaitAPI("uuid_getvar " + testLeg + " bridge_uuid")

	// The consult itself unbridged the caller and marked it held.
	h.calls.HandleEvent(unbridgeEvent(h, "agent-leg"))
	awaitUnbridgeProcessed(h)
	assertStillWaiting(h)

	// The consult abort path clears the hold without ever re-bridging the
	// caller. No second CHANNEL_UNBRIDGE will arrive; the poll must notice.
	h.reply("uuid_getvar "+testLeg+" "+consultHoldVariable, "_undef_")
	h.reply("uuid_getvar "+testLeg+" bridge_uuid", "_undef_")
	h.awaitApp("playback spec/survey.wav")
	h.playbackDone()
	assertResults(t, h, "wait:@ended survey:@success bye:@hangup")
}

func TestWaitBridgeEndEndsWhenStaleBridgePeerIsAlreadyGone(t *testing.T) {
	h := newFlowHarness(t)
	h.reply("uuid_getvar "+testLeg+" bridge_uuid", "agent-leg")
	h.reply("uuid_exists agent-leg", "true")
	h.call(mustCompile(t, waitFlow))
	h.awaitAPI("uuid_getvar " + testLeg + " bridge_uuid")

	// The agent leg hung up: FreeSWITCH leaves bridge_uuid pointing at the
	// dead peer, so the settle check must verify the peer still exists.
	h.reply("uuid_exists agent-leg", "false")
	h.calls.HandleEvent(unbridgeEvent(h, "agent-leg"))
	h.awaitApp("playback spec/survey.wav")
	h.playbackDone()
	assertResults(t, h, "wait:@ended survey:@success bye:@hangup")
}
