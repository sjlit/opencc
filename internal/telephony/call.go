package telephony

import (
	"context"
	"errors"
	"log/slog"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/metrics"
)

// ErrInboxFull is returned when a Call cannot keep up with its event stream.
// Dropping the event is intentional: blocking here would stall the manager and
// every other call on the node.
var ErrInboxFull = errors.New("call inbox is full")

type State int32

const (
	StateInitiated State = iota
	StateRinging
	StateAnswered
	StateBridged
	StateEnding
	StateEnded
)

func (s State) String() string {
	switch s {
	case StateInitiated:
		return "initiated"
	case StateRinging:
		return "ringing"
	case StateAnswered:
		return "answered"
	case StateBridged:
		return "bridged"
	case StateEnding:
		return "ending"
	case StateEnded:
		return "ended"
	default:
		return "unknown"
	}
}

type LegState string

const (
	LegNew      LegState = "new"
	LegRinging  LegState = "ringing"
	LegAnswered LegState = "answered"
	LegBridged  LegState = "bridged"
	LegEnded    LegState = "ended"
)

// CallKey identifies a call within one FreeSWITCH node. cc_call_id is chosen by
// the dialplan and is not guaranteed to be unique across nodes.
type CallKey struct {
	Node string
	ID   string
}

// LegKey identifies a FreeSWITCH channel. The node is part of the key because
// channel UUIDs are only guaranteed to be unique within one FreeSWITCH node.
type LegKey struct {
	Node string
	ID   string
}

// CallSink receives immutable call snapshots. Implementations must not block:
// they are called from the call actor goroutine.
type CallSink interface {
	CallUpdated(info CallInfo)
	CallClosed(info CallInfo)
}

type LegInfo struct {
	ID          string     `json:"id"`
	State       string     `json:"state"`
	Direction   string     `json:"direction,omitempty"`
	Domain      string     `json:"domain,omitempty"`
	Extension   string     `json:"extension,omitempty"`
	Role        string     `json:"role,omitempty"`
	Primary     bool       `json:"primary,omitempty"`
	Held        bool       `json:"held,omitempty"`
	ForceClose  bool       `json:"force_close,omitempty"`
	StartedAt   time.Time  `json:"started_at"`
	AnsweredAt  *time.Time `json:"answered_at,omitempty"`
	HangupAt    *time.Time `json:"hangup_at,omitempty"`
	DestroyedAt *time.Time `json:"destroyed_at,omitempty"`
	HangupCause string     `json:"hangup_cause,omitempty"`
}

// CallInfo is an immutable point-in-time snapshot of a Call.
type CallInfo struct {
	ID          string     `json:"id"`
	Node        string     `json:"node"`
	State       string     `json:"state"`
	Caller      string     `json:"caller"`
	Callee      string     `json:"callee"`
	Domain      string     `json:"domain"`
	Direction   string     `json:"direction"`
	Legs        int32      `json:"legs"`
	ActiveLegs  int32      `json:"active_legs"`
	LegDetails  []LegInfo  `json:"leg_details,omitempty"`
	StartedAt   time.Time  `json:"started_at"`
	AnsweredAt  *time.Time `json:"answered_at,omitempty"`
	HangupAt    *time.Time `json:"hangup_at,omitempty"`
	HangupCause string     `json:"hangup_cause,omitempty"`
	EndReason   string     `json:"end_reason,omitempty"`
}

// HasBridgedLeg reports whether legID is in the bridged state in this
// snapshot. It is used to confirm that this specific connect target reached
// bridge, rather than relying on the whole Call being bridged.
func (info CallInfo) HasBridgedLeg(legID string) bool {
	if legID == "" {
		return false
	}
	for i := range info.LegDetails {
		if info.LegDetails[i].ID == legID {
			return info.LegDetails[i].State == string(LegBridged)
		}
	}
	return false
}

type leg struct {
	id          string
	state       LegState
	direction   string
	domain      string
	extension   string
	role        string
	primary     bool
	held        bool
	forceClose  bool
	startedAt   time.Time
	answeredAt  time.Time
	hangupAt    time.Time
	destroyedAt time.Time
	hangupCause string
}

