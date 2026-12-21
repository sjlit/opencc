package push

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sjlit/opencc/internal/auth"
	"github.com/sjlit/opencc/internal/events"
	"github.com/sjlit/opencc/internal/metrics"
)

const (
	defaultSendQueueSize    = 256
	defaultMaxSubscriptions = 64
	defaultMaxFilterValues  = 256
	defaultMinInterval      = 100 * time.Millisecond
	defaultMaxInterval      = 5 * time.Second
	defaultFlushTick        = 50 * time.Millisecond
)

const (
	CloseNormal          = 1000
	CloseGoingAway       = 1001
	ClosePolicyViolation = 1008
	CloseTryAgainLater   = 1013
)

var ErrHubClosed = errors.New("push hub closed")

// HubOptions configures the push Hub.
type HubOptions struct {
	Broker           events.Broker
	Logger           *slog.Logger
	SendQueueSize    int
	MaxSubscriptions int
	MaxFilterValues  int
	MinInterval      time.Duration
	MaxInterval      time.Duration
	FlushTick        time.Duration
	Now              func() time.Time
}

// Hub owns browser connections, their dynamic subscriptions, state snapshot
// initialisation and delta aggregation. Its state is guarded by a single
// mutex; all operations under the mutex are in-memory and non-blocking.
type Hub struct {
	broker           events.Broker
	logger           *slog.Logger
	sendQueueSize    int
	maxSubscriptions int
	maxFilterValues  int
	minInterval      time.Duration
	maxInterval      time.Duration
	flushTick        time.Duration
	now              func() time.Time

	mu        sync.Mutex
	clients   map[*Client]struct{}
	providers map[string]SnapshotProvider
	started   bool
	closed    bool
	ctx       context.Context
	cancel    context.CancelFunc
	brokerSub events.Subscription

	closeOnce sync.Once
	schedWG   sync.WaitGroup
}

// Client is one WebSocket connection registered with a Hub. The HTTP layer
// reads frames into HandleFrame and writes bytes from Outbound until Done is
// closed, then closes the WebSocket using CloseInfo.
type Client struct {
	hub       *Hub
	principal auth.Principal
	domain    string
	send      chan []byte
	done      chan struct{}

	// Protected by hub.mu.
	subs        map[string]*subscription
	closed      bool
	closeCode   int
	closeReason string
}

type subscription struct {
	id          string
	types       []string
	filter      events.Filter
	interval    time.Duration
	stateTypes  []string
	snapshotRev map[string]uint64
	nextFlush   time.Time
	buffers     map[string]*stateBuffer
}

type stateBuffer struct {
	upsert map[string]json.RawMessage
	remove map[string]struct{}
	maxRev uint64
}

func NewHub(opts HubOptions) *Hub {
	sendQueue := opts.SendQueueSize
	if sendQueue <= 0 {
		sendQueue = defaultSendQueueSize
	}
	maxSubs := opts.MaxSubscriptions
	if maxSubs <= 0 {
		maxSubs = defaultMaxSubscriptions
	}
	maxFilter := opts.MaxFilterValues
	if maxFilter <= 0 {
		maxFilter = defaultMaxFilterValues
	}
	minInterval := opts.MinInterval
	if minInterval <= 0 {
		minInterval = defaultMinInterval
	}
	maxInterval := opts.MaxInterval
	if maxInterval <= 0 {
		maxInterval = defaultMaxInterval
	}
	flushTick := opts.FlushTick
	if flushTick <= 0 {
		flushTick = defaultFlushTick
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	return &Hub{
		broker:           opts.Broker,
		logger:           opts.Logger,
		sendQueueSize:    sendQueue,
		maxSubscriptions: maxSubs,
		maxFilterValues:  maxFilter,
		minInterval:      minInterval,
		maxInterval:      maxInterval,
		flushTick:        flushTick,
		now:              now,
		clients:          make(map[*Client]struct{}),
		providers:        make(map[string]SnapshotProvider),
	}
}

// RegisterSnapshot installs the snapshot provider for a state event type.
func (h *Hub) RegisterSnapshot(eventType string, provider SnapshotProvider) {
	if h == nil || provider == nil {
		return
	}
	h.mu.Lock()
	h.providers[eventType] = provider
	h.mu.Unlock()
}

// Start subscribes to the broker and starts the aggregation scheduler.
func (h *Hub) Start(ctx context.Context) error {
	if h == nil {
		return ErrHubClosed
	}
	if h.broker == nil {
		return errors.New("push hub requires a broker")
	}
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return ErrHubClosed
	}
	if h.started {
		h.mu.Unlock()
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, cancel := context.WithCancel(ctx)
	h.ctx = runCtx
	h.cancel = cancel
	h.started = true
	h.mu.Unlock()

	sub, err := h.broker.Subscribe(runCtx, events.Selector{}, h.onBrokerEvent)
	if err != nil {
		cancel()
		h.mu.Lock()
		h.started = false
		h.mu.Unlock()
		return err
	}

	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		_ = sub.Close()
		return ErrHubClosed
	}
	h.brokerSub = sub
	h.schedWG.Add(1)
	h.mu.Unlock()

	go h.schedulerLoop(runCtx)
	return nil
}

