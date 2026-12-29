package push

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sjlit/opencc/internal/realtime/schema"

	"github.com/sjlit/opencc/internal/events"
	"github.com/sjlit/opencc/internal/identity"
	"github.com/sjlit/opencc/internal/metrics"
)

const (
	defaultSendQueueSize      = 256
	defaultMaxSubscriptions   = 64
	defaultMaxFilterValues    = 256
	defaultMinInterval        = 100 * time.Millisecond
	defaultMaxInterval        = 5 * time.Second
	defaultFlushTick          = 50 * time.Millisecond
	defaultSessionCheckPeriod = 30 * time.Second
)

const (
	CloseNormal          = 1000
	CloseGoingAway       = 1001
	ClosePolicyViolation = 1008
	CloseTryAgainLater   = 1013
)

var (
	ErrHubClosed      = errors.New("push hub closed")
	ErrSessionInvalid = errors.New("session is invalid or revoked")
)

// HubOptions configures the push Hub.
type HubOptions struct {
	Logger               *slog.Logger
	SendQueueSize        int
	MaxSubscriptions     int
	MaxFilterValues      int
	MinInterval          time.Duration
	MaxInterval          time.Duration
	FlushTick            time.Duration
	Now                  func() time.Time
	ValidateSession      func(ctx context.Context, sessionID string) bool
	SessionCheckInterval time.Duration
}

// Hub owns browser connections, their dynamic subscriptions and the
// authoritative versioned state collections exposed to realtime clients.
//
// State producers submit complete change batches through ApplyState. Each
// batch gets one revision and is delivered as one delta per matching
// subscription. There is no intermediate lossy queue: a client that cannot
// keep up is closed and recovers by resubscribing (which returns a fresh
// snapshot).
type Hub struct {
	logger               *slog.Logger
	sendQueueSize        int
	maxSubscriptions     int
	maxFilterValues      int
	minInterval          time.Duration
	maxInterval          time.Duration
	flushTick            time.Duration
	now                  func() time.Time
	validateSession      func(ctx context.Context, sessionID string) bool
	sessionCheckInterval time.Duration

	mu              sync.Mutex
	clients         map[*Client]struct{}
	domainClients   map[string]map[*Client]struct{}
	states          map[stateKey]*stateCollection
	started         bool
	closed          bool
	ctx             context.Context
	cancel          context.CancelFunc
	schedWG         sync.WaitGroup
	closeOnce       sync.Once
	invalidStateLog atomic.Int64
}

type stateKey struct {
	domain    string
	eventType string
}

type stateCollection struct {
	revision uint64
	entries  map[string]stateEntry
}

type stateEntry struct {
	raw           json.RawMessage
	userID        uint64
	userIDs       []uint64
	callID        string
	deviceNumbers []string
	queueNames    []string
}

// Client is one WebSocket connection registered with a Hub. The HTTP layer
// reads frames into HandleFrame and writes bytes from Outbound until Done is
// closed, then closes the WebSocket using CloseInfo.
type Client struct {
	hub       *Hub
	principal identity.Principal
	domain    string
	sessionID string
	send      chan []byte
	done      chan struct{}

	// Protected by hub.mu.
	subs        map[string]*subscription
	closed      bool
	closeCode   int
	closeReason string
}

type subscription struct {
	id        string
	types     []string
	filter    schema.Filter
	interval  time.Duration
	nextFlush time.Time
	buffers   map[string]*stateBuffer
}

type stateBuffer struct {
	upsert map[string]json.RawMessage
	remove map[string]struct{}
	maxRev uint64
}

