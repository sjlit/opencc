package ivr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/sjlit/opencc/internal/acd"
	"github.com/sjlit/opencc/internal/cdr"
	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/telephony"
)

const (
	defaultPlaybackTimeout = 60 * time.Second
	defaultDigitTimeout    = 30 * time.Second
	maxFlowSteps           = 100
)

type actorMessage struct {
	event *esl.Event
}

type Actor struct {
	manager *Manager
	key     telephony.CallKey
	domain  string
	legID   string
	client  *esl.Client
	flow    *Flow
	logger  *slog.Logger
	sink    FlowSink
	connect ConnectService
	queue   QueueService

	ctx    context.Context
	cancel context.CancelFunc
	inbox  chan actorMessage
	stop   chan struct{}
	done   chan struct{}

	stopOnce sync.Once
	vars     map[string]string
	// execute is a test seam; production always uses executeNode.
	execute func(*Node) (string, bool)
}

func newActor(manager *Manager, key telephony.CallKey, domain, legID string, client *esl.Client, flow *Flow, logger *slog.Logger, sink FlowSink, connect ConnectService, queue QueueService) *Actor {
	ctx, cancel := context.WithCancel(manager.ctx)
	return &Actor{
		manager: manager,
		key:     key,
		domain:  telephony.NormalizeDomain(domain),
		legID:   legID,
		client:  client,
		flow:    flow,
		logger:  logger,
		sink:    sink,
		connect: connect,
		queue:   queue,
		ctx:     ctx,
		cancel:  cancel,
		inbox:   make(chan actorMessage, 1024),
		stop:    make(chan struct{}),
		done:    make(chan struct{}),
		vars:    make(map[string]string),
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

func (a *Actor) Send(event *esl.Event) {
	if event == nil {
		return
	}
	select {
	case a.inbox <- actorMessage{event: event}:
	default:
		a.logger.Warn("flow inbox full", "call_id", a.key.ID, "node", a.key.Node, "event", event.Name(), "leg_id", event.UniqueID())
		a.failAndHangup("FLOW_INBOX_FULL")
	}
}

func (a *Actor) failAndHangup(cause string) {
	a.Stop()
	if a.client == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := a.client.API(ctx, "uuid_kill "+a.legID+" "+normalizeHangupCause(cause)); err != nil {
			a.logger.Warn("flow overflow hangup failed", "call_id", a.key.ID, "leg_id", a.legID, "error", err)
		}
	}()
}

func (a *Actor) run() {
	defer close(a.done)
	defer a.manager.actorDone(a.key, a)
	defer a.cancel()

	if a.execute == nil {
		a.execute = a.executeNode
	}
	node := a.flow.StartNode()
	if node == nil {
		a.logger.Warn("flow has no start node", "call_id", a.key.ID, "flow_id", a.flow.ID)
		a.recordFlowCompleted("no_start")
		a.hangup("NORMAL_CLEARING")
		return
	}
	steps := 0
	fallbackUsed := false
	for node != nil {
		if steps >= maxFlowSteps {
			a.logger.Warn("flow exceeded max steps", "call_id", a.key.ID, "flow_id", a.flow.ID, "steps", steps)
			if fallback, ok := a.routeFallback(&fallbackUsed, "max_steps"); ok {
				node = fallback
				steps = 0
				continue
			}
			a.recordFlowCompleted("max_steps")
			a.hangup(a.failureCause(fallbackUsed))
			return
		}
		nodeStart := time.Now()
		result, stop := a.execute(node)
		elapsed := time.Since(nodeStart)
		a.recordNode(node, result, nodeStart)
		recordNodeMetric(a.domain, a.flow, node, result, elapsed)
		if stop {
			a.recordFlowCompleted("finished")
			return
		}
		next, ok := a.flow.Next(node, result)
		a.logger.Debug("flow node done",
			"call_id", a.key.ID,
			"flow_id", a.flow.ID,
			"node", node.ID,
			"runnable", node.Runnable,
			"result", result,
		)
		if !ok {
			a.logger.Warn("flow has no route", "call_id", a.key.ID, "flow_id", a.flow.ID, "node", node.ID, "result", result)
			if fallback, ok := a.routeFallback(&fallbackUsed, "no_route"); ok {
				node = fallback
				steps = 0
				continue
			}
			if fallbackUsed {
				a.recordFlowCompleted("fallback_failed")
			} else {
				a.recordFlowCompleted("no_route")
			}
			a.hangup(a.failureCause(fallbackUsed))
			return
		}
		node = next
		steps++
	}
	a.recordFlowCompleted("completed")
}

// routeFallback enters the flow-level fallback at most once. It returns false
// when there is no fallback or it was already used.
func (a *Actor) routeFallback(used *bool, reason string) (*Node, bool) {
	if used == nil || *used {
		return nil, false
	}
	fallback := a.flow.FallbackNode()
	if fallback == nil {
		return nil, false
	}
	*used = true
	a.logger.Info("flow fallback", "call_id", a.key.ID, "flow_id", a.flow.ID,
		"reason", reason, "node", fallback.ID)
	recordFlowFallbackMetric(a.domain, a.flow, reason)
	return fallback, true
}

func (a *Actor) failureCause(fallbackUsed bool) string {
	if fallbackUsed {
		return "FLOW_FALLBACK_FAILED"
	}
	return "NORMAL_CLEARING"
}

func (a *Actor) recordFlowCompleted(result string) {
	recordFlowCompletedMetric(a.domain, a.flow, result)
}

func (a *Actor) recordNode(node *Node, result string, start time.Time) {
	if a.sink == nil || node == nil {
		return
	}
	arguments, _ := json.Marshal(node.Arguments)
	a.sink.Enqueue(cdr.FlowRecord{
		Domain:       a.domain,
		Node:         a.key.Node,
		CallID:       a.key.ID,
		ExecID:       uuid.NewString(),
		FlowID:       a.flow.ID,
		FlowVersion:  a.flow.Version,
		FlowNodeID:   node.ID,
		Title:        node.Title,
		Runnable:     node.Runnable,
		Arguments:    string(arguments),
		Result:       result,
		StartedEpoch: start.Unix(),
		EndedEpoch:   time.Now().Unix(),
	})
}

func (a *Actor) executeNode(node *Node) (string, bool) {
	switch node.Runnable {
	case "start":
		return ResultSuccess, false
	case "playback":
		return a.playback(node)
	case "menu", "getdigit":
		return a.getDigits(node)
	case "condition":
		return a.condition(node)
	case "assignment":
		return a.assignment(node)
	case "sleep":
		return a.sleep(node)
	case "queue":
		return a.queueCall(node)
	case "transfer":
		return a.transfer(node)
	case "hangup":
		cause := argString(node.Arguments, "cause", "NORMAL_CLEARING")
		a.logger.Debug("flow hangup", "call_id", a.key.ID, "node", node.ID, "leg_id", a.legID, "cause", cause)
		a.hangup(cause)
		return ResultHangup, true
	default:
		a.logger.Warn("unknown flow runnable", "call_id", a.key.ID, "node", node.ID, "runnable", node.Runnable)
		return ResultError, false
	}
}

func (a *Actor) playback(node *Node) (string, bool) {
	sound := a.expand(argString(node.Arguments, "sound", ""))
	if sound == "" {
		a.logger.Warn("playback node missing sound", "call_id", a.key.ID, "node", node.ID)
		return ResultError, false
	}
	if err := validateSoundValue(sound); err != nil {
		a.logger.Warn("playback node invalid sound", "call_id", a.key.ID, "node", node.ID, "error", err)
		return ResultError, false
	}
	token, ok := a.setToken()
	if !ok {
		return ResultError, false
	}
	if err := a.client.Execute(a.ctx, a.legID, "playback", sound); err != nil {
		a.logger.Warn("playback command failed", "call_id", a.key.ID, "node", node.ID, "error", err)
		return ResultError, false
	}
	timeout := durationArg(node.Arguments, "timeout_seconds", defaultPlaybackTimeout)
	status := ""
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case <-a.stop:
			return ResultHangup, true
		case <-a.ctx.Done():
			return ResultHangup, true
		case <-timer.C:
			a.logger.Warn("playback node timeout", "call_id", a.key.ID, "node", node.ID)
			return ResultTimeout, false
		case msg := <-a.inbox:
			if msg.event == nil {
				continue
			}
			if isHangupEvent(msg.event) {
				return ResultHangup, true
			}
			if msg.event.Get("variable_cc_flow_exec") != token {
				continue
			}
			switch msg.event.Name() {
			case "PLAYBACK_STOP":
				status = msg.event.Get("Playback-Status")
			case "CHANNEL_EXECUTE_COMPLETE":
				if msg.event.Get("Application") != "playback" {
					continue
				}
				if status == "done" || status == "break" || msg.event.Get("Application-Response") == "FILE PLAYED" {
					return ResultSuccess, false
				}
				return ResultError, false
			}
		}
	}
}