// Call is a per-call state machine. All mutable fields are owned by the run
// goroutine; readers only see the atomic CallInfo snapshot.
type Call struct {
	key    CallKey
	logger *slog.Logger

	inbox       chan *esl.Event
	closeSignal chan struct{}
	ctx         context.Context
	cancel      context.CancelFunc

	state       State
	caller      string
	callee      string
	domain      string
	direction   string
	startedAt   time.Time
	answeredAt  time.Time
	hangupAt    time.Time
	hangupCause string

	legs            map[string]*leg
	primaryID       string
	primaryExplicit bool
	primaryEnded    bool

	snapshot atomic.Pointer[CallInfo]

	closeGrace  time.Duration
	maxDuration time.Duration
	maxTimer    *time.Timer
	forcedClose atomic.Bool
	forceReason atomic.Value
	forceOnce   sync.Once
	endReason   string

	closeOnce sync.Once
	onClose   func(*Call, CallInfo)
	sink      CallSink
	timer     *time.Timer

	// commandMu serializes external control commands (hangup/transfer/hold)
	// for this call. Call actor events are not blocked by it.
	commandMu sync.Mutex
}

func newCall(ctx context.Context, key CallKey, domain string, startedAt time.Time, logger *slog.Logger, onClose func(*Call, CallInfo), sink CallSink, closeGrace, maxDuration time.Duration) *Call {
	if startedAt.IsZero() {
		startedAt = time.Now()
	}
	if closeGrace <= 0 {
		closeGrace = 30 * time.Second
	}
	callCtx, cancel := context.WithCancel(ctx)
	c := &Call{
		key:         key,
		logger:      logger,
		inbox:       make(chan *esl.Event, 64),
		closeSignal: make(chan struct{}, 1),
		ctx:         callCtx,
		cancel:      cancel,
		state:       StateInitiated,
		domain:      NormalizeDomain(domain),
		startedAt:   startedAt,
		legs:        make(map[string]*leg),
		closeGrace:  closeGrace,
		maxDuration: maxDuration,
		onClose:     onClose,
		sink:        sink,
	}
	c.publishSnapshot()
	return c
}

func (c *Call) start() {
	if c.maxDuration > 0 {
		c.maxTimer = time.AfterFunc(c.maxDuration, func() {
			c.forcedClose.Store(true)
			c.signalClose()
		})
	}
	go c.run()
}

func (c *Call) signalClose() {
	select {
	case c.closeSignal <- struct{}{}:
	default:
	}
}

// ForceClose asks the actor to close immediately and records a stable reason.
// It is used when a lifecycle event could not be enqueued (for example, an
// overflowing inbox) so the call does not linger until reconciliation.
func (c *Call) ForceClose(reason string) {
	if reason != "" {
		c.forceReason.Store(reason)
	}
	c.forceOnce.Do(func() {
		metrics.Counter("call_force_closed_total", map[string]string{"reason": reason}).Add(1)
	})
	c.signalClose()
}

func (c *Call) Key() CallKey { return c.key }
func (c *Call) ID() string   { return c.key.ID }
func (c *Call) Node() string { return c.key.Node }

// LockCommands serializes control commands for this call and returns the
// unlock function. Callers must re-read Snapshot after acquiring the lock and
// must not call LockCommands recursively.
func (c *Call) LockCommands() func() {
	c.commandMu.Lock()
	return c.commandMu.Unlock
}

// SetHeld applies a hold state change through the actor mailbox. It uses a
// private event name so it cannot be confused with FreeSWITCH CHANNEL_HOLD
// events, which are not reliable for distinguishing hold from unhold.
func (c *Call) SetHeld(legID string, held bool) error {
	event := esl.NewEvent()
	event.Node = c.key.Node
	event.Set("Event-Name", "CC_SET_HELD")
	event.Set("Unique-ID", legID)
	if held {
		event.Set("Held", "true")
	} else {
		event.Set("Held", "false")
	}
	return c.Send(event)
}

func (c *Call) Send(event *esl.Event) error {
	select {
	case <-c.ctx.Done():
		return c.ctx.Err()
	default:
	}
	select {
	case c.inbox <- event:
		return nil
	case <-c.ctx.Done():
		return c.ctx.Err()
	default:
		return ErrInboxFull
	}
}

func (c *Call) run() {
	defer c.close()
	defer recoverCall(c.logger, c.id())
	for {
		select {
		case <-c.ctx.Done():
			c.endReason = "shutdown"
			return
		case <-c.closeSignal:
			return
		case event := <-c.inbox:
			if !c.handle(event) {
				return
			}
		}
	}
}

func (c *Call) id() string { return c.key.ID }

// recoverCall keeps a panic in one call actor from terminating the process.
// The deferred c.close in run still executes after this handler.
func recoverCall(logger *slog.Logger, callID string) {
	if value := recover(); value != nil {
		logger.Error("call actor panic",
			"call_id", callID,
			"panic", value,
			"stack", string(debug.Stack()),
		)
	}
}

