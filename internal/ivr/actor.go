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
		inbox:   make(chan actorMessage, 128),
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
		a.logger.Warn("flow inbox full", "call_id", a.key.ID, "node", a.key.Node, "event", event.Name(), "leg", event.UniqueID())
		a.failAndHangup("FLOW_INBOX_FULL")
	}
}

func (a *Actor) failAndHangup(cause string) {
	a.Stop()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := a.client.Hangup(ctx, a.legID, cause); err != nil {
			a.logger.Warn("flow overflow hangup failed", "call_id", a.key.ID, "leg", a.legID, "error", err)
		}
	}()
}

func (a *Actor) run() {
	defer close(a.done)
	defer a.manager.actorDone(a.key, a)
	defer a.cancel()

	node := a.flow.StartNode()
	if node == nil {
		a.logger.Warn("flow has no start node", "call_id", a.key.ID, "flow_id", a.flow.ID)
		a.hangup("NORMAL_CLEARING")
		return
	}
	steps := 0
	for node != nil {
		if steps >= maxFlowSteps {
			a.logger.Warn("flow exceeded max steps", "call_id", a.key.ID, "flow_id", a.flow.ID, "steps", steps)
			a.hangup("NORMAL_CLEARING")
			return
		}
		nodeStart := time.Now()
		result, stop := a.executeNode(node)
		a.recordNode(node, result, nodeStart)
		if stop {
			return
		}
		next, ok := a.flow.Next(node, result)
		a.logger.Debug("flow node done",
			"call_id", a.key.ID,
			"flow_id", a.flow.ID,
			"node", node.ID,
			"runable", node.Runable,
			"result", result,
		)
		if !ok {
			a.logger.Warn("flow has no route", "call_id", a.key.ID, "flow_id", a.flow.ID, "node", node.ID, "result", result)
			a.hangup("NORMAL_CLEARING")
			return
		}
		node = next
		steps++
	}
}

func (a *Actor) recordNode(node *Node, result string, start time.Time) {
	if a.sink == nil || node == nil {
		return
	}
	arguments, _ := json.Marshal(node.Args)
	a.sink.Enqueue(cdr.FlowRecord{
		Domain:     a.domain,
		FSNode:     a.key.Node,
		CallUUID:   a.key.ID,
		NodeID:     node.ID,
		Name:       node.Title,
		Type:       node.Runable,
		Arguments:  string(arguments),
		Result:     result,
		StartEpoch: start.Unix(),
		EndEpoch:   time.Now().Unix(),
	})
}

func (a *Actor) executeNode(node *Node) (string, bool) {
	switch node.Runable {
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
		cause := argString(node.Args, "cause", "NORMAL_CLEARING")
		a.hangup(cause)
		return ResultHangup, true
	default:
		a.logger.Warn("unknown flow runable", "call_id", a.key.ID, "node", node.ID, "runable", node.Runable)
		return ResultError, false
	}
}

func (a *Actor) playback(node *Node) (string, bool) {
	sound := a.expand(argString(node.Args, "sound", ""))
	if sound == "" {
		a.logger.Warn("playback node missing sound", "call_id", a.key.ID, "node", node.ID)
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
	timeout := durationArg(node.Args, "timeout", defaultPlaybackTimeout)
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
	sound := a.expand(argString(node.Args, "sound", ""))
	if sound == "" {
		a.logger.Warn("digit node missing sound", "call_id", a.key.ID, "node", node.ID)
		return ResultError, false
	}
	storeVar := argString(node.Args, "store_variable", "result")
	args := fmt.Sprintf("%d %d %d %d %s %s %s %s %s %d %s",
		argInt(node.Args, "min", 1),
		argInt(node.Args, "max", 1),
		argInt(node.Args, "tries", 1),
		argInt(node.Args, "timeout", 5000),
		argString(node.Args, "terminator", "#"),
		sound,
		a.expand(argString(node.Args, "invalid_sound", "silence_stream://250")),
		storeVar,
		argString(node.Args, "regexp", `\d+`),
		argInt(node.Args, "digit_timeout", 5000),
		argString(node.Args, "transfer_on_failure", ""),
	)
	token, ok := a.setToken()
	if !ok {
		return ResultError, false
	}
	if err := a.client.Execute(a.ctx, a.legID, "play_and_get_digits", args); err != nil {
		a.logger.Warn("play_and_get_digits command failed", "call_id", a.key.ID, "node", node.ID, "error", err)
		return ResultError, false
	}
	timeout := durationArg(node.Args, "node_timeout", defaultDigitTimeout)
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
			digits := msg.event.Get("variable_" + storeVar)
			if digits == "" {
				return ResultTimeout, false
			}
			a.vars[storeVar] = digits
			return digits, false
		}
	}
}

func (a *Actor) condition(node *Node) (string, bool) {
	variable := argString(node.Args, "variable", "")
	value := a.vars[variable]
	if expected, ok := node.Args["equals"]; ok {
		if value == fmt.Sprint(expected) {
			return ResultSuccess, false
		}
		return ResultError, false
	}
	if expected, ok := node.Args["value"]; ok {
		if value == fmt.Sprint(expected) {
			return ResultSuccess, false
		}
		return ResultError, false
	}
	return ResultSuccess, false
}

func (a *Actor) assignment(node *Node) (string, bool) {
	variable := argString(node.Args, "variable", "")
	if variable == "" {
		return ResultError, false
	}
	a.vars[variable] = a.expand(argString(node.Args, "value", ""))
	return ResultSuccess, false
}