// Close unsubscribes from the broker and gracefully closes all clients.
func (h *Hub) Close() {
	if h == nil {
		return
	}
	h.closeOnce.Do(func() {
		h.mu.Lock()
		h.closed = true
		if h.cancel != nil {
			h.cancel()
		}
		sub := h.brokerSub
		h.brokerSub = nil
		for client := range h.clients {
			h.dropClientLocked(client, CloseGoingAway, "server shutting down")
		}
		h.mu.Unlock()
		if sub != nil {
			_ = sub.Close()
		}
		h.schedWG.Wait()
	})
}

// Connect registers a new client for an authenticated principal.
func (h *Hub) Connect(ctx context.Context, principal auth.Principal) (*Client, error) {
	if h == nil {
		return nil, ErrHubClosed
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil, ErrHubClosed
	}
	client := &Client{
		hub:       h,
		principal: principal,
		domain:    events.NormalizeDomain(principal.Domain),
		send:      make(chan []byte, h.sendQueueSize),
		done:      make(chan struct{}),
		subs:      make(map[string]*subscription),
	}
	h.clients[client] = struct{}{}
	metrics.Gauge("push_connections", nil).Add(1)
	return client, nil
}

// Outbound returns the queue of encoded frames for the connection writer.
func (c *Client) Outbound() <-chan []byte {
	if c == nil {
		return nil
	}
	return c.send
}

// Done is closed when the hub removes the client (slow consumer, server
// shutdown) or the handle layer calls Close.
func (c *Client) Done() <-chan struct{} {
	if c == nil {
		return nil
	}
	return c.done
}

// CloseInfo returns the close code/reason recorded before Done was closed.
func (c *Client) CloseInfo() (int, string) {
	if c == nil || c.hub == nil {
		return CloseNormal, ""
	}
	c.hub.mu.Lock()
	defer c.hub.mu.Unlock()
	if !c.closed {
		return CloseNormal, ""
	}
	return c.closeCode, c.closeReason
}

// Close removes the client from the hub using a normal closure.
func (c *Client) Close() {
	if c == nil || c.hub == nil {
		return
	}
	c.hub.mu.Lock()
	if !c.closed {
		c.hub.dropClientLocked(c, CloseNormal, "")
	}
	c.hub.mu.Unlock()
}

// HandleFrame decodes and processes one inbound text frame.
func (c *Client) HandleFrame(ctx context.Context, raw []byte) {
	if c == nil || c.hub == nil {
		return
	}
	h := c.hub
	frame, err := decodeClientFrame(raw)
	if err != nil {
		h.sendError(c, "", err)
		return
	}
	op := strings.ToLower(strings.TrimSpace(frame.Op))
	id := strings.TrimSpace(frame.ID)
	switch op {
	case opSubscribe:
		validated, err := validateSubscribe(frame, h.maxFilterValues, h.minInterval, h.maxInterval)
		if err != nil {
			h.sendError(c, id, err)
			return
		}
		h.handleSubscribe(ctx, c, validated)
	case opUnsubscribe:
		if id == "" {
			h.sendError(c, "", newProtocolError(CodeInvalidFrame, "subscription id is required"))
			return
		}
		h.handleUnsubscribe(c, id)
	default:
		h.sendError(c, id, newProtocolError(CodeInvalidFrame, "unsupported op %q", frame.Op))
	}
}

