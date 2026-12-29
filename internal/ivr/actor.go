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
	tptypes "github.com/sjlit/opencc/internal/telephony/types"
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
	// maxSubflowDepth bounds nested subflow calls.
	maxSubflowDepth = 16
)

// hangupRetryDelays are the pauses before the second and third hangup.
var hangupRetryDelays = []time.Duration{200 * time.Millisecond, 500 * time.Millisecond}

type actorMessage struct {
	event *esl.Event
}

// flowLeg identifies the call leg a flow runs on.
type flowLeg struct {
	key   tptypes.CallKey
	call  CallAttributes
	legID string
	// binding is "<flow id>@<version>" as parked. Once the flow hands the
	// call off, the manager refuses to start the same binding again.
	binding string
	client  *esl.Client
}

type Actor struct {
	manager           *Manager
	key               tptypes.CallKey
	call              CallAttributes
	legID             string
	binding           string
	client            *esl.Client
	flow              *Flow
	logger            *slog.Logger
	sink              FlowSink
	connect           ConnectService
	queue             QueueService
	calendars         CalendarResolver
	callerLists       CallerListResolver
	session           Session
	scope             *Scope
	subflowDepth      int
	runID             string
	runWriter         *runWriter
	state             *FlowRun
	stepSeq           int
	steps             int
	stepLimit         int
	stepLimitExtended bool
	pendingCallEvents []CallEvent
	subflowVersions   map[string]int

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

func newActor(manager *Manager, leg flowLeg, flow *Flow, runs ...*FlowRun) *Actor {
	var run *FlowRun
	if len(runs) > 0 {
		run = runs[0]
	}
	ctx, cancel := context.WithCancel(manager.ctx)
	scope := NewScope(leg.call)
	scope.SetCallerListResolver(manager.callerLists)
	if flow != nil {
		for name, kind := range flow.VariableTypes() {
			scope.Declare(name, kind)
		}
		for name, value := range flow.Defaults() {
			scope.Set(name, value)
		}
	}
	actor := &Actor{
		manager:         manager,
		key:             leg.key,
		call:            leg.call,
		legID:           leg.legID,
		binding:         leg.binding,
		client:          leg.client,
		flow:            flow,
		logger:          manager.logger,
		sink:            manager.flowSink,
		connect:         manager.connect,
		queue:           manager.queue,
		calendars:       manager.calendars,
		callerLists:     manager.callerLists,
		session:         manager.session,
		scope:           scope,
		runWriter:       manager.runWriter,
		state:           run,
		ctx:             ctx,
		cancel:          cancel,
		inbox:           make(chan actorMessage, inboxSize),
		stop:            make(chan struct{}),
		done:            make(chan struct{}),
		subflowVersions: make(map[string]int),
		stepLimit:       maxFlowSteps,
	}
	if run != nil {
		actor.runID = run.ID
	}
	return actor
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
	fallbackUsed := false
	for node != nil {
		if a.steps >= a.stepLimit {
			a.logger.Warn("flow exceeded max steps", "call_id", a.key.ID, "flow_id", a.flow.ID, "run_id", a.runID, "steps", a.steps)
			// The per-run fallback allowance is shared by the root flow and
			// every subflow. Entering fallback without budget would record a
			// fallback that can never execute.
			if !a.stepLimitExtended {
				if fallback, ok := a.enterFallback(&fallbackUsed, "max_steps"); ok {
					a.extendStepLimit()
					node = fallback
					continue
				}
			}
			a.hangupReliably(endCause)
			a.finish("max_steps")
			return
		}

		started := time.Now()
		step, err := a.execute(&Run{ctx: a.ctx, actor: a, node: node, flow: a.flow}, node)
		result := outcome(step, err)
		errText := ""
		if err != nil {
			errText = err.Error()
		}
		a.recordNode(node, result, errText, started)
		recordNodeMetric(a.call.Domain, a.flow, node, result, time.Since(started))
		a.setCurrentNode(node.ID)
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
			a.logger.Error("flow node failed", "call_id", a.key.ID, "flow_id", a.flow.ID, "run_id", a.runID,
				"node", node.ID, "error", err)
			step = Step{Result: ResultError}
		}
		if step.Call == CallHungUp {
			a.finish("hangup")
			return
		}
		if step.Call == CallHandedOff {
			a.finish("handoff")
			return
		}

		next, ok := a.flow.Next(node, step.Result)
		if !ok {
			// A successful terminal kind may hand the call off without an
			// outgoing edge: the call continues elsewhere, the run ends.
			// return is only a subflow exit; at top level it must not leave
			// the caller parked as a "handoff".
			if failure, known := node.failures[step.Result]; node.Kind.EndsRun() && node.Runnable != "return" && known && !failure && step.Result == ResultSuccess {
				a.finish("handoff")
				return
			}
			a.logger.Warn("flow has no route", "call_id", a.key.ID, "flow_id", a.flow.ID, "run_id", a.runID,
				"node", node.ID, "result", step.Result)
			if fallback, ok := a.enterFallback(&fallbackUsed, "no_route"); ok {
				node = fallback
				continue
			}
			result := "no_route"
			if fallbackUsed {
				result = "fallback_failed"
			}
			a.hangupReliably(endCause)
			a.finish(result)
			return
		}
		node = next
		a.checkpoint(node.ID, RunRunning, "")
		a.steps++
	}
}

