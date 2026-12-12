package ivr

import (
	"context"
	"errors"
	"time"

	"github.com/sjlit/opencc/internal/telephony"
)

// Outcomes a kind reports with an error because the flow cannot route them.
var (
	ErrHungUp   = errors.New("caller hung up")
	ErrCanceled = errors.New("flow canceled")
	ErrWatchdog = errors.New("node timed out")
)

// Run is what a kind sees of the actor while one node executes: the scope, the
// call and the flow leg. Kinds never touch the actor or its inbox.
type Run struct {
	ctx   context.Context
	actor *Actor
	node  *Node
}

func (r *Run) Context() context.Context { return r.ctx }

func (r *Run) NodeID() string { return r.node.ID }

func (r *Run) Key() telephony.CallKey { return r.actor.key }

func (r *Run) LegID() string { return r.actor.legID }

func (r *Run) Scope() *Scope { return r.actor.scope }

func (r *Run) Call() CallAttributes { return r.actor.call }

func (r *Run) Connect() ConnectService { return r.actor.connect }

func (r *Run) Queue() QueueService { return r.actor.queue }

// Expand resolves the templates of a kind argument.
func (r *Run) Expand(template string) (string, error) { return r.actor.scope.Expand(template) }

// API runs an api command on the FreeSWITCH node that owns the flow leg.
func (r *Run) API(command string) (string, error) {
	if r.actor.client == nil {
		return "", errors.New("esl client is not configured")
	}
	return r.actor.client.API(r.ctx, command)
}

// Hangup ends the call, making sure the caller is not left parked.
func (r *Run) Hangup(cause string) { r.actor.hangupReliably(cause) }

func (r *Run) fields(args []any) []any {
	return append([]any{"call_id", r.actor.key.ID, "flow_id", r.actor.flow.ID, "node", r.node.ID}, args...)
}

// Warn logs with the call, flow and node every node log should carry.
func (r *Run) Warn(msg string, args ...any) { r.actor.logger.Warn(msg, r.fields(args)...) }

// Info logs with the call, flow and node every node log should carry.
func (r *Run) Info(msg string, args ...any) { r.actor.logger.Info(msg, r.fields(args)...) }

// await blocks until a value arrives on ch, the caller hangs up, the flow is
// canceled, or timeout elapses. Call events are drained meanwhile so a long
// wait cannot overflow the actor inbox.
func await[T any](r *Run, ch <-chan T, timeout time.Duration) (T, error) {
	a := r.actor
	var zero T
	var deadline <-chan time.Time
	if timeout > 0 {
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		deadline = timer.C
	}
	for {
		select {
		case <-a.stop:
			return zero, ErrCanceled
		case <-a.ctx.Done():
			return zero, ErrCanceled
		case <-deadline:
			return zero, ErrWatchdog
		case msg := <-a.inbox:
			if msg.event != nil && a.hungUp(msg.event) {
				return zero, ErrHungUp
			}
		case value, open := <-ch:
			if !open {
				return zero, ErrCanceled
			}
			return value, nil
		}
	}
}