func (a *Actor) getDigits(node *Node) (string, bool) {
	args, err := a.buildDigitArgs(node)
	if err != nil {
		a.logger.Warn("digit node invalid arguments", "call_id", a.key.ID, "node", node.ID, "error", err)
		return ResultError, false
	}
	token, ok := a.setToken()
	if !ok {
		return ResultError, false
	}
	if err := a.client.Execute(a.ctx, a.legID, "play_and_get_digits", args.String()); err != nil {
		a.logger.Warn("play_and_get_digits command failed", "call_id", a.key.ID, "node", node.ID, "error", err)
		return ResultError, false
	}
	timeout := durationArg(node.Arguments, "node_timeout_seconds", defaultDigitTimeout)
	if timeout <= 0 {
		timeout = defaultDigitTimeout
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case <-a.stop:
			return ResultHangup, true
		case <-a.ctx.Done():
			return ResultHangup, true
		case <-timer.C:
			a.logger.Warn("digit node timeout", "call_id", a.key.ID, "node", node.ID)
			return ResultTimeout, false
		case msg := <-a.inbox:
			if msg.event == nil {
				continue
			}
			if isHangupEvent(msg.event) {
				return ResultHangup, true
			}
			if msg.event.Get("variable_cc_flow_exec") != token {
				continue
			}
			if msg.event.Name() != "CHANNEL_EXECUTE_COMPLETE" || msg.event.Get("Application") != "play_and_get_digits" {
				continue
			}
			digits := msg.event.Get("variable_" + args.StoreVariable)
			if digits == "" {
				return ResultTimeout, false
			}
			a.vars[args.StoreVariable] = digits
			return digits, false
		}
	}
}

