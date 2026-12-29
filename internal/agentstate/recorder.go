package agentstate

import (
	"github.com/sjlit/opencc/internal/realtime/schema"
	"context"
	"encoding/json"
	"log/slog"
	"sort"
	"sync"
	"time"

	telregistry "github.com/sjlit/opencc/internal/telephony/registry"

	"github.com/sjlit/opencc/internal/events"
	"github.com/sjlit/opencc/internal/metrics"
	"github.com/sjlit/opencc/internal/reports"
	"github.com/sjlit/opencc/internal/timebase"
)

const (
	recorderRetryInitial = 250 * time.Millisecond
	recorderRetryMax     = 5 * time.Second
	recorderWriteTimeout = 2 * time.Second
	recorderTouchEvery   = 30 * time.Second
)

// StateRecorder turns runtime agent state change batches into persisted
// agent state intervals. It no longer polls the registry: the projector emits
// state changes on every runtime mutation and at computed deadline expiry.
type StateRecorder struct {
	store  reports.HistoryStore
	logger *slog.Logger
	now    func() time.Time

	mu      sync.Mutex
	pending []stateUpdate
	wake    chan struct{}
	closed  bool
}

type stateKey struct {
	domain string
	userID uint64
}

type stateUpdate struct {
	key    stateKey
	cls    Classification
	active bool
	at     time.Time
}

type recorderOpen struct {
	id          uint64
	state       string
	pauseReason string
	callID      string
	device      string
	lastTouch   time.Time
}

// NewStateRecorder creates the agent history recorder.
func NewStateRecorder(store reports.HistoryStore, logger *slog.Logger) *StateRecorder {
	if logger == nil {
		logger = slog.Default()
	}
	return &StateRecorder{
		store:  store,
		logger: logger,
		now:    timebase.Now,
		wake:   make(chan struct{}, 1),
	}
}

