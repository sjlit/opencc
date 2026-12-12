package ivr

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/sjlit/opencc/internal/cdr"
	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/metrics"
	"github.com/sjlit/opencc/internal/telephony"
)

const (
	// maxFlowSteps bounds the nodes one run may execute. It stops a loop no
	// edge leaves.
	maxFlowSteps = 100
	// inboxSize bounds the events waiting for a node that is not reading them.
	inboxSize = 1024
	// hangupAttempts is how many hangup commands a teardown may take.
	hangupAttempts = 3
	// endCause hangs up a caller the flow can no longer route.
	endCause = "NORMAL_CLEARING"
	// forceCloseReason is recorded as the call's end reason when the flow
	// could not hang it up.
	forceCloseReason = "flow_hangup_failed"
)

// hangupRetryDelays are the pauses before the second and third hangup.
var hangupRetryDelays = []time.Duration{200 * time.Millisecond, 500 * time.Millisecond}

type actorMessage struct {
	event *esl.Event
}

// flowLeg identifies the call leg a flow runs on.
type flowLeg struct {
	key   telephony.CallKey
	call  CallAttributes
	legID string
	// binding is "<flow id>@<version>" as parked. Once the flow hands the
	// call off, the manager refuses to start the same binding again.
	binding string
	client  *esl.Client
}

type Actor struct {
	manager *Manager
	key     telephony.CallKey
	call    CallAttributes
	legID   string
	binding string
	client  *esl.Client
	flow    *Flow
	logger  *slog.Logger
	sink    FlowSink
	connect ConnectService
	queue   QueueService
	scope   *Scope

	ctx    context.Context
	cancel context.CancelFunc
	inbox  chan actorMessage
	stop   chan struct{}
	done   chan struct{}

	stopOnce sync.Once
	// ended is set when the call was closed, so a stop caused by that is
	// reported as the call ending rather than as a shutdown.
	ended atomic.Bool
	// stale remembers an application whose completion event was not seen.
	stale staleApp
	// execute is a test seam; production always runs the node's kind.
	execute func(run *Run, node *Node) (Step, error)
}

func newActor(manager *Manager, leg flowLeg, flow *Flow) *Actor {
	ctx, cancel := context.WithCancel(manager.ctx)
	return &Actor{
		manager: manager,
		key:     leg.key,
		call:    leg.call,
		legID:   leg.legID,
		binding: leg.binding,
		client:  leg.client,
		flow:    flow,
		logger:  manager.logger,
		sink:    manager.flowSink,
		connect: manager.connect,
		queue:   manager.queue,
		scope:   NewScope(leg.call),
		ctx:     ctx,
		cancel:  cancel,
		inbox:   make(chan actorMessage, inboxSize),
		stop:    make(chan struct{}),
		done:    make(chan struct{}),
	}
}

func (a *Actor) Start() {
	go a.run()
}

func (a *Actor) Stop() {
	a.stopOnce.Do(func() {
		close(a.stop)
		a.cancel()
	})
}

// StopForCallEnd ends the flow because its call is gone.
func (a *Actor) StopForCallEnd() {
	a.ended.Store(true)
	a.Stop()
}

// Send delivers a call event to the node in progress.
func (a *Actor) Send(event *esl.Event) {
	if event == nil {
		return
	}
	select {
	case a.inbox <- actorMessage{event: event}:
	default:
		if a.hungUp(event) {
			// The call stays open for a grace period after its leg hangs
			// up, so CallClosed cannot be relied on to end the flow in
			// time. The hangup itself is never dropped.
			a.StopForCallEnd()
			return
		}
		// Other events are only a shortcut: the node in progress has a
		// watchdog, so losing one must never cost the call.
		metrics.Counter("ivr_flow_events_dropped_total", map[string]string{"domain": a.call.Domain}).Add(1)
		a.logger.Warn("flow inbox full", "call_id", a.key.ID, "fs_node", a.key.Node,
			"event", event.Name(), "leg_id", event.UniqueID())
	}
}