// runSubflowChild executes nodes of a child flow until it returns, hangs up,
// hands off the call, or cannot route a result.
func (a *Actor) runSubflowChild(child *Flow) (Step, error) {
	node := child.Start()
	fallbackUsed := false
	for node != nil {
		if a.steps >= a.stepLimit {
			a.logger.Warn("subflow exceeded max steps", "call_id", a.key.ID,
				"flow_id", child.ID, "run_id", a.runID, "steps", a.steps)
			if !a.stepLimitExtended {
				if fallback, ok := a.enterFallback(&fallbackUsed, "max_steps"); ok {
					a.extendStepLimit()
					node = fallback
					continue
				}
			}
			return Step{Result: ResultError}, nil
		}
		started := time.Now()
		step, err := a.execute(&Run{ctx: a.ctx, actor: a, node: node, flow: child}, node)
		result := outcome(step, err)
		errText := ""
		if err != nil {
			errText = err.Error()
		}
		a.recordNode(node, result, errText, started)
		recordNodeMetric(a.call.Domain, a.flow, node, result, time.Since(started))
		a.setCurrentNode(node.ID)
		switch {
		case errors.Is(err, ErrHungUp), errors.Is(err, ErrCanceled):
			return Step{}, err
		case err != nil:
			a.logger.Error("subflow node failed", "call_id", a.key.ID, "flow_id", child.ID, "run_id", a.runID,
				"node", node.ID, "error", err)
			step = Step{Result: ResultError}
		}
		if step.Call == CallHungUp || step.Call == CallHandedOff {
			return step, nil
		}
		if node.Runnable == "return" {
			return Step{Result: ResultSuccess}, nil
		}
		next, ok := child.Next(node, step.Result)
		if !ok {
			if failure, known := node.failures[step.Result]; node.Kind.EndsRun() && known && !failure && step.Result == ResultSuccess {
				return Step{Result: step.Result, Call: CallHandedOff}, nil
			}
			a.logger.Warn("subflow has no route", "call_id", a.key.ID, "flow_id", child.ID, "run_id", a.runID,
				"node", node.ID, "result", step.Result)
			if fallback, ok := a.enterFallback(&fallbackUsed, "no_route"); ok {
				node = fallback
				continue
			}
			return Step{Result: ResultError}, nil
		}
		node = next
		// The root summary keeps the subflow node as current_node; internal
		// child nodes are runtime-only and do not need summary checkpoints.
		a.steps++
	}
	return Step{Result: ResultSuccess}, nil
}

func executeNode(run *Run, node *Node) (Step, error) {
	step, err := node.Kind.execute(run.ctx, run, node.Args)
	if err != nil {
		return step, err
	}
	if !nodeAcceptsStep(node, step) {
		run.Warn("flow node returned an undeclared result", "result", step.Result,
			"runnable", node.Runnable)
		metrics.Counter("ivr_flow_contract_violation_total", map[string]string{
			"domain": run.Call().Domain, "flow_id": run.actor.flow.ID,
			"node_id": node.ID, "runnable": node.Runnable,
		}).Add(1)
		return Step{Result: ResultError, Call: step.Call}, nil
	}
	return step, nil
}

func nodeAcceptsStep(node *Node, step Step) bool {
	if node == nil || node.Kind == nil {
		return false
	}
	if (step.Call == CallHungUp || step.Call == CallHandedOff) &&
		(step.Result == ResultHangup || step.Result == ResultSuccess || step.Result == ResultError) {
		return true
	}
	for _, outcome := range node.Kind.Outcomes() {
		if outcome.Value == step.Result {
			return true
		}
	}
	if node.Kind.TakesInput() && node.Kind.Accepts(step.Result, node.Args) {
		return true
	}
	return false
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
	if result == "handoff" && a.manager != nil {
		a.manager.markFlowFinished(a.key, a.flow.ID, a.flow.Version, a.runID)
	}
	a.persist(runStatusFor(result), result, true)
}

func runStatusFor(result string) RunStatus {
	switch result {
	case "handoff":
		return RunHandedOff
	case "hangup":
		return RunCompleted
	case "no_route":
		return RunNoRoute
	case "fallback_failed":
		return RunFallbackFailed
	case "max_steps":
		return RunMaxSteps
	case "canceled":
		return RunCanceled
	default:
		return RunCompleted
	}
}

