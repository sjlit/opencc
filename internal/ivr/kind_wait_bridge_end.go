package ivr

import (
	"context"
	"errors"
	"strings"
	"time"
)

// Channel variables through which call control, which bridges legs from
// outside the flow, tells wait_bridge_end what an unbridge of the caller means.
const (
	// consultHoldVariable marks a caller leg that is unbridged only while the
	// agent talks to a consult party: the bridge that follows is still the call.
	consultHoldVariable = "cc_consult_hold"
	// releaseRequestedVariable marks a caller leg whose agent was released so
	// the caller returns to the flow, for example to rejoin a queue.
	releaseRequestedVariable = "cc_release_requested"
	// releaseSupportedVariable tells call control that this node routes
	// @released, so releasing the agent is allowed.
	releaseSupportedVariable = "cc_release_supported"
	// bridgeSettleWindow is how long an unbridged caller is given to be
	// bridged again, which is what a transfer does to it.
	bridgeSettleWindow = 300 * time.Millisecond
	// consultHoldPollInterval bounds how long wait_bridge_end sleeps while a
	// consult has left the caller unbridged. It re-checks the hold marker so a
	// failed/aborted consult (hold cleared without a new bridge) is noticed
	// even though no further CHANNEL_UNBRIDGE event will arrive.
	consultHoldPollInterval = 300 * time.Millisecond
)

// waitBridgeEndArgs configures waiting for an active bridge to finish.
type waitBridgeEndArgs struct {
	ArgsBase
	TimeoutS Seconds `json:"timeout_seconds" v:"min=1;max=86400;default=3600"`
}

// RequiresEdge makes @released optional: flows that do not route it keep
// compiling, and releasing the agent is then refused by call control.
func (a *waitBridgeEndArgs) RequiresEdge(result string) bool {
	return result != ResultReleased
}

func registerWaitBridgeEnd(r *Registry) {
	RegisterKind(r, Def[*waitBridgeEndArgs]{
		Name: "wait_bridge_end",
		Outcomes: []Outcome{
			okOutcome(ResultEnded),
			okOutcome(ResultReleased),
			failOutcome(ResultTimeout),
		},
		Execute: executeWaitBridgeEnd,
	})
}