func (h *Hub) handleSubscribe(ctx context.Context, client *Client, req validatedSubscribe) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || client.closed {
		return
	}
	if _, exists := client.subs[req.id]; exists {
		h.sendErrorLocked(client, req.id, newProtocolError(CodeDuplicate,
			"subscription %q already exists", req.id))
		return
	}
	if len(client.subs) >= h.maxSubscriptions {
		h.sendErrorLocked(client, req.id, newProtocolError(CodeTooManySubs,
			"connection has too many subscriptions (max %d)", h.maxSubscriptions))
		return
	}
	stateTypes := matchedStateTypes(req.types)
	snapshots := make(map[string]Snapshot, len(stateTypes))
	for _, eventType := range stateTypes {
		provider := h.providers[eventType]
		if provider == nil {
			h.sendErrorLocked(client, req.id, newProtocolError(CodeSnapshotUnavailable,
				"snapshot provider unavailable for %s", eventType))
			return
		}
		snapshot, err := provider.Snapshot(ctx, client.domain, eventType, req.filter)
		if err != nil {
			h.sendErrorLocked(client, req.id, newProtocolError(CodeSnapshotUnavailable,
				"snapshot failed for %s: %v", eventType, err))
			return
		}
		snapshots[eventType] = snapshot
	}
	now := h.now()
	sub := &subscription{
		id:          req.id,
		types:       req.types,
		filter:      req.filter,
		interval:    req.interval,
		stateTypes:  stateTypes,
		snapshotRev: make(map[string]uint64, len(stateTypes)),
		buffers:     make(map[string]*stateBuffer),
	}
	if req.interval > 0 {
		sub.nextFlush = now.Add(req.interval)
	}
	for eventType, snapshot := range snapshots {
		sub.snapshotRev[eventType] = snapshot.Revision
	}
	client.subs[sub.id] = sub
	metrics.Gauge("push_subscriptions", nil).Add(1)

	h.enqueueLocked(client, ackFrame{Op: opAck, ID: sub.id, Action: opSubscribe})
	for _, eventType := range stateTypes {
		snapshot := snapshots[eventType]
		items := snapshot.Items
		if items == nil {
			items = make([]json.RawMessage, 0)
		}
		h.enqueueLocked(client, snapshotFrame{
			Op:       opSnapshot,
			ID:       sub.id,
			Type:     eventType,
			Time:     now,
			Revision: snapshot.Revision,
			Data:     items,
		})
	}
}

func (h *Hub) handleUnsubscribe(client *Client, id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || client.closed {
		return
	}
	if _, ok := client.subs[id]; ok {
		delete(client.subs, id)
		metrics.Gauge("push_subscriptions", nil).Add(-1)
	}
	h.enqueueLocked(client, unsubscribedFrame{Op: opUnsubscribed, ID: id})
}

func matchedStateTypes(patterns []string) []string {
	candidates := []string{
		events.TypeDeviceState,
		events.TypeQueueWaiting,
		events.TypeCallState,
		events.TypeMonitorState,
	}
	result := make([]string, 0, len(candidates))
	for _, eventType := range candidates {
		for _, pattern := range patterns {
			if typeMatches(pattern, eventType) {
				result = append(result, eventType)
				break
			}
		}
	}
	return result
}

// typeMatches keeps the historical call.* wildcard scoped to discrete call
// events. Full call snapshots require call.state.changed (or call.state.*),
// which also avoids forcing a snapshot provider on existing call.* clients.
func typeMatches(pattern, eventType string) bool {
	if eventType == events.TypeCallState {
		pattern = strings.TrimSpace(pattern)
		return pattern == eventType || pattern == "call.state.*"
	}
	return events.MatchType(pattern, eventType)
}

func (s *subscription) matchesType(eventType string) bool {
	if s == nil {
		return false
	}
	for _, pattern := range s.types {
		if typeMatches(pattern, eventType) {
			return true
		}
	}
	return false
}

func (h *Hub) sendError(client *Client, id string, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.sendErrorLocked(client, id, err)
}

func (h *Hub) sendErrorLocked(client *Client, id string, err error) {
	frame := errorFrameFor(err)
	frame.ID = id
	h.enqueueLocked(client, frame)
}

func (h *Hub) enqueueLocked(client *Client, frame any) {
	if client == nil || client.closed {
		return
	}
	data, err := marshalFrame(frame)
	if err != nil {
		if h.logger != nil {
			h.logger.Warn("marshal push frame failed", "error", err)
		}
		return
	}
	h.enqueueBytesLocked(client, data)
}

func (h *Hub) enqueueBytesLocked(client *Client, data []byte) {
	if client == nil || client.closed {
		return
	}
	select {
	case client.send <- data:
	default:
		h.dropClientLocked(client, CloseTryAgainLater, "slow consumer")
	}
}

