package ivr

import (
	"context"
	"errors"
	"time"

	"github.com/sjlit/opencc/internal/acd"
)

// queueArgs places the caller in an ACD queue.
type queueArgs struct {
	ArgsBase
	// QueueName selects the queue. Its members, strategy and timeouts come
	// from the queue configuration of the caller's domain.
	QueueName string `json:"queue_name" v:"required;pattern=queue;template"`
	// MaxWaitS overrides the queue's own maximum wait when it is not zero.
	// The cap matches acd.MaxQueueWait (3600s).
	MaxWaitS Seconds `json:"max_wait_seconds" v:"min=0;max=3600"`
	// DTMF enables exiting the wait when the caller presses a digit. The digit
	// is stored in DTMFVariable and the node returns @digit.
	DTMF         bool   `json:"dtmf"`
	DTMFVariable string `json:"dtmf_variable" v:"pattern=variable;default=\"dtmf_digit\""`
	// Priority places the caller ahead of normal callers in this queue and in
	// the ACD's cross-queue dispatch arbitration. It is typically used when a
	// released call returns to a queue.
	Priority bool `json:"priority"`
}

func (a *queueArgs) Writes() []string {
	if !a.DTMF {
		return nil
	}
	return []string{a.DTMFVariable}
}

// RequiresEdge reports whether an outcome must have an explicit transition or
// fallback. @digit is only possible when DTMF exit is enabled; @success may
// end the run as a handoff instead.
func (a *queueArgs) RequiresEdge(result string) bool {
	if result == ResultDigit {
		return a.DTMF
	}
	return true
}

func registerQueue(r *Registry) {
	RegisterKind(r, Def[*queueArgs]{
		Name: "queue",
		Outcomes: []Outcome{
			okOutcome(ResultSuccess),
			okOutcome(ResultDigit),
			failOutcome(ResultTimeout),
			failOutcome(ResultOverflow),
			failOutcome(ResultError),
		},
		EndsRun: true,
		Execute: executeQueue,
	})
}

// queueWaitMargin must exceed the ACD's two-phase finish bound
// (mediaFinishTimeout, 10s waiting for the stop-media result before OnDone)
// plus scheduling slack; the watchdog only acts as a last resort.
var queueWaitMargin = 15 * time.Second