// executeWaitBridgeEnd suspends the flow until the current bridge ends or the
// caller hangs up. It lets a flow continue after queue/transfer handoff, for
// example to run a satisfaction survey after the agent leg hangs up.
//
// An unbridge is only the end of the conversation when nothing replaces the
// bridge: a transfer re-bridges the caller at once, a consult keeps it on
// hold for a while, and a released agent hands it back to the flow.
func executeWaitBridgeEnd(_ context.Context, run *Run, args *waitBridgeEndArgs) (Step, error) {
	leg := run.LegID()
	deadline := time.Now().Add(args.TimeoutS.Duration())

	releasable := run.HasTransition(ResultReleased)
	if releasable {
		if err := run.Session().SetVar(run, releaseSupportedVariable, "true"); err != nil {
			run.Warn("wait bridge end: mark release supported failed", "error", err)
		}
		defer func() {
			if err := run.Session().ClearVar(run, releaseSupportedVariable); err != nil {
				run.Warn("wait bridge end: clear release supported failed", "error", err)
			}
		}()
	}

	// If the bridge already ended while events were lost or before this node
	// started, do not wait for a CHANNEL_UNBRIDGE that will never come.
	if bridged, err := run.Session().HasBridge(run); err != nil {
		run.Warn("wait bridge end state check failed", "error", err)
	} else if !bridged {
		// The queue/transfer that bridged this leg armed the marker; the
		// bridge ended before this node started, so it has done its job.
		disarmParkAfterBridge(run)
		run.Info("wait bridge end: no active bridge")
		return Step{Result: ResultEnded}, nil
	}
	// Also arm here for callers that reached wait_bridge_end without going
	// through queue/transfer. Queue and transfer arm it earlier so a bridge
	// ending between their success and this node cannot destroy the leg.
	armed := true
	if err := armParkAfterBridge(run); err != nil {
		run.Warn("wait bridge end: park after bridge setup failed", "error", err)
	}
	defer func() {
		if armed {
			disarmParkAfterBridge(run)
		}
	}()

	held := false
	for {
		if held {
			remaining := time.Until(deadline)
			if remaining <= 0 {
				return Step{Result: ResultTimeout}, nil
			}
			poll := min(consultHoldPollInterval, remaining)
			var bridgedEvent bool
			err := run.WaitCallEvent(func(event CallEvent) bool {
				if event.Name == "CHANNEL_BRIDGE" && callEventInvolvesLeg(event, leg) {
					bridgedEvent = true
					return true
				}
				return false
			}, poll)
			switch {
			case err == nil && bridgedEvent:
				run.Info("wait bridge end: caller bridged after consult")
				held = false
				continue
			case errors.Is(err, ErrHungUp), errors.Is(err, ErrCanceled):
				armed = false
				return Step{}, err
			case errors.Is(err, ErrWatchdog):
				hold, herr := run.Session().GetVar(run, consultHoldVariable)
				if herr != nil {
					run.Warn("wait bridge end: read consult hold failed", "error", herr)
					continue
				}
				if strings.TrimSpace(hold) == "true" {
					continue
				}
				bridged, berr := run.Session().HasBridge(run)
				if berr != nil {
					run.Warn("wait bridge end: bridge state check failed", "error", berr)
					continue
				}
				if bridged {
					run.Info("wait bridge end: consult caller is bridged")
					held = false
					continue
				}
				run.Info("wait bridge end: consult ended without bridging caller")
				return Step{Result: ResultEnded}, nil
			case err != nil:
				run.Warn("wait bridge end failed", "error", err)
				return Step{Result: ResultTimeout}, nil
			}
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return Step{Result: ResultTimeout}, nil
		}
		err := run.WaitCallEvent(func(event CallEvent) bool {
			return event.Name == "CHANNEL_UNBRIDGE" && callEventInvolvesLeg(event, leg)
		}, remaining)
		switch {
		case errors.Is(err, ErrHungUp), errors.Is(err, ErrCanceled):
			// A hung-up caller has no leg left to clear; the variable dies with
			// the channel.
			armed = false
			return Step{}, err
		case err != nil:
			if !errors.Is(err, ErrWatchdog) {
				run.Warn("wait bridge end failed", "error", err)
			}
			return Step{Result: ResultTimeout}, nil
		}

		result, done, onHold, err := unbridgeOutcome(run, leg)
		switch {
		case errors.Is(err, ErrHungUp), errors.Is(err, ErrCanceled):
			armed = false
			return Step{}, err
		case err != nil:
			run.Warn("wait bridge end failed", "error", err)
			return Step{Result: ResultTimeout}, nil
		case onHold:
			run.Info("wait bridge end: caller on consult hold")
			held = true
		case done:
			return Step{Result: result}, nil
		}
		// The caller is still in the conversation: keep waiting for the bridge
		// that now holds it to end.
	}
}

// unbridgeOutcome decides what a CHANNEL_UNBRIDGE of the caller leg means.
// done is false while the caller was just bridged to another party; onHold
// reports that the caller is parked on a consult hold and the node should
// keep waiting/polling for that hold to finish.
func unbridgeOutcome(run *Run, leg string) (result string, done bool, onHold bool, err error) {
	hold, err := run.Session().GetVar(run, consultHoldVariable)
	if err != nil {
		run.Warn("wait bridge end: read consult hold failed", "error", err)
	} else if strings.TrimSpace(hold) == "true" {
		return "", false, true, nil
	}

	if run.HasTransition(ResultReleased) {
		release, err := run.Session().GetVar(run, releaseRequestedVariable)
		if err != nil {
			run.Warn("wait bridge end: read release request failed", "error", err)
		} else if release == "true" {
			if err := run.Session().ClearVar(run, releaseRequestedVariable); err != nil {
				run.Warn("wait bridge end: clear release request failed", "error", err)
			}
			run.Info("wait bridge end: agent released the caller")
			return ResultReleased, true, false, nil
		}
	}

	// A transfer re-bridges the caller right after unbridging it.
	err = run.WaitCallEvent(func(event CallEvent) bool {
		return event.Name == "CHANNEL_BRIDGE" && callEventInvolvesLeg(event, leg)
	}, bridgeSettleWindow)
	if errors.Is(err, ErrHungUp) || errors.Is(err, ErrCanceled) {
		return "", false, false, err
	}
	if err == nil {
		run.Info("wait bridge end: caller bridged again")
		return "", false, false, nil
	}
	bridged, err := run.Session().HasBridge(run)
	if err != nil {
		run.Warn("wait bridge end: bridge state check failed", "error", err)
	} else if bridged {
		return "", false, false, nil
	}
	return ResultEnded, true, false, nil
}

func callEventInvolvesLeg(event CallEvent, leg string) bool {
	return event.Get("Unique-ID") == leg ||
		event.Get("Bridge-A-Unique-ID") == leg ||
		event.Get("Bridge-B-Unique-ID") == leg
}
