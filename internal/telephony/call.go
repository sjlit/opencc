package telephony

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sjlit/opencc/internal/esl"
)

type State int32

const (
	StateNew State = iota
	StateRinging
	StateAnswered
	StateBridged
	StateHangup
	StateClosed
)

func (s State) String() string {
	switch s {
	case StateNew:
		return "new"
	case StateRinging:
		return "ringing"
	case StateAnswered:
		return "answered"
	case StateBridged:
		return "bridged"
	case StateHangup:
		return "hangup"
	case StateClosed:
		return "closed"
	default:
		return "unknown"
	}
}

type LegState string

const (
	LegCreated  LegState = "created"
	LegRinging  LegState = "ringing"
	LegAnswered LegState = "answered"
	LegBridged  LegState = "bridged"
	LegHangup   LegState = "hangup"
	LegDestroy  LegState = "destroyed"
)

type LegInfo struct {
	ID         string     `json:"id"`
	State      string     `json:"state"`
	Direction  string     `json:"direction,omitempty"`
	Primary    bool       `json:"primary,omitempty"`
	StartedAt  time.Time  `json:"started_at"`
	AnsweredAt *time.Time `json:"answered_at,omitempty"`
	HangupAt   *time.Time `json:"hangup_at,omitempty"`
}

type CallInfo struct {
	ID         string     `json:"id"`
	State      string     `json:"state"`
	Caller     string     `json:"caller"`
	Callee     string     `json:"callee"`
	Domain     string     `json:"domain"`
	Direction  string     `json:"direction"`
	Legs       int32      `json:"legs"`
	LegDetails []LegInfo  `json:"leg_details,omitempty"`
	StartedAt  time.Time  `json:"started_at"`
	AnsweredAt *time.Time `json:"answered_at,omitempty"`
	HangupAt   *time.Time `json:"hangup_at,omitempty"`
}

type leg struct {
	id         string
	state      LegState
	direction  string
	primary    bool
	startedAt  time.Time
	answeredAt time.Time
	hangupAt   time.Time
}

type Call struct {
	id     string
	logger *slog.Logger

	inbox       chan *esl.Event
	closeSignal chan struct{}
	ctx         context.Context
	cancel      context.CancelFunc

	state    atomic.Int32
	legTotal atomic.Int32

	metaMutex  sync.RWMutex
	caller     string
	callee     string
	domain     string
	direction  string
	startedAt  time.Time
	answeredAt time.Time
	hangupAt   time.Time

	legsMutex    sync.RWMutex
	legs         map[string]*leg
	knownLegs    map[string]struct{}
	primaryID    string
	primaryEnded bool

	closeOnce sync.Once
	onClose   func(*Call, []string)
	timerMu   sync.Mutex
	timer     *time.Timer
}

func newCall(ctx context.Context, id string, logger *slog.Logger, onClose func(*Call, []string)) *Call {
	callCtx, cancel := context.WithCancel(ctx)
	c := &Call{
		id:          id,
		logger:      logger,
		inbox:       make(chan *esl.Event, 64),
		closeSignal: make(chan struct{}, 1),
		ctx:         callCtx,
		cancel:      cancel,
		legs:        make(map[string]*leg),
		knownLegs:   make(map[string]struct{}),
		onClose:     onClose,
	}
	c.state.Store(int32(StateNew))
	go c.run()
	return c
}

func (c *Call) ID() string { return c.id }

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
	}
}

func (c *Call) run() {
	defer c.close()
	for {
		select {
		case <-c.ctx.Done():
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
		c.addLeg(event.UniqueID(), event, LegHangup)
		if c.isPrimary(event.UniqueID()) {
			c.markPrimaryEnded()
			c.markHangup(event.Timestamp())
		}
		if c.isPrimary(event.UniqueID()) || c.allLegsEnded() {
			c.armCloseTimer(30 * time.Second)
		}
	case "CHANNEL_DESTROY":
		c.removeLeg(event.UniqueID())
		if c.isPrimary(event.UniqueID()) {
			c.markHangup(event.Timestamp())
			c.armCloseTimer(30 * time.Second)
		}
		if c.legCount() == 0 {
			return false
		}
	default:
		c.logger.Debug("call event", "call_id", c.id, "event", event.Name(), "leg", event.UniqueID())
	}
	c.recomputeState()
	return true
}

func (c *Call) addLeg(id string, event *esl.Event, state LegState) *leg {
	if id == "" {
		return nil
	}
	c.legsMutex.Lock()
	defer c.legsMutex.Unlock()

	l, ok := c.legs[id]
	if !ok {
		l = &leg{
			id:        id,
			state:     LegCreated,
			direction: event.Get("Call-Direction"),
			startedAt: event.Timestamp(),
		}
		if c.primaryID == "" {
			c.primaryID = id
			l.primary = true
		}
		c.legs[id] = l
		c.knownLegs[id] = struct{}{}
		c.legTotal.Store(int32(len(c.legs)))
	}
	if l.state == LegHangup || l.state == LegDestroy {
		return l
	}
	if legStateRank(state) >= legStateRank(l.state) {
		l.state = state
	}
	if state == LegAnswered || state == LegBridged {
		if l.answeredAt.IsZero() {
			l.answeredAt = event.Timestamp()
		}
	}
	if state == LegHangup && l.hangupAt.IsZero() {
		l.hangupAt = event.Timestamp()
	}
	return l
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
	c.legsMutex.Lock()
	defer c.legsMutex.Unlock()
	l, ok := c.legs[id]
	if !ok {
		return
	}
	if l.state == LegBridged {
		l.state = LegAnswered
	}
}

func (c *Call) removeLeg(id string) {
	if id == "" {
		return
	}
	c.legsMutex.Lock()
	defer c.legsMutex.Unlock()
	if _, ok := c.legs[id]; !ok {
		return
	}
	delete(c.legs, id)
	if id == c.primaryID {
		c.primaryEnded = true
	}
	c.legTotal.Store(int32(len(c.legs)))
}

func (c *Call) isPrimary(id string) bool {
	c.legsMutex.RLock()
	defer c.legsMutex.RUnlock()
	return id != "" && id == c.primaryID
}

func (c *Call) markPrimaryEnded() {
	c.legsMutex.Lock()
	c.primaryEnded = true
	c.legsMutex.Unlock()
}

func legStateRank(state LegState) int {
	switch state {
	case LegCreated:
		return 0
	case LegRinging:
		return 1
	case LegAnswered:
		return 2
	case LegBridged:
		return 3
	case LegHangup:
		return 4
	case LegDestroy:
		return 5
	default:
		return -1
	}
}

func (c *Call) legCount() int32 {
	return c.legTotal.Load()
}

func (c *Call) allLegsEnded() bool {
	c.legsMutex.RLock()
	defer c.legsMutex.RUnlock()
	if len(c.legs) == 0 {
		return true
	}
	for _, l := range c.legs {
		if l.state != LegHangup && l.state != LegDestroy {
			return false
		}
	}
	return true
}

func (c *Call) recomputeState() {
	c.legsMutex.RLock()
	ended := c.primaryEnded
	legs := make([]*leg, 0, len(c.legs))
	for _, l := range c.legs {
		legs = append(legs, l)
	}
	c.legsMutex.RUnlock()

	if ended {
		c.state.Store(int32(StateHangup))
		return
	}

	best := StateNew
	active := false
	for _, l := range legs {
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
		case LegRinging, LegCreated:
			active = true
			if best < StateRinging {
				best = StateRinging
			}
		}
	}
	if !active && len(legs) > 0 {
		best = StateHangup
	}
	c.state.Store(int32(best))
}

