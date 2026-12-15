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
		return Step{}, err
	default:
		run.Warn("wait bridge end failed", "error", err)
		return Step{Result: ResultTimeout}, nil
	}
}
