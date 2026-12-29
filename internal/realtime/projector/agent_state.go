package projector

import (
	"context"
	"encoding/json"
	"log/slog"
	"reflect"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/sjlit/opencc/internal/realtime/schema"

	telregistry "github.com/sjlit/opencc/internal/telephony/registry"

	"github.com/sjlit/opencc/internal/events"
	"github.com/sjlit/opencc/internal/identity"
)

// AgentViewSource is the runtime registry surface needed by the projector.
type AgentViewSource interface {
	Agents(domain string) []telregistry.AgentView
}

// UserLister supplies the agent directory. *identity.UserRepository implements
// it through ListUsers(ctx, domain).
type UserLister interface {
	ListUsers(ctx context.Context, domain string) ([]identity.User, error)
}

// AgentStateProjectorOptions configures AgentStateProjector.
type AgentStateProjectorOptions struct {
	Domains []string
	Views   AgentViewSource
	Users   UserLister
	Sink    schema.StateSink
	Logger  *slog.Logger
}

// AgentStateProjector projects the runtime registry and agent directory into
// versioned device.state.changed batches. It refreshes on explicit runtime and
// directory notifications (plus a timer for the next wrap-up/cooldown expiry)
// instead of polling on a ticker.
type AgentStateProjector struct {
	domains []string
	views   AgentViewSource
	users   UserLister
	sink    schema.StateSink
	logger  *slog.Logger

	signal *refreshSignal

	dirMu       sync.Mutex
	pendingDirs map[string]struct{}
	loadingDirs map[string]struct{}
	dirFailures map[string]int
	dirWake     chan struct{}
	dirResults  chan directoryLoadResult

	directory map[string]map[uint64]identity.User
	dirReady  map[string]bool
	states    map[string]map[uint64]schema.AgentState
	deadlines map[string]time.Time
	nextWake  time.Time
}

func NewAgentStateProjector(opts AgentStateProjectorOptions) *AgentStateProjector {
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	return &AgentStateProjector{
		domains:     normalizeDomains(opts.Domains),
		views:       opts.Views,
		users:       opts.Users,
		sink:        opts.Sink,
		logger:      opts.Logger,
		signal:      newRefreshSignal(),
		pendingDirs: make(map[string]struct{}),
		loadingDirs: make(map[string]struct{}),
		dirFailures: make(map[string]int),
		dirWake:     make(chan struct{}, 1),
		dirResults:  make(chan directoryLoadResult, 16),
		directory:   make(map[string]map[uint64]identity.User),
		dirReady:    make(map[string]bool),
		states:      make(map[string]map[uint64]schema.AgentState),
		deadlines:   make(map[string]time.Time),
	}
}

type directoryLoadResult struct {
	domain string
	users  map[uint64]identity.User
	err    error
}

// Init loads the directory and seeds the push state collections before
// subscriptions are accepted. A failed initial load is retried from Run.
func (w *AgentStateProjector) Init(ctx context.Context) {
	if w == nil {
		return
	}
	if w.users != nil {
		for _, domain := range w.domains {
			users, err := w.fetchDirectory(ctx, domain)
			if err != nil {
				if w.logger != nil {
					w.logger.Warn("agent state directory refresh failed", "domain", domain, "error", err)
				}
				w.scheduleDirectoryRetry(domain)
				continue
			}
			w.directory[domain] = users
			w.dirReady[domain] = true
		}
	}
	w.refreshDomains(w.domains)
}

// Run refreshes state on explicit notifications and deadline timers.
func (w *AgentStateProjector) Run(ctx context.Context) {
	if w == nil {
		return
	}
	timer := time.NewTimer(time.Hour)
	if !timer.Stop() {
		<-timer.C
	}
	defer timer.Stop()
	for {
		var timerC <-chan time.Time
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		if !w.nextWake.IsZero() {
			delay := time.Until(w.nextWake)
			if delay < 0 {
				delay = 0
			}
			timer.Reset(delay)
			timerC = timer.C
		}
		select {
		case <-ctx.Done():
			return
		case <-w.signal.wait():
			_, domains := w.signal.take(w.domains)
			w.refreshDomains(uniqueDomains(domains))
		case <-w.dirWake:
			w.startDirectoryLoads(ctx)
		case result := <-w.dirResults:
			w.dirMu.Lock()
			delete(w.loadingDirs, result.domain)
			if result.err == nil {
				delete(w.dirFailures, result.domain)
			}
			w.dirMu.Unlock()
			if result.err != nil {
				if w.logger != nil {
					w.logger.Warn("agent state directory refresh failed", "domain", result.domain, "error", result.err)
				}
				w.scheduleDirectoryRetry(result.domain)
			} else {
				w.directory[result.domain] = result.users
				w.dirReady[result.domain] = true
				w.refreshDomains([]string{result.domain})
			}
			w.startDirectoryLoads(ctx)
		case <-timerC:
			w.refreshDomains(w.domains)
		}
	}
}