func (a *Actor) run() {
	defer close(a.done)
	defer a.manager.actorDone(a.key, a)
	defer a.cancel()

	if a.execute == nil {
		a.execute = executeNode
	}
	node := a.flow.Start()
	steps, fallbackUsed := 0, false
	for node != nil {
		if steps >= maxFlowSteps {
			a.logger.Warn("flow exceeded max steps", "call_id", a.key.ID, "flow_id", a.flow.ID, "steps", steps)
			if fallback, ok := a.enterFallback(&fallbackUsed, "max_steps"); ok {
				node = fallback
				steps = 0
				continue
			}
			a.finish("max_steps")
			a.hangupReliably(endCause)
			return
		}

		started := time.Now()
		step, err := a.execute(&Run{ctx: a.ctx, actor: a, node: node}, node)
		result := outcome(step, err)
		a.recordNode(node, result, started)
		recordNodeMetric(a.call.Domain, a.flow, node, result, time.Since(started))
		switch {
		case errors.Is(err, ErrHungUp):
			a.finish("hangup")
			return
		case errors.Is(err, ErrCanceled):
			if a.ended.Load() {
				a.finish("hangup")
			} else {
				a.finish("canceled")
			}
			return
		case err != nil:
			// An unexpected error is routed like any other failure.
			a.logger.Error("flow node failed", "call_id", a.key.ID, "flow_id", a.flow.ID,
				"node", node.ID, "error", err)
			step = Step{Result: ResultError}
		}
		if step.End {
			if step.Result == ResultHangup {
				a.finish("hangup")
			} else {
				a.manager.markHandoff(a.key, a.binding)
				a.finish("handoff")
			}
			return
		}

		next, ok := a.flow.Next(node, step.Result)
		if !ok {
			a.logger.Warn("flow has no route", "call_id", a.key.ID, "flow_id", a.flow.ID,
				"node", node.ID, "result", step.Result)
			if fallback, ok := a.enterFallback(&fallbackUsed, "no_route"); ok {
				node = fallback
				steps = 0
				continue
			}
			if fallbackUsed {
				a.finish("fallback_failed")
			} else {
				a.finish("no_route")
			}
			a.hangupReliably(endCause)
			return
		}
		node = next
		steps++
	}
}

func executeNode(run *Run, node *Node) (Step, error) {
	return node.Kind.execute(run.ctx, run, node.Args)
}

// outcome is the result a node execution is recorded under.
func outcome(step Step, err error) string {
	switch {
	case err == nil:
		return step.Result
	case errors.Is(err, ErrHungUp), errors.Is(err, ErrCanceled):
		return ResultHangup
	}
	return ResultError
}

func (a *Actor) finish(result string) {
	recordFlowCompletedMetric(a.call.Domain, a.flow, result)
}

// enterFallback moves to the flow-level fallback node, at most once per run.
func (a *Actor) enterFallback(used *bool, reason string) (*Node, bool) {
	if used == nil || *used {
		return nil, false
	}
	fallback := a.flow.Fallback()
	if fallback == nil {
		return nil, false
	}
	*used = true
	a.logger.Info("flow fallback", "call_id", a.key.ID, "flow_id", a.flow.ID,
		"reason", reason, "node", fallback.ID)
	recordFlowFallbackMetric(a.call.Domain, a.flow, reason)
	return fallback, true
}

func (a *Actor) recordNode(node *Node, result string, start time.Time) {
	if a.sink == nil || node == nil {
		return
	}
	arguments := string(node.Arguments)
	if len(bytes.TrimSpace([]byte(arguments))) == 0 {
		arguments = "{}"
	}
	a.sink.Enqueue(cdr.FlowRecord{
		Domain:       a.call.Domain,
		Node:         a.key.Node,
		CallID:       a.key.ID,
		ExecID:       uuid.NewString(),
		FlowID:       a.flow.ID,
		FlowVersion:  a.flow.Version,
		FlowNodeID:   node.ID,
		Title:        node.Title,
		Runnable:     node.Runnable,
		Arguments:    arguments,
		Result:       result,
		StartedEpoch: start.Unix(),
		EndedEpoch:   time.Now().Unix(),
	})
}

// hangupReliably ends the flow leg, retrying a command FreeSWITCH did not
// accept. When every attempt fails and the leg is still up, the call is
// force-closed so its own teardown takes over: the caller must never be left
// parked without an actor.
func (a *Actor) hangupReliably(cause string) {
	cause = normalizeCause(cause)
	var err error
	for attempt := range hangupAttempts {
		if attempt > 0 && !a.pause(hangupRetryDelays[attempt-1]) {
			return
		}
		if err = a.hangup(cause); err == nil {
			return
		}
	}
	a.logger.Error("flow hangup failed", "call_id", a.key.ID, "flow_id", a.flow.ID,
		"leg_id", a.legID, "cause", cause, "attempts", hangupAttempts, "error", err)
	metrics.Counter("ivr_flow_hangup_failed_total", map[string]string{"domain": a.call.Domain}).Add(1)
	a.manager.forceCloseCall(a.key, a.legID, forceCloseReason)
}

func (a *Actor) hangup(cause string) error {
	if a.client == nil {
		return errors.New("esl client is not configured")
	}
	return a.client.Hangup(a.ctx, a.legID, cause)
}

// pause waits for delay unless the flow stops first.
func (a *Actor) pause(delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-a.stop:
		return false
	case <-a.ctx.Done():
		return false
	}
}

func normalizeCause(cause string) string {
	if validateCause(cause) != nil {
		return "NORMAL_CLEARING"
	}
	return cause
}