func (a *Actor) sleep(node *Node) (string, bool) {
	duration := durationArg(node.Args, "seconds", time.Duration(0))
	if duration <= 0 {
		return ResultSuccess, false
	}
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-a.stop:
		return ResultHangup, true
	case <-a.ctx.Done():
		return ResultHangup, true
	case <-timer.C:
		return ResultSuccess, false
	}
}

func (a *Actor) queueCall(node *Node) (string, bool) {
	if a.queue == nil {
		a.logger.Warn("queue node service unavailable", "call_id", a.key.ID, "node", node.ID)
		return ResultError, false
	}
	queueName := strings.TrimSpace(argString(node.Args, "queue", ""))
	if queueName == "" {
		a.logger.Warn("queue node missing queue", "call_id", a.key.ID, "node", node.ID)
		return ResultError, false
	}
	agents := argStrings(node.Args, "agents")
	if len(agents) == 0 {
		a.logger.Warn("queue node missing agents", "call_id", a.key.ID, "node", node.ID, "queue", queueName)
		return ResultError, false
	}
	strategy := acd.Strategy(argString(node.Args, "strategy", string(acd.StrategyLongestIdle)))
	maxWait := durationArg(node.Args, "max_wait", 120*time.Second)
	if maxWait <= 0 {
		maxWait = 120 * time.Second
	}
	ringTimeout := durationArg(node.Args, "ring_timeout", 30*time.Second)
	if ringTimeout <= 0 {
		ringTimeout = 30 * time.Second
	}
	done := make(chan error, 1)
	handle, err := a.queue.Enqueue(a.ctx, acd.Request{
		CallKey:     a.key,
		CallerLeg:   a.legID,
		Domain:      a.domain,
		Queue:       queueName,
		Agents:      agents,
		Strategy:    strategy,
		MaxWait:     maxWait,
		RingTimeout: ringTimeout,
		OnDone: func(err error) {
			select {
			case done <- err:
			default:
			}
		},
	})
	if err != nil {
		a.logger.Warn("queue enqueue failed", "call_id", a.key.ID, "node", node.ID,
			"queue", queueName, "error", err)
		return ResultError, false
	}
	timer := time.NewTimer(maxWait + 5*time.Second)
	defer timer.Stop()
	select {
	case <-a.stop:
		handle.Cancel()
		return ResultHangup, true
	case <-a.ctx.Done():
		handle.Cancel()
		return ResultHangup, true
	case <-timer.C:
		handle.Cancel()
		a.logger.Warn("queue node timeout", "call_id", a.key.ID, "node", node.ID, "queue", queueName)
		return ResultTimeout, false
	case err := <-done:
		switch {
		case err == nil:
			a.logger.Info("queue connected", "call_id", a.key.ID, "node", node.ID, "queue", queueName)
			return ResultSuccess, true
		case errors.Is(err, acd.ErrQueueTimeout):
			a.logger.Info("queue timed out", "call_id", a.key.ID, "node", node.ID, "queue", queueName)
			return ResultTimeout, false
		case errors.Is(err, acd.ErrQueueCanceled):
			return ResultHangup, true
		default:
			a.logger.Warn("queue failed", "call_id", a.key.ID, "node", node.ID,
				"queue", queueName, "error", err)
			return ResultError, false
		}
	}
}

func (a *Actor) transfer(node *Node) (string, bool) {
	target := strings.TrimSpace(argString(node.Args, "target", ""))
	if target == "" {
		a.logger.Warn("transfer node missing target", "call_id", a.key.ID, "node", node.ID)
		return ResultError, false
	}
	mode := strings.ToLower(strings.TrimSpace(argString(node.Args, "mode", "")))
	if mode == "" {
		if extensionTargetPattern.MatchString(target) {
			mode = "extension"
		} else {
			mode = "dialplan"
		}
	}
	switch mode {
	case "extension":
		if a.connect == nil {
			a.logger.Warn("transfer node connect service unavailable", "call_id", a.key.ID, "node", node.ID)
			return ResultError, false
		}
		targetDomain := strings.TrimSpace(argString(node.Args, "target_domain", a.domain))
		result, err := a.connect.Connect(a.ctx, telephony.ConnectRequest{
			CallKey:         a.key,
			SourceLeg:       a.legID,
			TargetDomain:    targetDomain,
			TargetExtension: target,
			Role:            "callee",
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
		contextName := strings.TrimSpace(argString(node.Args, "context", "default"))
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
	token := uuid.NewString()
	if _, err := a.client.API(a.ctx, "uuid_setvar "+a.legID+" cc_flow_exec "+token); err != nil {
		a.logger.Warn("set flow token failed", "call_id", a.key.ID, "leg", a.legID, "error", err)
		return "", false
	}
	return token, true
}

func (a *Actor) hangup(cause string) {
	if strings.TrimSpace(cause) == "" {
		cause = "NORMAL_CLEARING"
	}
	if err := a.client.Hangup(a.ctx, a.legID, cause); err != nil {
		a.logger.Warn("flow hangup failed", "call_id", a.key.ID, "leg", a.legID, "error", err)
	}
}

var (
	variablePattern        = regexp.MustCompile(`\$\{([A-Za-z0-9_]+)\}`)
	extensionTargetPattern = regexp.MustCompile(`^[A-Za-z0-9_+*#.\-]{1,64}$`)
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

func argStrings(args map[string]any, key string) []string {
	value, ok := args[key]
	if !ok || value == nil {
		return nil
	}
	switch v := value.(type) {
	case []string:
		return v
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if item != nil {
				out = append(out, fmt.Sprint(item))
			}
		}
		return out
	case string:
		parts := strings.Split(v, ",")
		out := make([]string, 0, len(parts))
		for _, part := range parts {
			if part = strings.TrimSpace(part); part != "" {
				out = append(out, part)
			}
		}
		return out
	default:
		return nil
	}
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