func (c *Call) handle(event *esl.Event) bool {
	if event == nil {
		return true
	}
	switch event.Name() {
	case "CHANNEL_CREATE":
		c.addLeg(event.UniqueID(), event, LegRinging)
		c.updateMeta(event)
	case "CHANNEL_ANSWER":
		c.addLeg(event.UniqueID(), event, LegAnswered)
		c.markAnswered(event.Timestamp())
		c.updateMeta(event)
	case "CHANNEL_BRIDGE":
		for _, id := range bridgeLegs(event) {
			c.addLeg(id, event, LegBridged)
		}
	case "CHANNEL_UNBRIDGE":
		for _, id := range bridgeLegs(event) {
			c.unbridgeLeg(id)
		}
	case "CHANNEL_HANGUP_COMPLETE":
		c.addLeg(event.UniqueID(), event, LegEnded)
		if c.isPrimary(event.UniqueID()) {
			c.primaryEnded = true
			c.markHangup(event.Timestamp(), event.Get("Hangup-Cause"))
		}
		if c.isPrimary(event.UniqueID()) || c.allLegsEnded() {
			c.armCloseTimer(c.closeGrace)
		}
	case "CC_SET_HELD":
		c.setHeld(event.UniqueID(), isTruthy(event.Get("Held")))
	case "CHANNEL_DESTROY":
		id := event.UniqueID()
		c.removeLeg(id, event.Timestamp(), event.Get("Hangup-Cause"))
		if c.isPrimary(id) {
			c.primaryEnded = true
			c.markHangup(event.Timestamp(), event.Get("Hangup-Cause"))
			c.armCloseTimer(c.closeGrace)
		}
		if c.activeLegCount() == 0 {
			return false
		}
	default:
		c.logger.Debug("call event", "call_id", c.id(), "event", event.Name(), "leg", event.UniqueID())
	}
	c.recomputeState()
	c.publishSnapshot()
	return true
}

func (c *Call) addLeg(id string, event *esl.Event, state LegState) *leg {
	if id == "" {
		return nil
	}
	// A CHANNEL_BRIDGE event carries the metadata of the leg that triggered
	// it. Do not copy that leg's extension/role/domain onto the other leg.
	self := event.UniqueID() == id
	l, ok := c.legs[id]
	if !ok {
		l = &leg{
			id:        id,
			state:     LegNew,
			domain:    c.domain,
			startedAt: event.Timestamp(),
		}
		if self {
			l.direction = event.Get("Call-Direction")
			l.domain = DomainFromEvent(event, c.domain)
		}
		c.legs[id] = l
	}
	if self {
		if l.direction == "" {
			l.direction = event.Get("Call-Direction")
		}
		if domain := DomainFromEvent(event, ""); domain != "" {
			l.domain = domain
		}
		if l.domain == "" {
			l.domain = c.domain
		}
		if l.extension == "" {
			l.extension = strings.TrimSpace(event.Get("variable_cc_extension"))
		}
		if l.role == "" {
			l.role = strings.TrimSpace(event.Get("variable_cc_role"))
		}
	}

	if l.state == LegEnded {
		return l
	}

	if !c.primaryEnded && !c.primaryExplicit && isTruthy(event.Get("variable_cc_primary")) {
		c.primaryID = id
		c.primaryExplicit = true
		c.refreshPrimaryFlags()
	} else if c.primaryID == "" {
		c.primaryID = id
		c.refreshPrimaryFlags()
	}
	if legStateRank(state) >= legStateRank(l.state) {
		l.state = state
	}
	if state == LegAnswered || state == LegBridged {
		if l.answeredAt.IsZero() {
			l.answeredAt = event.Timestamp()
		}
	}
	if state == LegEnded {
		if l.hangupAt.IsZero() {
			l.hangupAt = event.Timestamp()
		}
		if l.hangupCause == "" {
			l.hangupCause = event.Get("Hangup-Cause")
		}
	}
	return l
}

