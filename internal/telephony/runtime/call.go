package runtime

import (
	"context"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/metrics"
)

type leg struct {
	id             string
	state          LegState
	direction      string
	domain         string
	deviceNumber   string
	legRole        string
	userID         uint64
	username       string
	trunkName      string
	gatewayName    string
	queueAttemptID string
	queueName      string
	recordingID    string
	primary        bool
	held           bool
	muted          bool
	forceClose     bool
	startedAt      time.Time
	answeredAt     time.Time
	bridgedAt      time.Time
	hangupAt       time.Time
	destroyedAt    time.Time
	hangupCause    string
}

// callState is plain state owned by Manager.mu. There is no per-call goroutine:
// every mutation happens inside one Manager state transaction.
type callState struct {
	key    CallKey
	logger *slog.Logger

	state       State
	caller      string
	callee      string
	domain      string
	direction   string
	createdAt   time.Time
	startedAt   time.Time
	answeredAt  time.Time
	bridgedAt   time.Time
	hangupAt    time.Time
	hangupCause string

	legs            map[string]*leg
	bridgePeers     map[string]string
	primaryID       string
	primaryExplicit bool
	primaryEnded    bool

	closeGrace  time.Duration
	maxDuration time.Duration
	maxTimer    *time.Timer
	timer       *time.Timer
	forcedClose bool
	forceReason string
	skipHangup  bool
	endReason   string
	closed      bool

	commandMu sync.Mutex
	onTimer   func()
}

// Call is a read/command handle for one call. It does not own mutable state;
// all reads and writes go through the Manager.
type Call struct {
	mgr       *Manager
	key       CallKey
	state     *callState
	commandMu *sync.Mutex
}

func (c *Call) Key() CallKey { return c.key }
func (c *Call) ID() string   { return c.key.ID }
func (c *Call) Node() string { return c.key.Node }
func (c *Call) CreatedAt() time.Time {
	if c == nil || c.state == nil {
		return time.Time{}
	}
	return c.state.createdAt
}

func (c *Call) Snapshot() CallInfo {
	if c == nil || c.mgr == nil || c.state == nil {
		return CallInfo{}
	}
	c.mgr.mu.Lock()
	defer c.mgr.mu.Unlock()
	return c.state.buildSnapshot()
}

func (c *Call) LockCommands() func() {
	if c == nil || c.commandMu == nil {
		return func() {}
	}
	c.commandMu.Lock()
	return c.commandMu.Unlock
}

func (c *Call) Command(ctx context.Context, fn func(context.Context, CallInfo) error) error {
	if c == nil || c.mgr == nil {
		return ErrCallNotFound
	}
	if fn == nil {
		return ErrInvalidArgument
	}
	c.commandMu.Lock()
	defer c.commandMu.Unlock()
	info := c.Snapshot()
	if info.State == StateEnded.String() {
		return ErrCallNotFound
	}
	return fn(ctx, info)
}

func (c *Call) SetHeld(legID string, held bool) error {
	if c == nil || c.mgr == nil {
		return ErrCallNotFound
	}
	c.commandMu.Lock()
	defer c.commandMu.Unlock()
	return c.SetHeldLocked(legID, held)
}

// SetHeldLocked is SetHeld for callers that already hold the per-call command
// lock (for example inside Call.Command).
func (c *Call) SetHeldLocked(legID string, held bool) error {
	if c == nil || c.mgr == nil {
		return ErrCallNotFound
	}
	return c.mgr.setHeld(c.key, legID, held)
}

func (c *Call) SetMuted(legID string, muted bool) error {
	if c == nil || c.mgr == nil {
		return ErrCallNotFound
	}
	c.commandMu.Lock()
	defer c.commandMu.Unlock()
	return c.SetMutedLocked(legID, muted)
}

// SetMutedLocked is SetMuted for callers that already hold the per-call
// command lock (for example inside Call.Command).
func (c *Call) SetMutedLocked(legID string, muted bool) error {
	if c == nil || c.mgr == nil {
		return ErrCallNotFound
	}
	return c.mgr.setMuted(c.key, legID, muted)
}