type digitArgs struct {
	Min               int
	Max               int
	Tries             int
	TimeoutMS         int
	DigitTimeoutMS    int
	Terminator        string
	Sound             string
	InvalidSound      string
	StoreVariable     string
	Regexp            string
	TransferOnFailure string
}

func (d digitArgs) String() string {
	return fmt.Sprintf("%d %d %d %d %s %s %s %s %s %d %s",
		d.Min, d.Max, d.Tries, d.TimeoutMS, d.Terminator, d.Sound,
		d.InvalidSound, d.StoreVariable, d.Regexp, d.DigitTimeoutMS,
		d.TransferOnFailure,
	)
}

// buildDigitArgs validates every positional argument before it reaches ESL.
// An empty or malformed value would shift the remaining arguments.
func (a *Actor) buildDigitArgs(node *Node) (digitArgs, error) {
	args := digitArgs{
		Min:               argInt(node.Arguments, "min", 1),
		Max:               argInt(node.Arguments, "max", 1),
		Tries:             argInt(node.Arguments, "tries", 1),
		TimeoutMS:         argInt(node.Arguments, "timeout_ms", 5000),
		DigitTimeoutMS:    argInt(node.Arguments, "digit_timeout_ms", 5000),
		Terminator:        strings.TrimSpace(argString(node.Arguments, "terminator", "#")),
		Sound:             strings.TrimSpace(a.expand(argString(node.Arguments, "sound", ""))),
		InvalidSound:      strings.TrimSpace(a.expand(argString(node.Arguments, "invalid_sound", "silence_stream://250"))),
		StoreVariable:     strings.TrimSpace(argString(node.Arguments, "store_variable", "result")),
		Regexp:            strings.TrimSpace(argString(node.Arguments, "regexp", `\d+`)),
		TransferOnFailure: strings.TrimSpace(argString(node.Arguments, "transfer_on_failure", "")),
	}
	if args.Sound == "" {
		return args, fmt.Errorf("sound is required")
	}
	if err := validateSoundValue(args.Sound); err != nil {
		return args, fmt.Errorf("sound %w", err)
	}
	if args.InvalidSound == "" {
		args.InvalidSound = "silence_stream://250"
	}
	if err := validateSoundValue(args.InvalidSound); err != nil {
		return args, fmt.Errorf("invalid_sound %w", err)
	}
	if args.StoreVariable == "" {
		args.StoreVariable = "result"
	}
	if err := validateVariableName(args.StoreVariable); err != nil {
		return args, fmt.Errorf("store_variable %w", err)
	}
	if args.Min < 1 || args.Min > 32 {
		return args, fmt.Errorf("min must be between 1 and 32")
	}
	if args.Max < 1 || args.Max > 32 {
		return args, fmt.Errorf("max must be between 1 and 32")
	}
	if args.Min > args.Max {
		return args, fmt.Errorf("min must not exceed max")
	}
	if args.Tries < 1 || args.Tries > 10 {
		return args, fmt.Errorf("tries must be between 1 and 10")
	}
	if args.TimeoutMS < 1000 || args.TimeoutMS > 60000 {
		return args, fmt.Errorf("timeout_ms must be between 1000 and 60000")
	}
	if args.DigitTimeoutMS < 1000 || args.DigitTimeoutMS > 60000 {
		return args, fmt.Errorf("digit_timeout_ms must be between 1000 and 60000")
	}
	if args.Terminator == "" {
		args.Terminator = "#"
	}
	if !terminatorPattern.MatchString(args.Terminator) {
		return args, fmt.Errorf("terminator must contain only digits, * and # (1-8 characters)")
	}
	if args.Regexp == "" {
		args.Regexp = `\d+`
	}
	if err := validateRegexpValue(args.Regexp); err != nil {
		return args, fmt.Errorf("regexp %w", err)
	}
	if args.TransferOnFailure != "" && !deviceTarget.MatchString(args.TransferOnFailure) {
		return args, fmt.Errorf("transfer_on_failure is not a valid device number")
	}
	return args, nil
}