func (h *Hub) dropClientLocked(client *Client, code int, reason string) {
	if client == nil || client.closed {
		return
	}
	client.closed = true
	client.closeCode = code
	client.closeReason = reason
	if n := len(client.subs); n > 0 {
		metrics.Gauge("push_subscriptions", nil).Add(-int64(n))
	}
	client.subs = nil
	metrics.Gauge("push_connections", nil).Add(-1)
	if code == CloseTryAgainLater {
		metrics.Counter("push_slow_clients_closed_total", nil).Add(1)
	}
	delete(h.clients, client)
	close(client.done)
}

func (h *Hub) onBrokerEvent(event events.Event) {
	switch event.Type {
	case events.TypeDeviceState:
		h.handleAgentStateEvent(event)
	case events.TypeQueueWaiting:
		h.handleQueueWaitingEvent(event)
	case events.TypeCallAssigned, events.TypeCallAnswered, events.TypeCallHungup:
		h.handleCallEvent(event)
	case events.TypeCallState:
		h.handleCallStateEvent(event)
	case events.TypeMonitorState:
		h.handleMonitorStateEvent(event)
	}
}

func (h *Hub) handleCallStateEvent(event events.Event) {
	var change events.CallStateChange
	if err := json.Unmarshal(event.Data, &change); err != nil {
		return
	}
	remove := change.Action == events.ActionRemove
	if !remove && len(change.State) == 0 {
		return
	}
	key := strings.TrimSpace(change.Key)
	if key == "" {
		key = change.Node + ":" + change.CallID
	}
	if key == "" {
		return
	}
	h.dispatchState(event, change.Revision, change.State, key, remove, func(filter events.Filter) bool {
		return filter.MatchCallState(change.CallID, change.UserIDs, change.DeviceNumbers, change.QueueNames)
	})
}

func (h *Hub) handleMonitorStateEvent(event events.Event) {
	var change events.MonitorStateChange
	if err := json.Unmarshal(event.Data, &change); err != nil {
		return
	}
	remove := change.Action == events.ActionRemove
	if !remove && len(change.State) == 0 {
		return
	}
	key := strings.TrimSpace(change.Key)
	if key == "" {
		return
	}
	h.dispatchState(event, change.Revision, change.State, key, remove, func(filter events.Filter) bool {
		return filter.MatchMonitorState(change.CallID, change.DeviceNumbers)
	})
}

func (h *Hub) handleCallEvent(event events.Event) {
	var meta struct {
		UserID       uint64 `json:"user_id"`
		DeviceNumber string `json:"device_number"`
		QueueName    string `json:"queue_name"`
		CallID       string `json:"call_id"`
	}
	if err := json.Unmarshal(event.Data, &meta); err != nil {
		return
	}
	frameData, err := marshalFrame(eventFrame{
		Op:      opEvent,
		EventID: event.ID,
		Type:    event.Type,
		Time:    event.Time,
		Data:    event.Data,
	})
	if err != nil {
		return
	}
	domain := events.NormalizeDomain(event.Domain)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	for client := range h.clients {
		if client.closed || client.domain != domain {
			continue
		}
		matched := false
		for _, sub := range client.subs {
			if sub.matchesType(event.Type) &&
				sub.filter.MatchCall(meta.UserID, meta.DeviceNumber, meta.QueueName, meta.CallID) {
				matched = true
				break
			}
		}
		if matched {
			h.enqueueBytesLocked(client, frameData)
		}
	}
}

func (h *Hub) handleAgentStateEvent(event events.Event) {
	var change events.AgentStateChange
	if err := json.Unmarshal(event.Data, &change); err != nil {
		return
	}
	remove := change.Action == events.ActionRemove
	var item json.RawMessage
	var deviceNumber string
	key := change.Key
	if !remove {
		if change.State == nil {
			return
		}
		encoded, err := json.Marshal(change.State)
		if err != nil {
			return
		}
		item = encoded
		deviceNumber = change.State.CurrentDeviceNumber
		if key == "" {
			key = strconv.FormatUint(change.UserID, 10)
		}
	} else {
		deviceNumber = change.DeviceNumber
		if key == "" {
			key = strconv.FormatUint(change.UserID, 10)
		}
	}
	h.dispatchState(event, change.Revision, item, key, remove, func(filter events.Filter) bool {
		return filter.MatchAgent(change.UserID, deviceNumber)
	})
}