func (c *Call) SetRecording(legID, recordingID string) error {
	if c == nil || c.mgr == nil {
		return ErrCallNotFound
	}
	c.commandMu.Lock()
	defer c.commandMu.Unlock()
	return c.SetRecordingLocked(legID, recordingID)
}

// SetRecordingLocked is SetRecording for callers that already hold the
// per-call command lock.
func (c *Call) SetRecordingLocked(legID, recordingID string) error {
	if c == nil || c.mgr == nil {
		return ErrCallNotFound
	}
	return c.mgr.setRecording(c.key, legID, recordingID)
}

func (c *Call) ForceClose(reason string) {
	if c == nil || c.mgr == nil {
		return
	}
	c.commandMu.Lock()
	defer c.commandMu.Unlock()
	c.mgr.closeCall(c.key, reason, false, false)
}

func (c *Call) ForceCloseWithoutHangup(reason string) {
	if c == nil || c.mgr == nil {
		return
	}
	c.commandMu.Lock()
	defer c.commandMu.Unlock()
	c.mgr.closeCall(c.key, reason, true, false)
}

func newCallState(key CallKey, domain string, startedAt time.Time, logger *slog.Logger, closeGrace, maxDuration time.Duration) *callState {
	if startedAt.IsZero() {
		startedAt = time.Now()
	}
	if closeGrace <= 0 {
		closeGrace = 30 * time.Second
	}
	return &callState{
		key:         key,
		logger:      logger,
		state:       StateInitiated,
		domain:      NormalizeDomain(domain),
		createdAt:   time.Now(),
		startedAt:   startedAt,
		legs:        make(map[string]*leg),
		bridgePeers: make(map[string]string),
		closeGrace:  closeGrace,
		maxDuration: maxDuration,
	}
}

func (c *callState) startTimers(m *Manager) {
	if c.maxDuration > 0 {
		c.maxTimer = time.AfterFunc(c.maxDuration, func() {
			m.closeCall(c.key, "", false, true)
		})
	}
}

func (c *callState) handle(event *esl.Event) bool {
	if event == nil {
		return true
	}
	c.updateMeta(event)
	switch event.Name() {
	case "CHANNEL_CREATE":
		c.addLeg(event.UniqueID(), event, LegRinging)
	case "CHANNEL_ANSWER":
		c.addLeg(event.UniqueID(), event, LegAnswered)
		c.markAnswered(event.Timestamp())
	case "CHANNEL_BRIDGE":
		a, b, paired := bridgePair(event)
		for _, id := range bridgeLegs(event) {
			c.addLeg(id, event, LegBridged)
		}
		if paired {
			c.setBridge(a, b)
			if c.bridgedAt.IsZero() {
				c.bridgedAt = event.Timestamp()
				observeSetupDuration("bridge", c.domain, c.direction, c.answeredAt, c.bridgedAt)
			}
		}
	case "CHANNEL_UNBRIDGE":
		a, b, paired := bridgePair(event)
		for _, id := range bridgeLegs(event) {
			c.unbridgeLeg(id)
		}
		if paired {
			c.clearBridgePair(a, b)
		} else if id := event.UniqueID(); id != "" {
			c.clearBridgeFor(id)
		}
	case "CHANNEL_HANGUP_COMPLETE":
		c.addLeg(event.UniqueID(), event, LegEnded)
		if c.isPrimary(event.UniqueID()) {
			c.primaryEnded = true
			c.markHangup(event.Timestamp(), event.Get("Hangup-Cause"))
		}
		if c.isPrimary(event.UniqueID()) || c.allLegsEnded() {
			c.armCloseTimer()
		}
	case "CHANNEL_DESTROY":
		id := event.UniqueID()
		c.removeLeg(id, event.Timestamp(), event.Get("Hangup-Cause"))
		if c.isPrimary(id) {
			c.primaryEnded = true
			c.markHangup(event.Timestamp(), event.Get("Hangup-Cause"))
			c.armCloseTimer()
		}
		if c.activeLegCount() == 0 {
			return false
		}
	default:
		c.logger.Debug("call event", "call_id", c.key.ID, "event", event.Name(), "leg_id", event.UniqueID())
	}
	c.recomputeState()
	return true
}