func (a *Actor) condition(node *Node) (string, bool) {
	variable := argString(node.Arguments, "variable", "")
	value := a.vars[variable]
	if expected, ok := node.Arguments["equals"]; ok {
		if value == fmt.Sprint(expected) {
			return ResultSuccess, false
		}
		return ResultError, false
	}
	return ResultSuccess, false
}

func (a *Actor) assignment(node *Node) (string, bool) {
	variable := argString(node.Arguments, "variable", "")
	if variable == "" {
		return ResultError, false
	}
	a.vars[variable] = a.expand(argString(node.Arguments, "value", ""))
	return ResultSuccess, false
}

func (a *Actor) sleep(node *Node) (string, bool) {
	duration := durationArg(node.Arguments, "seconds", time.Duration(0))
	if duration <= 0 {
		return ResultSuccess, false
	}
	timer := time.NewTimer(duration)
	defer timer.Stop()
	for {
		select {
		case <-a.stop:
			return ResultHangup, true
		case <-a.ctx.Done():
			return ResultHangup, true
		case <-timer.C:
			return ResultSuccess, false
		case msg := <-a.inbox:
			// A long sleep must not let the actor inbox overflow. Drop events
			// that cannot affect the sleep; only this leg hanging up matters.
			if msg.event == nil {
				continue
			}
			if isHangupEvent(msg.event) && msg.event.UniqueID() == a.legID {
				return ResultHangup, true
			}
		}
	}
}