func (h *Hub) handleQueueWaitingEvent(event events.Event) {
	var change events.QueueWaitingChange
	if err := json.Unmarshal(event.Data, &change); err != nil {
		return
	}
	remove := change.Action == events.ActionRemove
	var item json.RawMessage
	queueName := change.QueueName
	callID := change.CallID
	key := change.Key
	if !remove {
		if change.Item == nil {
			return
		}
		encoded, err := json.Marshal(change.Item)
		if err != nil {
			return
		}
		item = encoded
		if queueName == "" {
			queueName = change.Item.QueueName
		}
		if callID == "" {
			callID = change.Item.CallID
		}
	}
	if key == "" {
		key = callID
	}
	if key == "" {
		return
	}
	h.dispatchState(event, change.Revision, item, key, remove, func(filter events.Filter) bool {
		return filter.MatchQueue(queueName)
	})
}

func (h *Hub) dispatchState(
	event events.Event,
	revision uint64,
	item json.RawMessage,
	key string,
	remove bool,
	match func(events.Filter) bool,
) {
	domain := events.NormalizeDomain(event.Domain)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	for client := range h.clients {
		if client.closed || client.domain != domain {
			continue
		}
		for _, sub := range client.subs {
			if !sub.matchesType(event.Type) {
				continue
			}
			if revision != 0 && revision <= sub.snapshotRev[event.Type] {
				continue
			}
			if !match(sub.filter) {
				continue
			}
			if sub.interval <= 0 {
				h.sendDeltaLocked(client, sub.id, event.Type, revision, item, key, remove)
				if client.closed {
					break
				}
				continue
			}
			buf := sub.buffers[event.Type]
			if buf == nil {
				buf = &stateBuffer{
					upsert: make(map[string]json.RawMessage),
					remove: make(map[string]struct{}),
				}
				sub.buffers[event.Type] = buf
			}
			if remove {
				delete(buf.upsert, key)
				buf.remove[key] = struct{}{}
			} else {
				delete(buf.remove, key)
				buf.upsert[key] = item
			}
			if revision > buf.maxRev {
				buf.maxRev = revision
			}
		}
	}
}

func (h *Hub) sendDeltaLocked(client *Client, id, eventType string, revision uint64, item json.RawMessage, key string, remove bool) {
	delta := events.Delta{}
	if remove {
		delta.Remove = []string{key}
	} else {
		delta.Upsert = []json.RawMessage{item}
	}
	h.enqueueLocked(client, deltaFrame{
		Op:       opDelta,
		ID:       id,
		Type:     eventType,
		Time:     h.now(),
		Revision: revision,
		Data:     delta,
	})
}

func (h *Hub) schedulerLoop(ctx context.Context) {
	defer h.schedWG.Done()
	ticker := time.NewTicker(h.flushTick)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			h.flushDue()
		}
	}
}

func (h *Hub) flushDue() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	now := h.now()
	for client := range h.clients {
		if client.closed {
			continue
		}
		for _, sub := range client.subs {
			if sub.interval <= 0 || now.Before(sub.nextFlush) {
				continue
			}
			h.flushSubscriptionLocked(client, sub, now)
			sub.nextFlush = now.Add(sub.interval)
			if client.closed {
				break
			}
		}
	}
}

func (h *Hub) flushSubscriptionLocked(client *Client, sub *subscription, now time.Time) {
	if len(sub.buffers) == 0 {
		return
	}
	types := make([]string, 0, len(sub.buffers))
	for eventType := range sub.buffers {
		types = append(types, eventType)
	}
	sort.Strings(types)
	for _, eventType := range types {
		buf := sub.buffers[eventType]
		delete(sub.buffers, eventType)
		if buf == nil || (len(buf.upsert) == 0 && len(buf.remove) == 0) {
			continue
		}
		delta := events.Delta{}
		if len(buf.upsert) > 0 {
			keys := make([]string, 0, len(buf.upsert))
			for key := range buf.upsert {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			delta.Upsert = make([]json.RawMessage, 0, len(keys))
			for _, key := range keys {
				delta.Upsert = append(delta.Upsert, buf.upsert[key])
			}
		}
		if len(buf.remove) > 0 {
			keys := make([]string, 0, len(buf.remove))
			for key := range buf.remove {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			delta.Remove = keys
		}
		h.enqueueLocked(client, deltaFrame{
			Op:       opDelta,
			ID:       sub.id,
			Type:     eventType,
			Time:     now,
			Revision: buf.maxRev,
			Data:     delta,
		})
		if client.closed {
			return
		}
	}
}