func (c *callState) armCloseTimer() {
	if c.timer != nil {
		c.timer.Stop()
	}
	c.timer = time.AfterFunc(c.closeGrace, func() {
		// Manager is attached through the timer closure in Manager.applyEvent;
		// this field is set by Manager before the timer is armed.
		if c.onTimer != nil {
			c.onTimer()
		}
	})
}

// onTimer is set by Manager when the call is created. It is not part of the
// public state and is only called from the close-grace timer goroutine.
func (c *callState) setTimerCallback(fn func()) { c.onTimer = fn }

func (c *callState) addLeg(id string, event *esl.Event, state LegState) *leg {
	if id == "" {
		return nil
	}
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
		if l.deviceNumber == "" {
			l.deviceNumber = strings.TrimSpace(event.Get("variable_cc_device_number"))
		}
		if l.legRole == "" {
			l.legRole = strings.TrimSpace(event.Get("variable_cc_leg_role"))
		}
		if l.userID == 0 {
			if raw := strings.TrimSpace(event.Get("variable_cc_user_id")); raw != "" {
				if value, err := strconv.ParseUint(raw, 10, 64); err == nil {
					l.userID = value
				}
			}
		}
		if l.username == "" {
			l.username = strings.TrimSpace(event.Get("variable_cc_username"))
		}
		if l.trunkName == "" {
			l.trunkName = strings.TrimSpace(event.Get("variable_cc_trunk"))
		}
		if l.gatewayName == "" {
			l.gatewayName = strings.TrimSpace(event.Getter("variable_gateway_name", "variable_sip_gateway_name"))
		}
		if l.queueAttemptID == "" {
			l.queueAttemptID = strings.TrimSpace(event.Get("variable_cc_queue_attempt_id"))
		}
		if l.queueName == "" {
			l.queueName = strings.TrimSpace(event.Get("variable_cc_queue_name"))
		}
		if l.recordingID == "" {
			l.recordingID = strings.TrimSpace(event.Get("variable_cc_recording_id"))
		}
	}

	if l.state == LegEnded {
		return l
	}

	if !c.primaryEnded && !c.primaryExplicit && isTruthy(event.Get("variable_cc_primary_leg")) {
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
	if state == LegBridged && l.bridgedAt.IsZero() {
		l.bridgedAt = event.Timestamp()
	}
	if state == LegEnded {
		if l.hangupAt.IsZero() {
			l.hangupAt = event.Timestamp()
		}
		if l.hangupCause == "" {
			l.hangupCause = event.Get("Hangup-Cause")
		}
		l.held = false
		l.muted = false
		c.clearBridgeFor(id)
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

func (c *callState) refreshPrimaryFlags() {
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

// bridgePair returns the two legs carried by a bridge event. FreeSWITCH
// normally sets Bridge-A-Unique-ID and Bridge-B-Unique-ID; Unique-ID is used
// as a fallback only when one side is missing.
func bridgePair(event *esl.Event) (string, string, bool) {
	if event == nil {
		return "", "", false
	}
	a := strings.TrimSpace(event.Get("Bridge-A-Unique-ID"))
	b := strings.TrimSpace(event.Get("Bridge-B-Unique-ID"))
	uid := strings.TrimSpace(event.UniqueID())
	if a == "" {
		a = uid
	}
	if b == "" && uid != a {
		b = uid
	}
	if a == "" || b == "" || a == b {
		return "", "", false
	}
	return a, b, true
}

func (c *callState) setBridge(a, b string) {
	if a == "" || b == "" || a == b {
		return
	}
	legA, okA := c.legs[a]
	legB, okB := c.legs[b]
	if !okA || !okB || legA.state == LegEnded || legB.state == LegEnded {
		return
	}
	c.clearBridgeFor(a)
	c.clearBridgeFor(b)
	c.bridgePeers[a] = b
	c.bridgePeers[b] = a
}

func (c *callState) clearBridgeFor(id string) {
	if id == "" || c.bridgePeers == nil {
		return
	}
	peer := c.bridgePeers[id]
	if c.bridgePeers[id] == peer {
		delete(c.bridgePeers, id)
	}
	if peer != "" && c.bridgePeers[peer] == id {
		delete(c.bridgePeers, peer)
	}
}

func (c *callState) clearBridgePair(a, b string) {
	if a == "" || b == "" || c.bridgePeers == nil {
		return
	}
	if c.bridgePeers[a] == b {
		delete(c.bridgePeers, a)
	}
	if c.bridgePeers[b] == a {
		delete(c.bridgePeers, b)
	}
}

func (c *callState) unbridgeLeg(id string) {
	l, ok := c.legs[id]
	if !ok {
		return
	}
	if l.state == LegBridged {
		l.state = LegAnswered
	}
}

func (c *callState) removeLeg(id string, at time.Time, cause string) {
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
	l.held = false
	l.muted = false
	c.clearBridgeFor(id)
	if id == c.primaryID {
		c.primaryEnded = true
	}
}

func (c *callState) isPrimary(id string) bool { return id != "" && id == c.primaryID }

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

func legIsActive(l *leg) bool { return l.state != LegEnded }

func (c *callState) activeLegCount() int {
	count := 0
	for _, l := range c.legs {
		if legIsActive(l) {
			count++
		}
	}
	return count
}

func (c *callState) allLegsEnded() bool {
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

func (c *callState) recomputeState() {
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

func (c *callState) updateMeta(event *esl.Event) {
	if c.caller == "" {
		c.caller = event.Getter("Caller-Caller-ID-Number", "variable_effective_caller_id_number")
	}
	if c.callee == "" {
		c.callee = event.Getter("Caller-Destination-Number", "variable_destination_number")
	}
	if c.domain == "" {
		c.domain = BaseDomainFromEvent(event, "")
	}
	if business := strings.TrimSpace(event.Get("variable_cc_direction")); business != "" {
		c.direction = business
	} else if c.direction == "" {
		c.direction = event.Get("Call-Direction")
	}
	if c.startedAt.IsZero() {
		c.startedAt = event.Timestamp()
	}
}

func (c *callState) markAnswered(at time.Time) {
	if c.answeredAt.IsZero() {
		c.answeredAt = at
		observeSetupDuration("answer", c.domain, c.direction, c.startedAt, at)
	}
}

func observeSetupDuration(stage, domain, direction string, started, ended time.Time) {
	if started.IsZero() || ended.IsZero() {
		return
	}
	elapsed := ended.Sub(started)
	if elapsed < 0 {
		elapsed = 0
	}
	if domain == "" {
		domain = "unknown"
	}
	if direction == "" {
		direction = "unknown"
	}
	metrics.ObserveDuration("call_setup_duration_seconds", map[string]string{
		"stage":     stage,
		"domain":    domain,
		"direction": direction,
	}, elapsed)
}

func (c *callState) markHangup(at time.Time, cause string) {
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

func (c *callState) setHeld(id string, held bool) {
	if id == "" {
		return
	}
	if l, ok := c.legs[id]; ok {
		l.held = held
	}
}

func (c *callState) setMuted(id string, muted bool) {
	if id == "" {
		return
	}
	if l, ok := c.legs[id]; ok {
		l.muted = muted
	}
}

func (c *callState) setRecording(id, recordingID string) {
	if id == "" {
		return
	}
	if l, ok := c.legs[id]; ok {
		l.recordingID = strings.TrimSpace(recordingID)
	}
}

func (c *callState) closeState(reason string, skipHangup, forced bool) CallInfo {
	if c.closed {
		return c.buildSnapshot()
	}
	c.closed = true
	c.state = StateEnded
	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
	if c.maxTimer != nil {
		c.maxTimer.Stop()
		c.maxTimer = nil
	}
	now := time.Now()
	forceCause := "FORCED_CLOSE"
	if skipHangup {
		forceCause = "NODE_RECONNECT"
		if reason != "" {
			forceCause = strings.ToUpper(reason)
		}
	}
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
		l.forceClose = !skipHangup
		if l.hangupAt.IsZero() {
			l.hangupAt = now
		}
		if l.destroyedAt.IsZero() {
			l.destroyedAt = now
		}
		if l.hangupCause == "" {
			l.hangupCause = forceCause
		}
	}
	for _, l := range c.legs {
		l.held = false
		l.muted = false
	}
	c.bridgePeers = make(map[string]string)
	if remaining > 0 {
		if c.hangupCause == "" {
			c.hangupCause = forceCause
		}
		if !forced && !skipHangup && c.endReason != "shutdown" {
			c.endReason = "timeout"
		}
	}
	if reason != "" {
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
	return c.buildSnapshot()
}

func (c *callState) buildSnapshot() CallInfo {
	info := CallInfo{
		CallID:         c.key.ID,
		Node:           c.key.Node,
		State:          c.state.String(),
		Caller:         c.caller,
		Callee:         c.callee,
		Domain:         c.domain,
		Direction:      c.direction,
		LegCount:       int32(len(c.legs)),
		ActiveLegCount: int32(c.activeLegCount()),
		StartedAt:      c.startedAt,
		HangupCause:    c.hangupCause,
		EndReason:      c.endReason,
	}
	if !c.answeredAt.IsZero() {
		at := c.answeredAt
		info.AnsweredAt = &at
	}
	if !c.hangupAt.IsZero() {
		at := c.hangupAt
		info.HangupAt = &at
	}
	info.Legs = make([]LegInfo, 0, len(c.legs))
	for _, l := range c.legs {
		li := LegInfo{
			LegID:          l.id,
			State:          string(l.state),
			Direction:      l.direction,
			Domain:         l.domain,
			DeviceNumber:   l.deviceNumber,
			UserID:         l.userID,
			Username:       l.username,
			LegRole:        l.legRole,
			TrunkName:      l.trunkName,
			GatewayName:    l.gatewayName,
			QueueAttemptID: l.queueAttemptID,
			QueueName:      l.queueName,
			RecordingID:    l.recordingID,
			Primary:        l.primary,
			Held:           l.held,
			Muted:          l.muted,
			BridgedToLegID: c.bridgePeers[l.id],
			ForceClosed:    l.forceClose,
			StartedAt:      l.startedAt,
			HangupCause:    l.hangupCause,
		}
		if !l.answeredAt.IsZero() {
			at := l.answeredAt
			li.AnsweredAt = &at
		}
		if !l.bridgedAt.IsZero() {
			at := l.bridgedAt
			li.BridgedAt = &at
		}
		if !l.hangupAt.IsZero() {
			at := l.hangupAt
			li.HangupAt = &at
		}
		if !l.destroyedAt.IsZero() {
			at := l.destroyedAt
			li.DestroyedAt = &at
		}
		info.Legs = append(info.Legs, li)
	}
	sort.Slice(info.Legs, func(i, j int) bool {
		if info.Legs[i].StartedAt.Equal(info.Legs[j].StartedAt) {
			return info.Legs[i].LegID < info.Legs[j].LegID
		}
		return info.Legs[i].StartedAt.Before(info.Legs[j].StartedAt)
	})
	return info
}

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
	case "NODE_RECONNECT", "FS_RESTART":
		return "node_reconnect"
	case "ORPHAN_RECOVERY":
		return "orphan_recovery"
	default:
		return "failed"
	}
}