func NewHub(opts HubOptions) *Hub {
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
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
	sessionInterval := opts.SessionCheckInterval
	if sessionInterval <= 0 {
		sessionInterval = defaultSessionCheckPeriod
	}
	return &Hub{
		logger:               opts.Logger,
		sendQueueSize:        sendQueue,
		maxSubscriptions:     maxSubs,
		maxFilterValues:      maxFilter,
		minInterval:          minInterval,
		maxInterval:          maxInterval,
		flushTick:            flushTick,
		now:                  now,
		validateSession:      opts.ValidateSession,
		sessionCheckInterval: sessionInterval,
		clients:              make(map[*Client]struct{}),
		domainClients:        make(map[string]map[*Client]struct{}),
		states:               make(map[stateKey]*stateCollection),
	}
}

// Start starts the periodic delta flushing and session validation loops.
func (h *Hub) Start(ctx context.Context) error {
	if h == nil {
		return ErrHubClosed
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
	startSessionLoop := h.validateSession != nil
	h.schedWG.Add(1)
	if startSessionLoop {
		h.schedWG.Add(1)
	}
	h.mu.Unlock()

	go func() {
		defer h.schedWG.Done()
		h.schedulerLoop(runCtx)
	}()
	if startSessionLoop {
		go func() {
			defer h.schedWG.Done()
			h.sessionLoop(runCtx)
		}()
	}
	return nil
}

// Close unsubscribes clients and stops the scheduler.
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
		for client := range h.clients {
			h.dropClientLocked(client, CloseGoingAway, "server shutting down")
		}
		h.mu.Unlock()
		h.schedWG.Wait()
	})
}