// NotifyRuntimeChanged marks the runtime view dirty for the next refresh.
func (w *AgentStateProjector) NotifyRuntimeChanged() {
	if w == nil {
		return
	}
	w.signal.notifyAll()
}

// NotifyDirectoryChanged marks one domain's user directory dirty.
func (w *AgentStateProjector) NotifyDirectoryChanged(domain string) {
	if w == nil {
		return
	}
	domain = normalizeDomain(domain)
	if domain == "" {
		w.signal.notifyAll()
		return
	}
	w.dirMu.Lock()
	w.pendingDirs[domain] = struct{}{}
	w.dirMu.Unlock()
	select {
	case w.dirWake <- struct{}{}:
	default:
	}
}

// NotifyUserDirectoryChanged implements the HTTP API notifier interface.
func (w *AgentStateProjector) NotifyUserDirectoryChanged(domain string) {
	w.NotifyDirectoryChanged(domain)
}

func (w *AgentStateProjector) fetchDirectory(ctx context.Context, domain string) (map[uint64]identity.User, error) {
	if w.users == nil {
		return nil, nil
	}
	queryCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	users, err := w.users.ListUsers(queryCtx, domain)
	if err != nil {
		return nil, err
	}
	byID := make(map[uint64]identity.User, len(users))
	for _, user := range users {
		if !user.Enabled || !user.ACDEnabled {
			continue
		}
		byID[user.ID] = user
	}
	return byID, nil
}

// startDirectoryLoads launches one goroutine per pending domain so a slow or
// failing directory query cannot block runtime state refreshes in Run.
func (w *AgentStateProjector) startDirectoryLoads(ctx context.Context) {
	if w.users == nil {
		return
	}
	w.dirMu.Lock()
	domains := make([]string, 0, len(w.pendingDirs))
	for domain := range w.pendingDirs {
		if _, loading := w.loadingDirs[domain]; loading {
			continue
		}
		delete(w.pendingDirs, domain)
		w.loadingDirs[domain] = struct{}{}
		domains = append(domains, domain)
	}
	w.dirMu.Unlock()
	for _, domain := range domains {
		domain := domain
		go func() {
			users, err := w.fetchDirectory(ctx, domain)
			result := directoryLoadResult{domain: domain, users: users, err: err}
			select {
			case w.dirResults <- result:
			case <-ctx.Done():
			}
		}()
	}
}

func (w *AgentStateProjector) scheduleDirectoryRetry(domain string) {
	w.dirMu.Lock()
	w.dirFailures[domain]++
	attempt := w.dirFailures[domain]
	w.dirMu.Unlock()
	delay := 5 * time.Second
	for i := 1; i < attempt && delay < 30*time.Second; i++ {
		delay *= 2
		if delay > 30*time.Second {
			delay = 30 * time.Second
		}
	}
	time.AfterFunc(delay, func() { w.NotifyDirectoryChanged(domain) })
}

func (w *AgentStateProjector) refreshDomains(domains []string) {
	if len(domains) == 0 {
		return
	}
	for _, domain := range domains {
		domain = normalizeDomain(domain)
		if domain == "" {
			continue
		}
		candidates, deadline := w.buildCandidates(domain)
		w.applyCandidates(domain, candidates)
		if deadline.IsZero() {
			delete(w.deadlines, domain)
		} else {
			w.deadlines[domain] = deadline
		}
	}
	w.nextWake = time.Time{}
	for _, deadline := range w.deadlines {
		if w.nextWake.IsZero() || deadline.Before(w.nextWake) {
			w.nextWake = deadline
		}
	}
}

func (w *AgentStateProjector) buildCandidates(domain string) (map[uint64]schema.AgentState, time.Time) {
	var views []telregistry.AgentView
	if w.views != nil {
		views = w.views.Agents(domain)
	}
	viewByID := make(map[uint64]telregistry.AgentView, len(views))
	now := time.Now()
	var nextDeadline time.Time
	consider := func(at *time.Time) {
		if at == nil || !at.After(now) {
			return
		}
		if nextDeadline.IsZero() || at.Before(nextDeadline) {
			nextDeadline = *at
		}
	}
	for _, view := range views {
		viewByID[view.UserID] = view
		consider(view.WrapUpUntil)
		consider(view.NextEligibleAt)
		consider(view.RegistrationExpiresAt)
	}
	candidates := make(map[uint64]schema.AgentState)
	if w.users != nil && w.dirReady[domain] {
		for id, user := range w.directory[domain] {
			item := schema.AgentState{
				UserID:      id,
				Domain:      domain,
				Username:    user.Username,
				DisplayName: user.DisplayName,
				ACDState:    string(telregistry.AcdStateLoggedOut),
			}
			if view, ok := viewByID[id]; ok {
				applyView(&item, view)
			}
			candidates[id] = item
		}
		return candidates, nextDeadline
	}
	for id, view := range viewByID {
		item := schema.AgentState{UserID: id, Domain: domain}
		applyView(&item, view)
		candidates[id] = item
	}
	return candidates, nextDeadline
}

