package control

import (
	"errors"
	"testing"
	"time"
)

// startConnect begins a connect for a fresh call. It returns the channel
// that receives the outcome and the id FreeSWITCH stamps on the target leg.
func startConnect(t *testing.T, callID string, timeout time.Duration) (*connectHarness, <-chan error, string) {
	t.Helper()
	h := newConnectHarness(t)
	h.createSource(t, callID)
	done := make(chan error, 1)
	result, err := h.connect.Connect(h.ctx, ConnectRequest{
		CallKey:            CallKey{Node: "fs1", ID: callID},
		SourceLegID:        "leg-a",
		TargetDomain:       "ssa.dialme.cn",
		TargetDeviceNumber: "1002",
		Timeout:            timeout,
		OnComplete: func(_ ConnectResult, err error) {
			done <- err
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return h, done, result.ConnectID
}

// addTargetLeg reports the channel FreeSWITCH created for the target.
func addTargetLeg(h *connectHarness, callID, connectID string) {
	e := eventOnNode("CHANNEL_CREATE", "leg-b", callID, "fs1")
	e.Set("variable_cc_call_id", callID)
	e.Set("variable_cc_domain", "ssa.dialme.cn")
	e.Set("variable_cc_device_number", "1002")
	e.Set("variable_cc_leg_role", "callee")
	e.Set("variable_cc_connect_id", connectID)
	h.calls.HandleEvent(e)
}

// hangUpTarget ends the target leg with cause.
func hangUpTarget(h *connectHarness, callID, connectID, cause string) {
	e := eventOnNode("CHANNEL_HANGUP_COMPLETE", "leg-b", callID, "fs1")
	e.Set("variable_cc_call_id", callID)
	e.Set("variable_cc_domain", "ssa.dialme.cn")
	e.Set("variable_cc_device_number", "1002")
	e.Set("variable_cc_leg_role", "callee")
	e.Set("variable_cc_connect_id", connectID)
	e.Set("Hangup-Cause", cause)
	h.calls.HandleEvent(e)
}

// awaitFailure returns the error the connect reported.
func awaitFailure(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("the connect succeeded")
		}
		return err
	case <-time.After(3 * time.Second):
		t.Fatal("the connect never reported an outcome")
		return nil
	}
}

func TestConnectTargetHangupSaysWhy(t *testing.T) {
	cases := []struct {
		name, cause string
		want        error
	}{
		{"busy", "USER_BUSY", ErrConnectTargetBusy},
		{"no answer", "NO_ANSWER", ErrConnectTargetNoAnswer},
		{"declined", "CALL_REJECTED", ErrConnectTargetNoAnswer},
		{"not registered", "USER_NOT_REGISTERED", ErrConnectTargetNoAnswer},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, done, connectID := startConnect(t, "call-target-hangup", 30*time.Second)
			addTargetLeg(h, "call-target-hangup", connectID)
			hangUpTarget(h, "call-target-hangup", connectID, tc.cause)
			err := awaitFailure(t, done)
			if !errors.Is(err, tc.want) {
				t.Fatalf("error = %v, want %v", err, tc.want)
			}
			// The queue treats every failure of a connect as ErrConnectFailed.
			if !errors.Is(err, ErrConnectFailed) {
				t.Fatalf("error = %v, it should also be ErrConnectFailed", err)
			}
		})
	}
}

func TestConnectTimeoutIsTheTimeoutItWasGiven(t *testing.T) {
	h, done, _ := startConnect(t, "call-connect-timeout", 50*time.Millisecond)
	err := awaitFailure(t, done)
	if !errors.Is(err, ErrConnectTimeout) || !errors.Is(err, ErrConnectFailed) {
		t.Fatalf("error = %v, want ErrConnectTimeout and ErrConnectFailed", err)
	}
	// Giving up releases the target for the next caller.
	waitFor(t, time.Second, func() bool {
		return h.pendingCount() == 0 && !h.calls.IsDeviceBusy("ssa.dialme.cn", "1002")
	})
}

func TestConnectCancelReportsItWasCanceled(t *testing.T) {
	h, done, _ := startConnect(t, "call-connect-cancel", 30*time.Second)
	h.connect.CancelCall(CallKey{Node: "fs1", ID: "call-connect-cancel"})
	err := awaitFailure(t, done)
	if !errors.Is(err, ErrConnectCanceled) || !errors.Is(err, ErrConnectFailed) {
		t.Fatalf("error = %v, want ErrConnectCanceled and ErrConnectFailed", err)
	}
}

func TestConnectSourceHangupIsNotBlamedOnTheTarget(t *testing.T) {
	h, done, connectID := startConnect(t, "call-source-hangup", 30*time.Second)
	addTargetLeg(h, "call-source-hangup", connectID)
	hangup := eventOnNode("CHANNEL_HANGUP_COMPLETE", "leg-a", "call-source-hangup", "fs1")
	hangup.Set("variable_cc_call_id", "call-source-hangup")
	hangup.Set("Hangup-Cause", "NORMAL_CLEARING")
	h.calls.HandleEvent(hangup)
	err := awaitFailure(t, done)
	if !errors.Is(err, ErrConnectFailed) {
		t.Fatalf("error = %v, want ErrConnectFailed", err)
	}
	for _, notThis := range []error{ErrConnectTargetBusy, ErrConnectTargetNoAnswer, ErrConnectTimeout} {
		if errors.Is(err, notThis) {
			t.Fatalf("a source hangup was reported as %v", notThis)
		}
	}
	// Nothing is left waiting for an answer.
	waitFor(t, time.Second, func() bool { return h.pendingCount() == 0 })
}
