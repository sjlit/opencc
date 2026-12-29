package ivr

import (
	"context"
	"errors"
	"fmt"
	"time"

	tptypes "github.com/sjlit/opencc/internal/telephony/types"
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
	flow  *Flow
}

func (r *Run) Context() context.Context { return r.ctx }

func (r *Run) NodeID() string { return r.node.ID }

// HasTransition reports whether the flow routes a result of this node.
func (r *Run) HasTransition(result string) bool {
	if r.flow == nil {
		return false
	}
	_, ok := r.flow.Next(r.node, result)
	return ok
}

// ContinuesAfterBridge reports whether this node's @success edge leads
// straight to wait_bridge_end. Queue and transfer use it to keep the caller
// leg parked when the bridge they are about to establish ends, instead of
// letting FreeSWITCH destroy it before the flow can run the post-bridge nodes.
func (r *Run) ContinuesAfterBridge() bool {
	if r.flow == nil {
		return false
	}
	next, ok := r.flow.Next(r.node, ResultSuccess)
	return ok && next.Runnable == "wait_bridge_end"
}

func (r *Run) Key() tptypes.CallKey { return r.actor.key }

func (r *Run) LegID() string { return r.actor.legID }

func (r *Run) Scope() *Scope { return r.actor.scope }

func (r *Run) Call() CallAttributes { return r.actor.call }

// Session returns the telephony capability port for this run.
func (r *Run) Session() Session { return r.actor.session }

func (r *Run) Connect() ConnectService { return r.actor.connect }

func (r *Run) Queue() QueueService { return r.actor.queue }

// CalendarOpen evaluates a named calendar at at. found is false when the
// calendar does not exist.
func (r *Run) CalendarOpen(name string, at time.Time) (bool, bool, error) {
	if r.actor.calendars == nil {
		return false, false, errors.New("calendar resolver is not configured")
	}
	return r.actor.calendars.CalendarOpen(r.actor.call.Domain, name, at)
}

// InCallerList checks whether number belongs to the named caller list.
func (r *Run) InCallerList(name, number string) (bool, bool, error) {
	if r.actor.callerLists == nil {
		return false, false, errors.New("caller list resolver is not configured")
	}
	return r.actor.callerLists.InCallerList(r.actor.call.Domain, name, number)
}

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

// ExportedVars resolves the flow's declared exports for a handoff leg. Values
// are validated to avoid injecting control characters into originate/setvar
// commands.
func (r *Run) ExportedVars() (map[string]string, error) {
	exports := r.actor.flow.Exports()
	if len(exports) == 0 {
		return nil, nil
	}
	result := make(map[string]string, len(exports))
	for _, export := range exports {
		value, ok := r.Scope().Lookup(export.Variable)
		if !ok || !r.Scope().Has(export.Variable) {
			return nil, fmt.Errorf("exported variable %q is not set", export.Variable)
		}
		if !validExportedValue(value) {
			return nil, fmt.Errorf("exported variable %q has an invalid value", export.Variable)
		}
		result[export.Name] = value
	}
	return result, nil
}

func validExportedValue(value string) bool {
	if len(value) > 256 {
		return false
	}
	for i := 0; i < len(value); i++ {
		switch c := value[i]; {
		case c < 0x20, c == 0x7f, c == ',', c == '{', c == '}', c == '"', c == '\\':
			return false
		}
	}
	return true
}

// WaitCallEvent drains call events until match returns true, the caller hangs
// up, the flow stops, or timeout elapses.
func (r *Run) WaitCallEvent(match func(CallEvent) bool, timeout time.Duration) error {
	return r.actor.session.WaitCallEvent(r, match, timeout)
}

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
			if msg.event != nil {
				if a.hungUp(msg.event) {
					return zero, ErrHungUp
				}
				a.stashCallEvent(msg.event)
			}
		case value, open := <-ch:
			if !open {
				return zero, ErrCanceled
			}
			return value, nil
		}
	}
}
