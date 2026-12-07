package telephony

import (
	"context"
	"testing"
	"time"
)

func TestNormalizeEndReason(t *testing.T) {
	cases := map[string]string{
		"":                            "normal",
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

func TestCallHeldEventsUpdateLeg(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	call := newCall(ctx, CallKey{Node: "fs1", ID: "call-held"}, time.Now(), testLogger(), nil, nil, time.Second, 0)
	call.start()

	if err := call.Send(eventOnNode("CHANNEL_CREATE", "leg-a", "call-held", "fs1")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, time.Second, func() bool {
		info := call.Snapshot()
		return len(info.LegDetails) == 1 && !info.LegDetails[0].Held
	})

	if err := call.Send(eventOnNode("CHANNEL_HOLD", "leg-a", "call-held", "fs1")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, time.Second, func() bool {
		return call.Snapshot().LegDetails[0].Held
	})

	if err := call.Send(eventOnNode("CHANNEL_UNHOLD", "leg-a", "call-held", "fs1")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, time.Second, func() bool {
		return !call.Snapshot().LegDetails[0].Held
	})
}