// setCurrentNode records the node running in the root flow. A subflow's
// internal nodes remain runtime-only details; the summary keeps the node in
// the root flow that invoked the subflow.
func (a *Actor) setCurrentNode(nodeID string) {
	if a.state == nil || a.subflowDepth > 0 {
		return
	}
	a.state.CurrentNode = nodeID
}

// checkpoint saves the current node and variables. Persistence errors are
// logged and never interrupt the call.
func (a *Actor) checkpoint(nodeID string, status RunStatus, endReason string) {
	if a.state == nil {
		a.state = &FlowRun{ID: a.runID}
	}
	a.setCurrentNode(nodeID)
	a.persist(status, endReason, status.IsTerminal())
}

func (a *Actor) persist(status RunStatus, endReason string, terminal bool) {
	if a.state == nil {
		return
	}
	now := time.Now().Truncate(time.Millisecond)
	if !a.state.UpdatedAt.IsZero() {
		previous := a.state.UpdatedAt.Truncate(time.Millisecond)
		if !now.After(previous) {
			now = previous.Add(time.Millisecond)
		}
	}
	a.state.Status = status
	a.state.UpdatedAt = now
	if endReason != "" {
		a.state.EndReason = endReason
	}
	if terminal && a.state.EndedAt == nil {
		a.state.EndedAt = &now
	}
	if a.state.EndedAt != nil && !a.state.StartedAt.IsZero() {
		if duration := a.state.EndedAt.Sub(a.state.StartedAt).Milliseconds(); duration > 0 {
			a.state.DurationMs = duration
		}
	}
	if a.runWriter == nil {
		return
	}
	if a.state.StartedAt.IsZero() {
		// The run was never created in the store (e.g. CreateRun failed).
		a.state.StartedAt = now
	}
	a.runWriter.enqueueRun(cloneRun(a.state))
}

// extendStepLimit grants the one remaining fallback allowance for this run.
// The step count itself is never reset: a subflow fallback must not replenish
// the budget of an outer loop.
func (a *Actor) extendStepLimit() {
	if a.stepLimitExtended {
		return
	}
	a.stepLimitExtended = true
	a.stepLimit = a.steps + maxFlowSteps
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
	a.logger.Info("flow fallback", "call_id", a.key.ID, "flow_id", a.flow.ID, "run_id", a.runID,
		"reason", reason, "node", fallback.ID)
	recordFlowFallbackMetric(a.call.Domain, a.flow, reason)
	return fallback, true
}

func (a *Actor) recordNode(node *Node, result, errText string, start time.Time) {
	if node == nil {
		return
	}
	arguments := string(node.Arguments)
	if len(bytes.TrimSpace([]byte(arguments))) == 0 {
		arguments = "{}"
	}
	execID := uuid.NewString()
	ended := time.Now()
	a.stepSeq++
	storedResult := result
	if node.Runnable == "input" {
		// Digit collection returns the caller-supplied value as the step
		// result. Keep the raw value only in the live Scope for routing and
		// persistence-safe exports; stored observability never sees it.
		storedResult = resultLabel(result)
	}
	if a.sink != nil {
		callStartedAt := a.call.CallStartedAt
		if callStartedAt.IsZero() {
			callStartedAt = start
			if a.state != nil && !a.state.StartedAt.IsZero() {
				callStartedAt = a.state.StartedAt
			}
		}
		a.sink.Enqueue(cdr.FlowRecord{
			Domain:        a.call.Domain,
			CallStartedAt: callStartedAt,
			Node:          a.key.Node,
			CallID:        a.key.ID,
			RunID:         a.runID,
			ExecID:        execID,
			Seq:           a.stepSeq,
			FlowID:        a.flow.ID,
			FlowVersion:   a.flow.Version,
			FlowNodeID:    node.ID,
			Title:         node.Title,
			Runnable:      node.Runnable,
			Arguments:     arguments,
			Result:        storedResult,
			Error:         errText,
			StartedAt:     start,
			EndedAt:       ended,
		})
	}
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
	a.logger.Error("flow hangup failed", "call_id", a.key.ID, "flow_id", a.flow.ID, "run_id", a.runID,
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

// stashCallEvent keeps a CHANNEL_UNBRIDGE event consumed while a preceding
// wait was draining the inbox, so wait_bridge_end can still observe it.
func (a *Actor) stashCallEvent(event *esl.Event) {
	if event == nil || event.Name() != "CHANNEL_UNBRIDGE" {
		return
	}
	callEvent := callEventFromESL(event)
	if len(a.pendingCallEvents) >= 16 {
		a.pendingCallEvents = a.pendingCallEvents[1:]
	}
	a.pendingCallEvents = append(a.pendingCallEvents, callEvent)
}

func (a *Actor) popMatchingCallEvent(match func(CallEvent) bool) bool {
	for i, event := range a.pendingCallEvents {
		if match == nil || match(event) {
			a.pendingCallEvents = append(a.pendingCallEvents[:i], a.pendingCallEvents[i+1:]...)
			return true
		}
	}
	return false
}
