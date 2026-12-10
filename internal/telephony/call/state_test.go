package call

import (
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/esl"
)

func TestNormalizeEndReason(t *testing.T) {
	cases := map[string]string{
		"":                            "",
		"NORMAL_CLEARING":             "normal",
		"USER_BUSY":                   "busy",
		"CALL_REJECTED":               "busy",
		"NO_ANSWER":                   "no_answer",
		"ORIGINATOR_CANCEL":           "canceled",
		"ALLOTTED_TIMEOUT":            "timeout",
		"NETWORK_OUT_OF_ORDER":        "failed",
		"RECOVERY_ON_TIMER_EXPIRE":    "timeout",
		"NORMAL_TEMPORARY_FAILURE":    "failed",
		"SOMETHING_ELSE_NOT_EXPECTED": "failed",
	}
	for cause, want := range cases {
		if got := normalizeEndReason(cause); got != want {
			t.Errorf("normalizeEndReason(%q) = %q, want %q", cause, got, want)
		}
	}
}

func TestCallGraceCloseForcesRemainingLegsEnded(t *testing.T) {
	ctx := t.Context()
	closed := make(chan CallInfo, 1)
	call := newCall(ctx, CallKey{Node: "fs1", ID: "call-grace"}, testDomain, time.Now(), testLogger(), func(_ *Call, info CallInfo) {
		closed <- info
	}, nil, 20*time.Millisecond, 0)
	call.start()

	for _, event := range []*esl.Event{
		eventOnNode("CHANNEL_CREATE", "leg-a", "call-grace", "fs1"),
		eventOnNode("CHANNEL_CREATE", "leg-b", "call-grace", "fs1"),
		eventOnNode("CHANNEL_HANGUP_COMPLETE", "leg-a", "call-grace", "fs1"),
	} {
		if err := call.Send(event); err != nil {
			t.Fatal(err)
		}
	}

	var info CallInfo
	select {
	case info = <-closed:
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for grace close")
	}
	if info.State != StateEnded.String() || info.ActiveLegs != 0 {
		t.Fatalf("unexpected final state: state=%q active=%d", info.State, info.ActiveLegs)
	}
	if info.EndReason != "timeout" {
		t.Fatalf("unexpected end reason %q", info.EndReason)
	}
	for _, leg := range info.LegDetails {
		if leg.State != string(LegEnded) {
			t.Fatalf("leg %s state %q, want ended", leg.ID, leg.State)
		}
		if leg.ID == "leg-b" {
			if !leg.ForceClose || leg.HangupCause != "FORCED_CLOSE" || leg.DestroyedAt == nil {
				t.Fatalf("leg-b was not force-closed: %+v", leg)
			}
		}
	}
}

func TestCallEndReasonUsesLaterCause(t *testing.T) {
	ctx := t.Context()
	closed := make(chan CallInfo, 1)
	call := newCall(ctx, CallKey{Node: "fs1", ID: "call-cause"}, testDomain, time.Now(), testLogger(), func(_ *Call, info CallInfo) {
		closed <- info
	}, nil, time.Second, 0)
	call.start()

	hangup := eventOnNode("CHANNEL_HANGUP_COMPLETE", "leg-a", "call-cause", "fs1")
	if err := call.Send(eventOnNode("CHANNEL_CREATE", "leg-a", "call-cause", "fs1")); err != nil {
		t.Fatal(err)
	}
	if err := call.Send(hangup); err != nil {
		t.Fatal(err)
	}
	destroy := eventOnNode("CHANNEL_DESTROY", "leg-a", "call-cause", "fs1")
	destroy.Set("Hangup-Cause", "USER_BUSY")
	if err := call.Send(destroy); err != nil {
		t.Fatal(err)
	}

	select {
	case info := <-closed:
		if info.EndReason != "busy" {
			t.Fatalf("unexpected end reason %q", info.EndReason)
		}
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for close")
	}
}

func TestCallRecordingEventUpdatesLeg(t *testing.T) {
	ctx := t.Context()
	call := newCall(ctx, CallKey{Node: "fs1", ID: "call-record"}, testDomain, time.Now(), testLogger(), nil, nil, time.Second, 0)
	call.start()

	if err := call.Send(eventOnNode("CHANNEL_CREATE", "leg-a", "call-record", "fs1")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, time.Second, func() bool {
		return len(call.Snapshot().LegDetails) == 1
	})
	if err := call.SetRecording("leg-a", "rec-1"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, time.Second, func() bool {
		return call.Snapshot().LegDetails[0].RecordingID == "rec-1"
	})
}

func TestCallHeldEventsUpdateLeg(t *testing.T) {
	ctx := t.Context()
	call := newCall(ctx, CallKey{Node: "fs1", ID: "call-held"}, testDomain, time.Now(), testLogger(), nil, nil, time.Second, 0)
	call.start()

	if err := call.Send(eventOnNode("CHANNEL_CREATE", "leg-a", "call-held", "fs1")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, time.Second, func() bool {
		info := call.Snapshot()
		return len(info.LegDetails) == 1 && !info.LegDetails[0].Held
	})

	if err := call.SetHeld("leg-a", true); err != nil {
		t.Fatal(err)
	}
	waitFor(t, time.Second, func() bool {
		return call.Snapshot().LegDetails[0].Held
	})

	if err := call.SetHeld("leg-a", false); err != nil {
		t.Fatal(err)
	}
	waitFor(t, time.Second, func() bool {
		return !call.Snapshot().LegDetails[0].Held
	})
}