// ApplyState implements schema.StateSink. Only device.state.changed batches
// contribute to agent history; other state types are ignored.
func (r *StateRecorder) ApplyState(domain, eventType string, changes []schema.StateChange) {
	if r == nil || eventType != schema.TypeDeviceState || len(changes) == 0 {
		return
	}
	now := r.now()
	updates := make([]stateUpdate, 0, len(changes))
	for _, change := range changes {
		userID := change.UserID
		if userID == 0 {
			continue
		}
		key := stateKey{domain: domain, userID: userID}
		if change.Action == schema.ActionRemove {
			updates = append(updates, stateUpdate{key: key, active: false, at: now})
			continue
		}
		var state schema.AgentState
		if err := json.Unmarshal(change.Item, &state); err != nil {
			continue
		}
		if state.UserID != 0 {
			key.userID = state.UserID
		}
		if state.Domain != "" {
			key.domain = events.NormalizeDomain(state.Domain)
		}
		cls := classifyEventState(state, now)
		if cls.State == reports.StateLoggedOut {
			updates = append(updates, stateUpdate{key: key, active: false, at: now})
			continue
		}
		updates = append(updates, stateUpdate{key: key, cls: cls, active: true, at: now})
	}
	if len(updates) == 0 {
		return
	}
	r.mu.Lock()
	if !r.closed {
		r.pending = append(r.pending, updates...)
	}
	r.mu.Unlock()
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

func classifyEventState(state schema.AgentState, now time.Time) Classification {
	view := telregistry.AgentView{
		UserID:              state.UserID,
		Domain:              state.Domain,
		ACDState:            telregistry.AcdState(state.ACDState),
		CurrentDeviceNumber: state.CurrentDeviceNumber,
		Registered:          state.Registered,
		Registrar:           state.Registrar,
		PauseReason:         state.PauseReason,
		StateSince:          state.StateSince,
		WrapUpUntil:         state.WrapUpUntil,
		NextEligibleAt:      state.NextEligibleAt,
		LastAssignedAt:      state.LastAssignedAt,
		LastCallEndedAt:     state.LastCallEndedAt,
		IdleSince:           state.IdleSince,
	}
	if state.Assignment != nil {
		view.Assignment = &telregistry.AcdAssignmentInfo{
			QueueName:    state.Assignment.QueueName,
			CallID:       state.Assignment.CallID,
			Node:         state.Assignment.Node,
			ConnectID:    state.Assignment.ConnectID,
			DeviceNumber: state.Assignment.DeviceNumber,
			OfferedAt:    state.Assignment.OfferedAt,
			ConnectedAt:  state.Assignment.ConnectedAt,
		}
	}
	return Classify(view, now)
}

// Run persists queued state changes until ctx is cancelled. Failed writes are
// retried in order without blocking the runtime event path.
func (r *StateRecorder) Run(ctx context.Context) {
	if r == nil || r.store == nil {
		return
	}
	defer func() {
		r.mu.Lock()
		r.closed = true
		r.pending = nil
		r.mu.Unlock()
	}()
	// Close stale rows before creating any new intervals. Skipping this step
	// after a transient database failure would leave the old open interval
	// overlapping every new interval written by this process.
	startupBackoff := recorderRetryInitial
	for {
		startCtx, cancel := context.WithTimeout(ctx, recorderWriteTimeout)
		closed, err := r.store.CloseStaleOpen(startCtx, "interrupted")
		cancel()
		if err == nil {
			if closed > 0 {
				r.logger.Info("closed stale agent intervals", "intervals", closed)
			}
			break
		}
		if ctx.Err() != nil {
			return
		}
		r.logger.Warn("close stale agent intervals failed", "error", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(startupBackoff):
		}
		startupBackoff *= 2
		if startupBackoff > recorderRetryMax {
			startupBackoff = recorderRetryMax
		}
	}

	open := make(map[stateKey]*recorderOpen)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	lastTouch := timebase.Now()
	backoff := recorderRetryInitial
	defer r.closeOpen(open)

	for {
		if err := r.drainPending(ctx, open); err != nil {
			if ctx.Err() != nil {
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			backoff *= 2
			if backoff > recorderRetryMax {
				backoff = recorderRetryMax
			}
			continue
		}
		backoff = recorderRetryInitial
		select {
		case <-ctx.Done():
			return
		case <-r.wake:
		case <-ticker.C:
			if r.now().Sub(lastTouch) >= recorderTouchEvery {
				lastTouch = r.now()
				r.touchOpen(ctx, open, lastTouch)
			}
		}
	}
}

func (r *StateRecorder) drainPending(ctx context.Context, open map[stateKey]*recorderOpen) error {
	for {
		r.mu.Lock()
		if len(r.pending) == 0 {
			r.mu.Unlock()
			return nil
		}
		update := r.pending[0]
		r.mu.Unlock()
		if err := r.applyUpdate(ctx, open, update); err != nil {
			return err
		}
		r.mu.Lock()
		if len(r.pending) > 0 {
			r.pending = r.pending[1:]
		}
		r.mu.Unlock()
	}
}

func (r *StateRecorder) applyUpdate(ctx context.Context, open map[stateKey]*recorderOpen, update stateUpdate) error {
	writeCtx, cancel := context.WithTimeout(ctx, recorderWriteTimeout)
	defer cancel()
	cur := open[update.key]
	if !update.active {
		if cur == nil {
			return nil
		}
		if err := r.store.CloseInterval(writeCtx, cur.id, update.at, "transition"); err != nil {
			return err
		}
		delete(open, update.key)
		return nil
	}
	if cur != nil && cur.state == update.cls.State && cur.pauseReason == update.cls.PauseReason &&
		cur.callID == update.cls.CallID && cur.device == update.cls.DeviceNumber {
		return nil
	}
	if cur != nil {
		if err := r.store.CloseInterval(writeCtx, cur.id, update.at, "transition"); err != nil {
			return err
		}
		delete(open, update.key)
	}
	id, err := r.store.CreateInterval(writeCtx, reports.StateInterval{
		Domain:       update.key.domain,
		UserID:       update.key.userID,
		DeviceNumber: update.cls.DeviceNumber,
		State:        update.cls.State,
		PauseReason:  update.cls.PauseReason,
		CallID:       update.cls.CallID,
		StartedAt:    update.at,
		LastSeenAt:   update.at,
	})
	if err != nil {
		return err
	}
	open[update.key] = &recorderOpen{
		id:          id,
		state:       update.cls.State,
		pauseReason: update.cls.PauseReason,
		callID:      update.cls.CallID,
		device:      update.cls.DeviceNumber,
		lastTouch:   update.at,
	}
	metrics.Counter("agent_history_intervals_created_total", nil).Add(1)
	return nil
}

func (r *StateRecorder) touchOpen(ctx context.Context, open map[stateKey]*recorderOpen, now time.Time) {
	if len(open) == 0 {
		return
	}
	keys := make([]stateKey, 0, len(open))
	for key := range open {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].domain == keys[j].domain {
			return keys[i].userID < keys[j].userID
		}
		return keys[i].domain < keys[j].domain
	})
	ids := make([]uint64, 0, len(keys))
	for _, key := range keys {
		item := open[key]
		if now.Sub(item.lastTouch) < recorderTouchEvery {
			continue
		}
		ids = append(ids, item.id)
		item.lastTouch = now
	}
	if len(ids) == 0 {
		return
	}
	writeCtx, cancel := context.WithTimeout(ctx, recorderWriteTimeout)
	defer cancel()
	if err := r.store.TouchIntervals(writeCtx, ids, now); err != nil {
		r.logger.Warn("touch agent intervals failed", "error", err)
		metrics.Counter("agent_history_write_failures_total", map[string]string{"op": "touch"}).Add(1)
	}
	metrics.Gauge("agent_history_open_intervals", nil).Store(int64(len(open)))
}

func (r *StateRecorder) closeOpen(open map[stateKey]*recorderOpen) {
	if len(open) == 0 {
		return
	}
	now := r.now()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	for key, item := range open {
		if err := r.store.CloseInterval(ctx, item.id, now, "shutdown"); err != nil {
			r.logger.Warn("close agent interval on shutdown failed", "interval_id", item.id, "error", err)
		}
		delete(open, key)
	}
}
