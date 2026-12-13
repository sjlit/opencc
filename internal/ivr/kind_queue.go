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
}

func init() {
	Register(Def[*queueArgs]{
		Name: "queue",
		Outcomes: []Outcome{
			failOutcome(ResultTimeout),
			failOutcome(ResultOverflow),
			failOutcome(ResultError),
		},
		Terminal: true,
		Execute:  executeQueue,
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

	done := make(chan error, 1)
	handle, err := queue.Enqueue(run.Context(), acd.Request{
		CallKey:     run.Key(),
		CallerLegID: run.LegID(),
		Domain:      run.Call().Domain,
		QueueName:   name,
		MaxWait:     args.MaxWaitS.Duration(),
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
	completion, err := await(run, done, wait+queueWaitMargin)
	if err != nil {
		cancelQueue(handle, cancelReason(err))
		if errors.Is(err, ErrWatchdog) {
			run.Warn("queue node timed out", "queue_name", name)
			return Step{Result: ResultTimeout}, nil
		}
		return Step{}, err
	}
	switch {
	case completion == nil:
		run.Info("queue connected", "queue_name", name)
		return Step{Result: ResultSuccess, End: true}, nil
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
func enqueueOutcome(run *Run, name string, err error) Step {
	if errors.Is(err, acd.ErrQueueFull) {
		run.Info("queue full", "queue_name", name)
		return Step{Result: ResultOverflow}
	}
	run.Warn("queue enqueue failed", "queue_name", name, "error", err)
	return Step{Result: ResultError}
}

func cancelReason(err error) acd.CancelReason {
	if errors.Is(err, ErrHungUp) {
		return acd.CancelCallerHangup
	}
	return acd.CancelByFlow
}

func cancelQueue(handle acd.Handle, reason acd.CancelReason) {
	if handle != nil {
		handle.Cancel(reason)
	}
}