// Connect registers a new client for an authenticated principal.
func (h *Hub) Connect(ctx context.Context, principal identity.Principal) (*Client, error) {
	if h == nil {
		return nil, ErrHubClosed
	}
	if !principal.Enabled {
		return nil, errors.New("principal is disabled")
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	if h.validateSession != nil {
		sessionID := strings.TrimSpace(principal.SessionID)
		if sessionID == "" {
			return nil, ErrSessionInvalid
		}
		checkCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		valid := h.validateSession(checkCtx, sessionID)
		cancel()
		if !valid {
			return nil, ErrSessionInvalid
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
		sessionID: strings.TrimSpace(principal.SessionID),
		send:      make(chan []byte, h.sendQueueSize),
		done:      make(chan struct{}),
		subs:      make(map[string]*subscription),
	}
	h.clients[client] = struct{}{}
	domainClients := h.domainClients[client.domain]
	if domainClients == nil {
		domainClients = make(map[*Client]struct{})
		h.domainClients[client.domain] = domainClients
	}
	domainClients[client] = struct{}{}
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

// Done is closed when the hub removes the client (slow consumer, session
// revocation, server shutdown) or the handle layer calls Close.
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
		h.handleSubscribe(c, validated)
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

// ApplyState commits one atomic state batch and notifies matching
// subscriptions with a single delta frame (or buffers it for throttled
// subscriptions).
func (h *Hub) ApplyState(domain, eventType string, changes []schema.StateChange) {
	if h == nil || len(changes) == 0 {
		return
	}
	domain = events.NormalizeDomain(domain)
	if domain == "" || !isStateType(eventType) {
		return
	}
	coalesced := make([]schema.StateChange, 0, len(changes))
	index := make(map[string]int, len(changes))
	invalid := 0
	for _, change := range changes {
		change.Key = strings.TrimSpace(change.Key)
		if change.Key == "" {
			continue
		}
		if strings.ToLower(strings.TrimSpace(change.Action)) != schema.ActionRemove &&
			(len(change.Item) == 0 || !json.Valid(change.Item)) {
			invalid++
			continue
		}
		if pos, ok := index[change.Key]; ok {
			coalesced[pos] = change
			continue
		}
		index[change.Key] = len(coalesced)
		coalesced = append(coalesced, change)
	}
	if invalid > 0 {
		metrics.Counter("push_invalid_state_total", nil).Add(uint64(invalid))
		now := time.Now().UnixNano()
		last := h.invalidStateLog.Load()
		if now-last >= int64(time.Minute) && h.invalidStateLog.CompareAndSwap(last, now) {
			h.logger.Warn("dropped invalid push state changes",
				"domain", domain, "event_type", eventType, "count", invalid)
		}
	}
	if len(coalesced) == 0 {
		return
	}
	sort.Slice(coalesced, func(i, j int) bool { return coalesced[i].Key < coalesced[j].Key })

	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	key := stateKey{domain: domain, eventType: eventType}
	st := h.states[key]
	if st == nil {
		st = &stateCollection{entries: make(map[string]stateEntry)}
		h.states[key] = st
	}

	type effectiveChange struct {
		key    string
		old    stateEntry
		hadOld bool
		next   stateEntry
		hasNew bool
	}
	effective := make([]effectiveChange, 0, len(coalesced))
	for _, change := range coalesced {
		oldEntry, hadOld := st.entries[change.Key]
		switch strings.ToLower(strings.TrimSpace(change.Action)) {
		case schema.ActionRemove:
			if !hadOld {
				continue
			}
			delete(st.entries, change.Key)
			effective = append(effective, effectiveChange{key: change.Key, old: oldEntry, hadOld: true})
		default:
			if len(change.Item) == 0 {
				continue
			}
			nextEntry := entryFromStateChange(change)
			if hadOld && bytes.Equal(oldEntry.raw, nextEntry.raw) {
				continue
			}
			st.entries[change.Key] = nextEntry
			effective = append(effective, effectiveChange{
				key: change.Key, old: oldEntry, hadOld: hadOld, next: nextEntry, hasNew: true,
			})
		}
	}
	if len(effective) == 0 {
		return
	}
	st.revision++
	revision := st.revision

	// Reused across subscriptions. sendDeltaLocked marshals synchronously, so
	// the slices never escape the current subscription iteration.
	upserts := make([]json.RawMessage, 0, len(effective))
	removes := make([]string, 0, len(effective))
	timestamp := h.now().Format(time.RFC3339Nano)
	for client := range h.domainClients[domain] {
		if client.closed {
			continue
		}
		for _, sub := range client.subs {
			if !sub.matchesType(eventType) {
				continue
			}
			upserts = upserts[:0]
			removes = removes[:0]
			matched := false
			var buf *stateBuffer
			for _, item := range effective {
				oldMatched := item.hadOld && entryMatches(eventType, item.old, sub.filter)
				newMatched := item.hasNew && entryMatches(eventType, item.next, sub.filter)
				if !oldMatched && !newMatched {
					continue
				}
				if !matched {
					matched = true
					if sub.interval > 0 {
						buf = sub.buffers[eventType]
						if buf == nil {
							buf = &stateBuffer{
								upsert: make(map[string]json.RawMessage),
								remove: make(map[string]struct{}),
							}
							sub.buffers[eventType] = buf
						}
					}
				}
				if buf != nil {
					switch {
					case oldMatched && !newMatched:
						delete(buf.upsert, item.key)
						buf.remove[item.key] = struct{}{}
					case newMatched:
						delete(buf.remove, item.key)
						buf.upsert[item.key] = item.next.raw
					}
					continue
				}
				switch {
				case oldMatched && !newMatched:
					removes = append(removes, item.key)
				case newMatched:
					upserts = append(upserts, item.next.raw)
				}
			}
			if !matched {
				continue
			}
			if buf != nil {
				buf.maxRev = revision
				continue
			}
			h.sendDeltaLocked(client, sub.id, eventType, revision, upserts, removes, timestamp)
			if client.closed {
				break
			}
		}
		if client.closed {
			continue
		}
	}
}

// Publish implements events.Publisher for discrete call.* events. State
// projections must use ApplyState instead.
func (h *Hub) Publish(ctx context.Context, event events.Event) error {
	if h == nil {
		return ErrHubClosed
	}
	if ctx != nil {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
	}
	switch event.Type {
	case schema.TypeCallAssigned, schema.TypeCallAnswered, schema.TypeCallHungup:
	default:
		return nil
	}
	var meta struct {
		UserID       uint64 `json:"user_id"`
		DeviceNumber string `json:"device_number"`
		QueueName    string `json:"queue_name"`
		CallID       string `json:"call_id"`
	}
	if err := json.Unmarshal(event.Data, &meta); err != nil {
		return nil
	}
	frameData, err := marshalFrame(eventFrame{
		Op:      opEvent,
		EventID: event.ID,
		Type:    event.Type,
		Time:    event.Time,
		Data:    event.Data,
	})
	if err != nil {
		return nil
	}
	domain := events.NormalizeDomain(event.Domain)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return ErrHubClosed
	}
	for client := range h.domainClients[domain] {
		if client.closed {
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
	return nil
}

// DisconnectSession closes every WebSocket bound to one auth session.
func (h *Hub) DisconnectSession(sessionID, reason string) {
	if h == nil {
		return
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return
	}
	if strings.TrimSpace(reason) == "" {
		reason = "session ended"
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for client := range h.clients {
		if client.sessionID == sessionID {
			h.dropClientLocked(client, ClosePolicyViolation, reason)
		}
	}
}

// DisconnectUser closes all connections for one user, optionally keeping the
// given session (for example the current admin session after a password
// change).
func (h *Hub) DisconnectUser(userID uint64, exceptSessionID, reason string) {
	if h == nil || userID == 0 {
		return
	}
	if strings.TrimSpace(reason) == "" {
		reason = "account changed"
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for client := range h.clients {
		if client.principal.UserID != userID {
			continue
		}
		if exceptSessionID != "" && client.sessionID == exceptSessionID {
			continue
		}
		h.dropClientLocked(client, ClosePolicyViolation, reason)
	}
}

// DisconnectRole closes every connection whose principal belongs to roleID.
// It is called after role permissions change so clients reconnect with fresh
// subscriptions under the new permission set.
func (h *Hub) DisconnectRole(roleID uint64, reason string) {
	if h == nil || roleID == 0 {
		return
	}
	if strings.TrimSpace(reason) == "" {
		reason = "role permissions changed"
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for client := range h.clients {
		if client.principal.RoleID == roleID {
			h.dropClientLocked(client, ClosePolicyViolation, reason)
		}
	}
}

func (h *Hub) handleSubscribe(client *Client, req validatedSubscribe) {
	if err := authorizeSubscribe(client.principal, req); err != nil {
		h.sendError(client, req.id, err)
		return
	}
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
		snapshots[eventType] = h.snapshotLocked(client.domain, eventType, req.filter)
	}
	now := h.now()
	sub := &subscription{
		id:       req.id,
		types:    req.types,
		filter:   req.filter,
		interval: req.interval,
		buffers:  make(map[string]*stateBuffer),
	}
	if req.interval > 0 {
		sub.nextFlush = now.Add(req.interval)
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
		if client.closed {
			return
		}
	}
}

func (h *Hub) snapshotLocked(domain, eventType string, filter schema.Filter) Snapshot {
	st := h.states[stateKey{domain: domain, eventType: eventType}]
	if st == nil {
		return Snapshot{Items: []json.RawMessage{}, Revision: 0}
	}
	keys := make([]string, 0, len(st.entries))
	for key := range st.entries {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	items := make([]json.RawMessage, 0, len(keys))
	for _, key := range keys {
		entry := st.entries[key]
		if !entryMatches(eventType, entry, filter) {
			continue
		}
		items = append(items, entry.raw)
	}
	return Snapshot{Items: items, Revision: st.revision}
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
		schema.TypeDeviceState,
		schema.TypeQueueWaiting,
		schema.TypeCallState,
		schema.TypeMonitorState,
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

// typeMatches keeps call.* scoped to discrete call events. Full call snapshots
// require call.state.changed (or call.state.*).
func typeMatches(pattern, eventType string) bool {
	if eventType == schema.TypeCallState {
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

func isStateType(eventType string) bool {
	switch eventType {
	case schema.TypeDeviceState, schema.TypeQueueWaiting, schema.TypeCallState, schema.TypeMonitorState:
		return true
	default:
		return false
	}
}

func entryFromStateChange(change schema.StateChange) stateEntry {
	entry := stateEntry{
		raw:           append(json.RawMessage(nil), change.Item...),
		userID:        change.UserID,
		userIDs:       append([]uint64(nil), change.UserIDs...),
		callID:        change.CallID,
		deviceNumbers: append([]string(nil), change.DeviceNumbers...),
		queueNames:    append([]string(nil), change.QueueNames...),
	}
	sort.Strings(entry.deviceNumbers)
	sort.Strings(entry.queueNames)
	return entry
}

func entryMatches(eventType string, entry stateEntry, filter schema.Filter) bool {
	switch eventType {
	case schema.TypeDeviceState:
		device := ""
		if len(entry.deviceNumbers) > 0 {
			device = entry.deviceNumbers[0]
		}
		return filter.MatchAgent(entry.userID, device)
	case schema.TypeQueueWaiting:
		queue := ""
		if len(entry.queueNames) > 0 {
			queue = entry.queueNames[0]
		}
		return filter.MatchQueue(queue)
	case schema.TypeCallState:
		return filter.MatchCallState(entry.callID, entry.userIDs, entry.deviceNumbers, entry.queueNames)
	case schema.TypeMonitorState:
		return filter.MatchMonitorState(entry.callID, entry.deviceNumbers)
	default:
		return false
	}
}

// authorizeSubscribe enforces the same permission boundary as the REST API.
// A principal without monitoring view permissions may still subscribe to its
// own device state for self-service; broader streams require the catalog view
// permissions declared here.
func authorizeSubscribe(principal identity.Principal, req validatedSubscribe) error {
	if hasAny(principal, "monitor.agent.view", "monitor.realtime.view", "monitor.wallboard.view", "monitor.queue.view", "monitor.call.view") {
		for _, pattern := range req.types {
			pattern = strings.TrimSpace(pattern)
			if pattern == "" {
				return newProtocolError(CodeForbidden, "empty subscription type")
			}
			if err := authorizePrivilegedPattern(principal, pattern); err != nil {
				return err
			}
		}
		return nil
	}
	for _, pattern := range req.types {
		pattern = strings.TrimSpace(pattern)
		if !selfServiceType(pattern) {
			return newProtocolError(CodeForbidden, "permission required to subscribe to %s", pattern)
		}
	}
	filter := req.filter
	if len(filter.QueueNames) > 0 || len(filter.CallIDs) > 0 {
		return newProtocolError(CodeForbidden, "queue_names and call_ids filters require monitoring permissions")
	}
	scoped := false
	for _, id := range filter.UserIDs {
		if id != principal.UserID {
			return newProtocolError(CodeForbidden, "user_ids filter may only contain the current user")
		}
		scoped = true
	}
	for _, number := range filter.DeviceNumbers {
		if principal.PrimaryDeviceNumber == "" || number != principal.PrimaryDeviceNumber {
			return newProtocolError(CodeForbidden, "device_numbers filter may only contain your primary device")
		}
		scoped = true
	}
	if !scoped {
		return newProtocolError(CodeForbidden, "a subscription must be scoped to your user or primary device")
	}
	return nil
}

// selfServiceType reports whether a principal without monitoring permissions
// may subscribe to the pattern for its own device: its agent state plus the
// discrete call events addressed to it (ring, answer, hangup) for a screen-pop.
// Full call snapshots and queue/monitor state stay behind monitoring views.
func selfServiceType(pattern string) bool {
	switch pattern {
	case schema.TypeDeviceState, "device.*", "device.state.*",
		schema.TypeCallAssigned, schema.TypeCallAnswered, schema.TypeCallHungup:
		return true
	}
	return false
}

func hasAny(principal identity.Principal, codes ...string) bool {
	for _, code := range codes {
		if principal.HasPermission(code) {
			return true
		}
	}
	return false
}

func authorizePrivilegedPattern(principal identity.Principal, pattern string) error {
	checks := []struct {
		typeName string
		codes    []string
	}{
		{schema.TypeDeviceState, []string{"monitor.agent.view", "monitor.realtime.view", "monitor.wallboard.view"}},
		{schema.TypeQueueWaiting, []string{"monitor.queue.view", "monitor.realtime.view", "monitor.wallboard.view"}},
		{schema.TypeCallState, []string{"monitor.call.view", "monitor.realtime.view", "monitor.wallboard.view"}},
		{schema.TypeCallAssigned, []string{"monitor.call.view", "monitor.realtime.view", "monitor.wallboard.view"}},
		{schema.TypeCallAnswered, []string{"monitor.call.view", "monitor.realtime.view", "monitor.wallboard.view"}},
		{schema.TypeCallHungup, []string{"monitor.call.view", "monitor.realtime.view", "monitor.wallboard.view"}},
		{schema.TypeMonitorState, []string{"monitor.agent.view", "monitor.call.view", "monitor.realtime.view", "monitor.wallboard.view"}},
	}
	matched := false
	for _, check := range checks {
		if !events.MatchType(pattern, check.typeName) {
			continue
		}
		matched = true
		if !hasAny(principal, check.codes...) {
			return newProtocolError(CodeForbidden, "permission required to subscribe to %s", pattern)
		}
	}
	if !matched {
		return newProtocolError(CodeForbidden, "unknown subscription type %s", pattern)
	}
	return nil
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
		h.logger.Warn("marshal push frame failed", "error", err)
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
	if code == ClosePolicyViolation {
		metrics.Counter("push_policy_clients_closed_total", nil).Add(1)
	}
	delete(h.clients, client)
	if domainClients := h.domainClients[client.domain]; domainClients != nil {
		delete(domainClients, client)
		if len(domainClients) == 0 {
			delete(h.domainClients, client.domain)
		}
	}
	close(client.done)
}

func (h *Hub) sendDeltaLocked(client *Client, id, eventType string, revision uint64, upserts []json.RawMessage, removes []string, timestamp string) {
	delta := schema.Delta{}
	if len(upserts) > 0 {
		delta.Upsert = upserts
	}
	if len(removes) > 0 {
		delta.Remove = removes
	}
	data := appendDeltaFrameAt(nil, deltaFrame{
		Op:       opDelta,
		ID:       id,
		Type:     eventType,
		Revision: revision,
		Data:     delta,
	}, timestamp)
	h.enqueueBytesLocked(client, data)
}

func (h *Hub) schedulerLoop(ctx context.Context) {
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

func (h *Hub) sessionLoop(ctx context.Context) {
	ticker := time.NewTicker(h.sessionCheckInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			h.validateSessions(ctx)
		}
	}
}

func (h *Hub) validateSessions(ctx context.Context) {
	h.mu.Lock()
	ids := make(map[string]struct{})
	for client := range h.clients {
		if client.sessionID != "" {
			ids[client.sessionID] = struct{}{}
		}
	}
	h.mu.Unlock()
	if len(ids) == 0 {
		return
	}
	invalid := make(map[string]struct{})
	for id := range ids {
		checkCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		ok := h.validateSession(checkCtx, id)
		cancel()
		if !ok {
			invalid[id] = struct{}{}
		}
	}
	if len(invalid) == 0 {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for client := range h.clients {
		if _, bad := invalid[client.sessionID]; bad {
			h.dropClientLocked(client, ClosePolicyViolation, "session expired or revoked")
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
		delta := schema.Delta{}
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

var _ events.Publisher = (*Hub)(nil)
var _ schema.StateSink = (*Hub)(nil)