func (a *Actor) queueCall(node *Node) (string, bool) {
	if a.queue == nil {
		a.logger.Warn("queue node service unavailable", "call_id", a.key.ID, "node", node.ID)
		return ResultError, false
	}
	queueName := strings.TrimSpace(argString(node.Arguments, "queue_name", ""))
	if queueName == "" {
		a.logger.Warn("queue node missing queue", "call_id", a.key.ID, "node", node.ID)
		return ResultError, false
	}
	// Queue configuration (members, strategy, ring/retry timeouts) comes from
	// the domain-scoped repository. max_wait is only an optional per-flow
	// override for special cases.
	maxWait := durationArg(node.Arguments, "max_wait_seconds", 0)
	done := make(chan error, 1)
	handle, err := a.queue.Enqueue(a.ctx, acd.Request{
		CallKey:     a.key,
		CallerLegID: a.legID,
		Domain:      a.domain,
		QueueName:   queueName,
		MaxWait:     maxWait,
		OnDone: func(err error) {
			select {
			case done <- err:
			default:
			}
		},
	})
	if err != nil {
		if errors.Is(err, acd.ErrQueueFull) {
			// Admission control is expected under load; the ACD overflow
			// counter/metric already records it.
			a.logger.Debug("queue enqueue rejected: queue full", "call_id", a.key.ID, "node", node.ID,
				"queue_name", queueName)
		} else {
			a.logger.Warn("queue enqueue failed", "call_id", a.key.ID, "node", node.ID,
				"queue_name", queueName, "error", err)
		}
		switch {
		case errors.Is(err, acd.ErrQueueNotFound),
			errors.Is(err, acd.ErrQueueUnavailable),
			errors.Is(err, acd.ErrQueueFull):
			return ResultOverflow, false
		default:
			return ResultError, false
		}
	}
	wait := maxWait
	if wait <= 0 {
		wait = time.Hour
	}
	timer := time.NewTimer(wait + 5*time.Second)
	defer timer.Stop()
	for {
		select {
		case <-a.stop:
			handle.Cancel()
			return ResultHangup, true
		case <-a.ctx.Done():
			handle.Cancel()
			return ResultHangup, true
		case <-timer.C:
			handle.Cancel()
			a.logger.Warn("queue node timeout", "call_id", a.key.ID, "node", node.ID, "queue_name", queueName)
			return ResultTimeout, false
		case msg := <-a.inbox:
			// Queue media restarts continuously while the caller waits. Keep
			// draining call events so a long wait cannot overflow the actor
			// inbox; only hangup matters here.
			if msg.event == nil {
				continue
			}
			if isHangupEvent(msg.event) && msg.event.UniqueID() == a.legID {
				handle.Cancel()
				return ResultHangup, true
			}
		case err := <-done:
			switch {
			case err == nil:
				a.logger.Info("queue connected", "call_id", a.key.ID, "node", node.ID, "queue_name", queueName)
				return ResultSuccess, true
			case errors.Is(err, acd.ErrQueueTimeout):
				a.logger.Info("queue timed out", "call_id", a.key.ID, "node", node.ID, "queue_name", queueName)
				return ResultTimeout, false
			case errors.Is(err, acd.ErrQueueFull),
				errors.Is(err, acd.ErrQueueUnavailable),
				errors.Is(err, acd.ErrQueueNotFound):
				a.logger.Warn("queue overflow", "call_id", a.key.ID, "node", node.ID,
					"queue_name", queueName, "error", err)
				return ResultOverflow, false
			case errors.Is(err, acd.ErrQueueCanceled):
				return ResultHangup, true
			default:
				a.logger.Warn("queue failed", "call_id", a.key.ID, "node", node.ID,
					"queue_name", queueName, "error", err)
				return ResultError, false
			}
		}
	}
}