func isTruthy(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func (c *Call) refreshPrimaryFlags() {
	for id, l := range c.legs {
		l.primary = id == c.primaryID
	}
}

func bridgeLegs(event *esl.Event) []string {
	ids := make([]string, 0, 3)
	for _, id := range []string{
		event.UniqueID(),
		event.Get("Bridge-A-Unique-ID"),
		event.Get("Bridge-B-Unique-ID"),
	} {
		if id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

func (c *Call) unbridgeLeg(id string) {
	l, ok := c.legs[id]
	if !ok {
		return
	}
	if l.state == LegBridged {
		l.state = LegAnswered
	}
}

func (c *Call) removeLeg(id string, at time.Time, cause string) {
	if id == "" {
		return
	}
	l, ok := c.legs[id]
	if !ok {
		return
	}
	l.state = LegEnded
	if l.hangupAt.IsZero() {
		l.hangupAt = at
	}
	if l.destroyedAt.IsZero() {
		l.destroyedAt = at
	}
	if l.hangupCause == "" {
		l.hangupCause = cause
	}
	if id == c.primaryID {
		c.primaryEnded = true
	}
}

func (c *Call) isPrimary(id string) bool {
	return id != "" && id == c.primaryID
}

func legStateRank(state LegState) int {
	switch state {
	case LegNew:
		return 0
	case LegRinging:
		return 1
	case LegAnswered:
		return 2
	case LegBridged:
		return 3
	case LegEnded:
		return 4
	default:
		return -1
	}
}

func legIsActive(l *leg) bool {
	return l.state != LegEnded
}

func (c *Call) activeLegCount() int {
	count := 0
	for _, l := range c.legs {
		if legIsActive(l) {
			count++
		}
	}
	return count
}

func (c *Call) allLegsEnded() bool {
	if len(c.legs) == 0 {
		return true
	}
	for _, l := range c.legs {
		if legIsActive(l) {
			return false
		}
	}
	return true
}

func (c *Call) recomputeState() {
	if c.primaryEnded {
		c.state = StateEnding
		return
	}

	best := StateInitiated
	active := false
	for _, l := range c.legs {
		switch l.state {
		case LegBridged:
			active = true
			if best < StateBridged {
				best = StateBridged
			}
		case LegAnswered:
			active = true
			if best < StateAnswered {
				best = StateAnswered
			}
		case LegRinging, LegNew:
			active = true
			if best < StateRinging {
				best = StateRinging
			}
		}
	}
	if !active && len(c.legs) > 0 {
		best = StateEnding
	}
	c.state = best
}

func (c *Call) updateMeta(event *esl.Event) {
	if c.caller == "" {
		c.caller = event.Getter("Caller-Caller-ID-Number", "variable_effective_caller_id_number")
	}
	if c.callee == "" {
		c.callee = event.Getter("Caller-Destination-Number", "variable_destination_number")
	}
	if c.domain == "" {
		c.domain = BaseDomainFromEvent(event, "")
	}
	if c.direction == "" {
		c.direction = event.Get("Call-Direction")
	}
	if c.startedAt.IsZero() {
		c.startedAt = event.Timestamp()
	}
}

func (c *Call) markAnswered(at time.Time) {
	if c.answeredAt.IsZero() {
		c.answeredAt = at
	}
}

func (c *Call) markHangup(at time.Time, cause string) {
	if c.hangupAt.IsZero() {
		c.hangupAt = at
	}
	if cause == "" {
		return
	}
	if c.hangupCause == "" {
		c.hangupCause = cause
	}
	if c.endReason == "" || c.endReason == "normal" {
		c.endReason = normalizeEndReason(cause)
	}
}

func (c *Call) setHeld(id string, held bool) {
	if id == "" {
		return
	}
	l, ok := c.legs[id]
	if !ok {
		return
	}
	l.held = held
}

func (c *Call) armCloseTimer(d time.Duration) {
	if c.timer != nil {
		c.timer.Stop()
	}
	c.timer = time.AfterFunc(d, c.signalClose)
}

func (c *Call) close() {
	c.closeOnce.Do(func() {
		c.state = StateEnded
		if c.timer != nil {
			c.timer.Stop()
		}
		if c.maxTimer != nil {
			c.maxTimer.Stop()
		}

		now := time.Now()
		forced := c.forcedClose.Load()
		if forced {
			c.endReason = "max_duration"
			if c.hangupCause == "" {
				c.hangupCause = "MAX_LIFETIME"
			}
		}

		remaining := 0
		for _, l := range c.legs {
			if !legIsActive(l) {
				continue
			}
			remaining++
			l.state = LegEnded
			l.forceClose = true
			if l.hangupAt.IsZero() {
				l.hangupAt = now
			}
			if l.destroyedAt.IsZero() {
				l.destroyedAt = now
			}
			if l.hangupCause == "" {
				l.hangupCause = "FORCED_CLOSE"
			}
		}
		if remaining > 0 {
			if c.hangupCause == "" {
				c.hangupCause = "FORCED_CLOSE"
			}
			// A graceful close with live legs is a forced timeout. Shutdown
			// and max-duration keep their explicit reasons.
			if !forced && c.endReason != "shutdown" {
				c.endReason = "timeout"
			}
		}
		if reason, ok := c.forceReason.Load().(string); ok && reason != "" {
			c.endReason = reason
			if c.hangupCause == "" {
				c.hangupCause = "FORCED_CLOSE"
			}
		}
		if c.hangupCause == "" {
			for _, l := range c.legs {
				if l.hangupCause != "" {
					c.hangupCause = l.hangupCause
					break
				}
			}
		}
		if c.endReason == "" {
			c.endReason = normalizeEndReason(c.hangupCause)
		}
		if c.endReason == "" {
			c.endReason = "normal"
		}
		if c.hangupAt.IsZero() {
			c.hangupAt = now
		}
		c.cancel()
		info := c.buildSnapshot()
		c.snapshot.Store(info)
		if c.sink != nil {
			c.sink.CallClosed(*info)
		}
		if c.onClose != nil {
			c.onClose(c, *info)
		}
		c.logger.Debug("call closed",
			"call_id", c.id(), "node", c.key.Node, "legs", len(c.legs), "reason", c.endReason)
	})
}

func (c *Call) publishSnapshot() {
	info := c.buildSnapshot()
	c.snapshot.Store(info)
	if c.sink != nil {
		c.sink.CallUpdated(*info)
	}
}

func (c *Call) buildSnapshot() *CallInfo {
	info := &CallInfo{
		ID:          c.key.ID,
		Node:        c.key.Node,
		State:       c.state.String(),
		Caller:      c.caller,
		Callee:      c.callee,
		Domain:      c.domain,
		Direction:   c.direction,
		Legs:        int32(len(c.legs)),
		ActiveLegs:  int32(c.activeLegCount()),
		StartedAt:   c.startedAt,
		HangupCause: c.hangupCause,
		EndReason:   c.endReason,
	}
	if !c.answeredAt.IsZero() {
		at := c.answeredAt
		info.AnsweredAt = &at
	}
	if !c.hangupAt.IsZero() {
		at := c.hangupAt
		info.HangupAt = &at
	}

	info.LegDetails = make([]LegInfo, 0, len(c.legs))
	for _, l := range c.legs {
		li := LegInfo{
			ID:          l.id,
			State:       string(l.state),
			Direction:   l.direction,
			Domain:      l.domain,
			Extension:   l.extension,
			Role:        l.role,
			Primary:     l.primary,
			Held:        l.held,
			ForceClose:  l.forceClose,
			StartedAt:   l.startedAt,
			HangupCause: l.hangupCause,
		}
		if !l.answeredAt.IsZero() {
			at := l.answeredAt
			li.AnsweredAt = &at
		}
		if !l.hangupAt.IsZero() {
			at := l.hangupAt
			li.HangupAt = &at
		}
		if !l.destroyedAt.IsZero() {
			at := l.destroyedAt
			li.DestroyedAt = &at
		}
		info.LegDetails = append(info.LegDetails, li)
	}
	sort.Slice(info.LegDetails, func(i, j int) bool {
		if info.LegDetails[i].StartedAt.Equal(info.LegDetails[j].StartedAt) {
			return info.LegDetails[i].ID < info.LegDetails[j].ID
		}
		return info.LegDetails[i].StartedAt.Before(info.LegDetails[j].StartedAt)
	})
	return info
}

// Snapshot returns a consistent read-only view of the call. The returned
// LegDetails slice is copied so callers cannot mutate the stored snapshot.
func (c *Call) Snapshot() CallInfo {
	info := c.snapshot.Load()
	if info == nil {
		return CallInfo{ID: c.key.ID, Node: c.key.Node}
	}
	out := *info
	out.LegDetails = append([]LegInfo(nil), info.LegDetails...)
	return out
}

// normalizeEndReason maps a FreeSWITCH hangup cause to the small, stable set
// exposed by the API and CDR. The raw cause remains available as hangup_cause.
func normalizeEndReason(cause string) string {
	switch strings.ToUpper(strings.TrimSpace(cause)) {
	case "":
		return ""
	case "NORMAL_CLEARING", "NORMAL_RELEASE", "NORMAL_UNSPECIFIED", "MANAGER_REQUEST":
		return "normal"
	case "USER_BUSY", "CALL_REJECTED":
		return "busy"
	case "NO_ANSWER", "NO_USER_RESPONSE":
		return "no_answer"
	case "ORIGINATOR_CANCEL", "CALL_CANCELED":
		return "canceled"
	case "ALLOTTED_TIMEOUT", "RECOVERY_ON_TIMER_EXPIRE":
		return "timeout"
	default:
		return "failed"
	}
}