func (c *Call) updateMeta(event *esl.Event) {
	c.metaMutex.Lock()
	defer c.metaMutex.Unlock()
	if c.caller == "" {
		c.caller = event.Getter("Caller-Caller-ID-Number", "variable_effective_caller_id_number")
	}
	if c.callee == "" {
		c.callee = event.Getter("Caller-Destination-Number", "variable_destination_number")
	}
	if c.domain == "" {
		c.domain = event.Getter("variable_domain_name", "Variable-domain_name", "Variable-sip_to_host")
	}
	if c.direction == "" {
		c.direction = event.Get("Call-Direction")
	}
	if c.startedAt.IsZero() {
		c.startedAt = event.Timestamp()
	}
}

func (c *Call) markAnswered(at time.Time) {
	c.metaMutex.Lock()
	defer c.metaMutex.Unlock()
	if c.answeredAt.IsZero() {
		c.answeredAt = at
	}
}

func (c *Call) markHangup(at time.Time) {
	c.metaMutex.Lock()
	defer c.metaMutex.Unlock()
	if c.hangupAt.IsZero() {
		c.hangupAt = at
	}
}

func (c *Call) armCloseTimer(d time.Duration) {
	c.timerMu.Lock()
	defer c.timerMu.Unlock()
	if c.timer != nil {
		c.timer.Stop()
	}
	c.timer = time.AfterFunc(d, func() {
		select {
		case c.closeSignal <- struct{}{}:
		default:
		}
	})
}

func (c *Call) close() {
	c.closeOnce.Do(func() {
		c.state.Store(int32(StateClosed))
		c.timerMu.Lock()
		if c.timer != nil {
			c.timer.Stop()
		}
		c.timerMu.Unlock()
		c.cancel()

		c.legsMutex.RLock()
		// Clean up every leg ever seen, not just the currently active ones.
		legs := make([]string, 0, len(c.knownLegs))
		for id := range c.knownLegs {
			legs = append(legs, id)
		}
		c.legsMutex.RUnlock()

		if c.onClose != nil {
			c.onClose(c, legs)
		}
		c.logger.Debug("call closed", "call_id", c.id, "legs", len(legs))
	})
}

func (c *Call) Snapshot() CallInfo {
	c.metaMutex.RLock()
	info := CallInfo{
		ID:        c.id,
		State:     State(c.state.Load()).String(),
		Caller:    c.caller,
		Callee:    c.callee,
		Domain:    c.domain,
		Direction: c.direction,
		StartedAt: c.startedAt,
	}
	if !c.answeredAt.IsZero() {
		at := c.answeredAt
		info.AnsweredAt = &at
	}
	if !c.hangupAt.IsZero() {
		at := c.hangupAt
		info.HangupAt = &at
	}
	c.metaMutex.RUnlock()
	if info.StartedAt.IsZero() {
		info.StartedAt = time.Now()
	}

	c.legsMutex.RLock()
	info.Legs = c.legTotal.Load()
	info.LegDetails = make([]LegInfo, 0, len(c.legs))
	for _, l := range c.legs {
		li := LegInfo{
			ID:        l.id,
			State:     string(l.state),
			Direction: l.direction,
			Primary:   l.primary,
			StartedAt: l.startedAt,
		}
		if !l.answeredAt.IsZero() {
			at := l.answeredAt
			li.AnsweredAt = &at
		}
		if !l.hangupAt.IsZero() {
			at := l.hangupAt
			li.HangupAt = &at
		}
		info.LegDetails = append(info.LegDetails, li)
	}
	c.legsMutex.RUnlock()
	return info
}