func executeQueue(_ context.Context, run *Run, args *queueArgs) (Step, error) {
	queue := run.Queue()
	if queue == nil {
		run.Warn("queue node has no queue service")
		return Step{Result: ResultError}, nil
	}
	name, err := run.Expand(args.QueueName)
	if err == nil {
		err = patterns["queue"](name)
	}
	if err != nil {
		run.Warn("queue name is invalid", "error", err)
		return Step{Result: ResultError}, nil
	}

	exported, err := run.ExportedVars()
	if err != nil {
		run.Warn("queue export failed", "queue_name", name, "error", err)
		return Step{Result: ResultError}, nil
	}
	postBridge := run.ContinuesAfterBridge()
	if postBridge {
		if err := armParkAfterBridge(run); err != nil {
			run.Warn("queue park after bridge setup failed", "queue_name", name, "error", err)
			return Step{Result: ResultError}, nil
		}
	}
	// Clear the marker on every path that does not reach the bridge. A
	// successful bridge keeps it armed for wait_bridge_end to clear.
	clearPark := postBridge
	defer func() {
		if clearPark {
			disarmParkAfterBridge(run)
		}
	}()
	done := make(chan error, 1)
	handle, err := queue.Enqueue(run.Context(), acd.Request{
		CallKey:       run.Key(),
		CallerLegID:   run.LegID(),
		Domain:        run.Call().Domain,
		QueueName:     name,
		CallStartedAt: run.Call().CallStartedAt,
		MaxWait:       args.MaxWaitS.Duration(),
		Priority:      args.Priority,
		Vars:          exported,
		OnDone: func(err error) {
			select {
			case done <- err:
			default:
			}
		},
	})
	if err != nil {
		return enqueueOutcome(run, name, err), nil
	}
	wait := args.MaxWaitS.Duration()
	if wait <= 0 {
		// The ACD enforces the queue's own maximum wait, and never allows
		// more than MaxQueueWait; the watchdog only backs that up.
		wait = acd.MaxQueueWait
	}
	completion, digit, err := awaitQueue(run, done, wait+queueWaitMargin, args.DTMF)
	if err != nil {
		cancelQueue(handle, cancelReason(run, err))
		// A hung-up caller has no leg left to clear; the variable dies with
		// the channel.
		if errors.Is(err, ErrHungUp) {
			clearPark = false
		}
		if errors.Is(err, ErrWatchdog) {
			run.Warn("queue node timed out", "queue_name", name)
			return Step{Result: ResultTimeout}, nil
		}
		return Step{}, err
	}
	if digit != "" {
		cancelQueue(handle, acd.CancelByFlow)
		if err := run.Scope().SetTyped(args.DTMFVariable, digit); err != nil {
			run.Warn("queue dtmf variable type check failed", "variable", args.DTMFVariable, "error", err)
			return Step{Result: ResultError}, nil
		}
		run.Info("queue exited by dtmf", "queue_name", name, "digit", digit)
		return Step{Result: ResultDigit}, nil
	}
	switch {
	case completion == nil:
		// Keep the marker armed: wait_bridge_end will clear it after the
		// bridge ends.
		clearPark = false
		run.Info("queue connected", "queue_name", name)
		return Step{Result: ResultSuccess}, nil
	case errors.Is(completion, acd.ErrQueueTimeout):
		run.Info("queue timed out", "queue_name", name)
		return Step{Result: ResultTimeout}, nil
	case errors.Is(completion, acd.ErrQueueFull):
		run.Warn("queue overflow", "queue_name", name)
		return Step{Result: ResultOverflow}, nil
	case errors.Is(completion, acd.ErrQueueCanceled):
		run.Warn("queue wait canceled", "queue_name", name)
		return Step{Result: ResultError}, nil
	}
	run.Warn("queue failed", "queue_name", name, "error", completion)
	return Step{Result: ResultError}, nil
}

// enqueueOutcome classifies a rejected enqueue. Only a full queue is an
// overflow; a missing or unavailable queue is a configuration error.
// awaitQueue waits for the queue result while optionally consuming caller DTMF
// events so a digit can abort the wait.
func awaitQueue(run *Run, done <-chan error, timeout time.Duration, listenDTMF bool) (error, string, error) {
	if !listenDTMF {
		completion, err := await(run, done, timeout)
		return completion, "", err
	}
	a := run.actor
	var deadline <-chan time.Time
	if timeout > 0 {
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		deadline = timer.C
	}
	for {
		select {
		case <-a.stop:
			return nil, "", ErrCanceled
		case <-a.ctx.Done():
			return nil, "", ErrCanceled
		case <-deadline:
			return nil, "", ErrWatchdog
		case msg := <-a.inbox:
			if msg.event == nil {
				continue
			}
			if a.hungUp(msg.event) {
				return nil, "", ErrHungUp
			}
			a.stashCallEvent(msg.event)
			if msg.event.Name() == "DTMF" && msg.event.UniqueID() == run.LegID() {
				digit := msg.event.Get("DTMF-Digit")
				if digit != "" {
					return nil, digit, nil
				}
			}
		case completion, open := <-done:
			if !open {
				return nil, "", ErrCanceled
			}
			return completion, "", nil
		}
	}
}

func enqueueOutcome(run *Run, name string, err error) Step {
	if errors.Is(err, acd.ErrQueueFull) {
		run.Info("queue full", "queue_name", name)
		return Step{Result: ResultOverflow}
	}
	run.Warn("queue enqueue failed", "queue_name", name, "error", err)
	return Step{Result: ResultError}
}

func cancelReason(run *Run, err error) acd.CancelReason {
	if errors.Is(err, ErrHungUp) || run.actor.ended.Load() {
		return acd.CancelCallerHangup
	}
	return acd.CancelByFlow
}

func cancelQueue(handle acd.Handle, reason acd.CancelReason) {
	if handle != nil {
		handle.Cancel(reason)
	}
}