func (w *AgentStateProjector) applyCandidates(domain string, candidates map[uint64]schema.AgentState) {
	if w.sink == nil {
		return
	}
	prev := w.states[domain]
	ids := make(map[uint64]struct{}, len(candidates)+len(prev))
	for id := range candidates {
		ids[id] = struct{}{}
	}
	for id := range prev {
		ids[id] = struct{}{}
	}
	sorted := make([]uint64, 0, len(ids))
	for id := range ids {
		sorted = append(sorted, id)
	}
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	changes := make([]schema.StateChange, 0)
	for _, id := range sorted {
		next, hasNext := candidates[id]
		old, hadOld := prev[id]
		switch {
		case hasNext && hadOld:
			next.Revision = 0
			old.Revision = 0
			if reflect.DeepEqual(old, next) {
				continue
			}
			changes = append(changes, agentStateUpsert(next))
		case hasNext:
			changes = append(changes, agentStateUpsert(next))
		case hadOld:
			changes = append(changes, schema.StateChange{
				Action: schema.ActionRemove,
				Key:    strconv.FormatUint(id, 10),
				UserID: id,
			})
		}
	}
	w.states[domain] = candidates
	if len(changes) == 0 {
		return
	}
	w.sink.ApplyState(domain, schema.TypeDeviceState, changes)
}

func agentStateUpsert(state schema.AgentState) schema.StateChange {
	raw, _ := json.Marshal(state)
	devices := []string(nil)
	if state.CurrentDeviceNumber != "" {
		devices = []string{state.CurrentDeviceNumber}
	}
	return schema.StateChange{
		Action:        schema.ActionUpsert,
		Key:           strconv.FormatUint(state.UserID, 10),
		Item:          raw,
		UserID:        state.UserID,
		DeviceNumbers: devices,
	}
}

func applyView(item *schema.AgentState, view telregistry.AgentView) {
	if item.Domain == "" {
		item.Domain = view.Domain
	}
	item.ACDState = string(view.ACDState)
	item.CurrentDeviceNumber = view.CurrentDeviceNumber
	item.Registered = view.Registered
	item.Registrar = view.Registrar
	item.PauseReason = view.PauseReason
	item.StateSince = view.StateSince
	item.WrapUpUntil = copyTime(view.WrapUpUntil)
	item.NextEligibleAt = copyTime(view.NextEligibleAt)
	item.LastAssignedAt = copyTime(view.LastAssignedAt)
	item.LastCallEndedAt = copyTime(view.LastCallEndedAt)
	item.IdleSince = copyTime(view.IdleSince)
	item.WrapUpCallID = view.WrapUpCallID
	item.WrapUpQueueName = view.WrapUpQueueName
	item.LastCallID = view.LastCallID
	item.LastCallNode = view.LastCallNode
	item.LastQueueName = view.LastQueueName
	item.Stats = schema.AgentStats{
		Answered:    view.Stats.Answered,
		Missed:      view.Stats.Missed,
		TalkSeconds: view.Stats.TalkSeconds,
	}
	if view.Assignment != nil {
		item.Assignment = &schema.AgentAssignment{
			QueueName:    view.Assignment.QueueName,
			CallID:       view.Assignment.CallID,
			Node:         view.Assignment.Node,
			ConnectID:    view.Assignment.ConnectID,
			DeviceNumber: view.Assignment.DeviceNumber,
			OfferedAt:    view.Assignment.OfferedAt,
			AnsweredAt:   copyTime(view.Assignment.AnsweredAt),
			ConnectedAt:  copyTime(view.Assignment.ConnectedAt),
			Caller:       view.Assignment.Caller,
			Callee:       view.Assignment.Callee,
			Direction:    view.Assignment.Direction,
			EnqueuedAt:   copyTime(view.Assignment.EnqueuedAt),
			WaitSeconds:  view.Assignment.WaitSeconds,
		}
	}
}

func normalizeDomain(domain string) string {
	return events.NormalizeDomain(domain)
}

func normalizeDomains(domains []string) []string {
	return uniqueDomains(domains)
}

func uniqueDomains(domains []string) []string {
	seen := make(map[string]struct{}, len(domains))
	result := make([]string, 0, len(domains))
	for _, domain := range domains {
		normalized := normalizeDomain(domain)
		if normalized == "" {
			continue
		}
		if _, ok := seen[normalized]; ok {
			continue
		}
		seen[normalized] = struct{}{}
		result = append(result, normalized)
	}
	sort.Strings(result)
	return result
}
