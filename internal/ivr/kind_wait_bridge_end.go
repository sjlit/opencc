package ivr

import (
	"context"
	"errors"
)

// waitBridgeEndArgs configures waiting for an active bridge to finish.
type waitBridgeEndArgs struct {
	ArgsBase
	TimeoutS Seconds `json:"timeout_seconds" v:"min=1;max=86400;default=3600"`
}

func init() {
	Register(Def[*waitBridgeEndArgs]{
		Name: "wait_bridge_end",
		Outcomes: []Outcome{
			okOutcome(ResultEnded),
			failOutcome(ResultTimeout),
		},
		Execute: executeWaitBridgeEnd,
	})
}

// executeWaitBridgeEnd suspends the flow until the current bridge ends or the
// caller hangs up. It lets a flow continue after queue/transfer handoff, for
// example to run a satisfaction survey after the agent leg hangs up.
func executeWaitBridgeEnd(_ context.Context, run *Run, args *waitBridgeEndArgs) (Step, error) {
	leg := run.LegID()
	timeout := args.TimeoutS.Duration()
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
	run.SetWait("bridge_end", map[string]string{"leg_id": leg}, timeout)
	err := run.WaitCallEvent(func(event CallEvent) bool {
		if event.Name != "CHANNEL_UNBRIDGE" {
			return false
		}
		return event.Get("Bridge-A-Unique-ID") == leg ||
			event.Get("Bridge-B-Unique-ID") == leg
	}, timeout)
	run.ClearWait()
	switch {
	case err == nil:
		return Step{Result: ResultEnded}, nil
	case errors.Is(err, ErrWatchdog):
		return Step{Result: ResultTimeout}, nil
	case errors.Is(err, ErrHungUp), errors.Is(err, ErrCanceled):
		// A hung-up caller has no leg left to clear; the variable dies with
		// the channel.
		armed = false
		return Step{}, err
	default:
		run.Warn("wait bridge end failed", "error", err)
		return Step{Result: ResultTimeout}, nil
	}
}