func (a *Actor) transfer(node *Node) (string, bool) {
	target := strings.TrimSpace(argString(node.Arguments, "target", ""))
	if target == "" {
		a.logger.Warn("transfer node missing target", "call_id", a.key.ID, "node", node.ID)
		return ResultError, false
	}
	mode := strings.ToLower(strings.TrimSpace(argString(node.Arguments, "transfer_mode", "")))
	if mode == "" {
		if deviceTargetPattern.MatchString(target) {
			mode = "device"
		} else {
			mode = "dialplan"
		}
	}
	switch mode {
	case "device":
		if a.connect == nil {
			a.logger.Warn("transfer node connect service unavailable", "call_id", a.key.ID, "node", node.ID)
			return ResultError, false
		}
		targetDomain := strings.TrimSpace(argString(node.Arguments, "target_domain", a.domain))
		result, err := a.connect.Connect(a.ctx, telephony.ConnectRequest{
			CallKey:            a.key,
			SourceLegID:        a.legID,
			TargetDomain:       targetDomain,
			TargetDeviceNumber: target,
			LegRole:            "callee",
		})
		if err != nil {
			a.logger.Warn("transfer connect failed", "call_id", a.key.ID, "node", node.ID,
				"target", target, "target_domain", targetDomain, "error", err)
			return ResultError, false
		}
		a.logger.Info("flow connect", "call_id", a.key.ID, "node", node.ID,
			"target", target, "target_domain", targetDomain, "connect_id", result.ConnectID)
		return ResultSuccess, true
	case "dialplan":
		contextName := strings.TrimSpace(argString(node.Arguments, "context", "default"))
		command := "uuid_transfer " + a.legID + " " + target
		if contextName != "" {
			command += " XML " + contextName
		}
		if _, err := a.client.API(a.ctx, command); err != nil {
			a.logger.Warn("transfer node failed", "call_id", a.key.ID, "node", node.ID, "target", target, "error", err)
			return ResultError, false
		}
		a.logger.Info("flow transfer", "call_id", a.key.ID, "node", node.ID, "target", target, "context", contextName)
		// The call continues in FreeSWITCH's dialplan; the flow must not hang up.
		return ResultSuccess, true
	default:
		a.logger.Warn("transfer node invalid mode", "call_id", a.key.ID, "node", node.ID, "mode", mode)
		return ResultError, false
	}
}

func (a *Actor) setToken() (string, bool) {
	if a.client == nil {
		return "", false
	}
	token := uuid.NewString()
	if _, err := a.client.API(a.ctx, "uuid_setvar "+a.legID+" cc_flow_exec "+token); err != nil {
		a.logger.Warn("set flow token failed", "call_id", a.key.ID, "leg_id", a.legID, "error", err)
		return "", false
	}
	return token, true
}

func (a *Actor) hangup(cause string) {
	cause = normalizeHangupCause(cause)
	if a.client == nil {
		return
	}
	if _, err := a.client.API(a.ctx, "uuid_kill "+a.legID+" "+cause); err != nil {
		a.logger.Warn("flow hangup failed", "call_id", a.key.ID, "leg_id", a.legID, "error", err)
		return
	}
	a.logger.Debug("flow hangup sent", "call_id", a.key.ID, "leg_id", a.legID, "cause", cause)
}

var hangupCausePattern = regexp.MustCompile(`^[A-Za-z0-9_]+$`)

func normalizeHangupCause(cause string) string {
	cause = strings.TrimSpace(cause)
	if cause == "" || !hangupCausePattern.MatchString(cause) {
		return "NORMAL_CLEARING"
	}
	return cause
}

var (
	variablePattern     = regexp.MustCompile(`\$\{([A-Za-z0-9_]+)\}`)
	deviceTargetPattern = regexp.MustCompile(`^[A-Za-z0-9_+*#.\-]{1,64}$`)
)

func (a *Actor) expand(value string) string {
	return variablePattern.ReplaceAllStringFunc(value, func(raw string) string {
		name := strings.TrimSuffix(strings.TrimPrefix(raw, "${"), "}")
		if v, ok := a.vars[name]; ok {
			return v
		}
		return raw
	})
}

func isHangupEvent(event *esl.Event) bool {
	switch event.Name() {
	case "CHANNEL_HANGUP_COMPLETE", "CHANNEL_DESTROY":
		return true
	default:
		return false
	}
}

func argString(args map[string]any, key, fallback string) string {
	if args == nil {
		return fallback
	}
	value, ok := args[key]
	if !ok || value == nil {
		return fallback
	}
	return fmt.Sprint(value)
}

func argInt(args map[string]any, key string, fallback int) int {
	value, ok := args[key]
	if !ok || value == nil {
		return fallback
	}
	switch v := value.(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	case string:
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return fallback
}

func durationArg(args map[string]any, key string, fallback time.Duration) time.Duration {
	value, ok := args[key]
	if !ok || value == nil {
		return fallback
	}
	switch v := value.(type) {
	case time.Duration:
		return v
	case int:
		return time.Duration(v) * time.Second
	case int64:
		return time.Duration(v) * time.Second
	case float64:
		return time.Duration(v * float64(time.Second))
	case string:
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
		if n, err := strconv.Atoi(v); err == nil {
			return time.Duration(n) * time.Second
		}
	}
	return fallback
}
