package source

import (
	"context"
	"log/slog"
	"reflect"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/sjlit/opencc/internal/events"
	"github.com/sjlit/opencc/internal/store"
	"github.com/sjlit/opencc/internal/telephony"
)

const (
	defaultSourceInterval = 200 * time.Millisecond
	defaultDirRefresh     = 5 * time.Second
)

// AgentViewSource is the runtime registry surface needed by the watcher.
// *telephony.DeviceRegistry implements it through Agents(domain).
type AgentViewSource interface {
	Agents(domain string) []telephony.AgentView
}

// UserLister supplies the agent directory. *store.UserRepository implements
// it through ListUsers(ctx, domain).
type UserLister interface {
	ListUsers(ctx context.Context, domain string) ([]store.User, error)
}

// AgentStateWatcherOptions configures AgentStateWatcher.
type AgentStateWatcherOptions struct {
	Domains          []string
	Views            AgentViewSource
	Users            UserLister
	Publisher        events.Publisher
	Logger           *slog.Logger
	Interval         time.Duration
	DirectoryRefresh time.Duration
}

// AgentStateWatcher periodically builds complete agent/device state snapshots
// from the runtime registry and the agent directory. It diffs each scan
// against the previous result, publishes device.state.changed events for
// changed items, and serves snapshot queries for push subscriptions.
//
// Polling deliberately covers time-derived transitions (wrap-up expiry,
// cooldown eligibility, SIP registration expiry) without instrumenting every
// DeviceRegistry mutation path.
type AgentStateWatcher struct {
	domains          []string
	views            AgentViewSource
	users            UserLister
	publisher        events.Publisher
	logger           *slog.Logger
	interval         time.Duration
	directoryRefresh time.Duration

	mu          sync.Mutex
	directory   map[string]map[uint64]store.User
	dirReady    map[string]bool
	lastDir     time.Time
	states      map[string]map[uint64]events.AgentState
	revisions   map[string]uint64
	initialized map[string]bool
}

func NewAgentStateWatcher(opts AgentStateWatcherOptions) *AgentStateWatcher {
	interval := opts.Interval
	if interval <= 0 {
		interval = defaultSourceInterval
	}
	refresh := opts.DirectoryRefresh
	if refresh <= 0 {
		refresh = defaultDirRefresh
	}
	domains := normalizeDomains(opts.Domains)
	return &AgentStateWatcher{
		domains:          domains,
		views:            opts.Views,
		users:            opts.Users,
		publisher:        opts.Publisher,
		logger:           opts.Logger,
		interval:         interval,
		directoryRefresh: refresh,
		directory:        make(map[string]map[uint64]store.User),
		dirReady:         make(map[string]bool),
		states:           make(map[string]map[uint64]events.AgentState),
		revisions:        make(map[string]uint64),
		initialized:      make(map[string]bool),
	}
}

// Init loads the agent directory and seeds the state snapshot without
// publishing events. Call it before HTTP traffic starts so the first
// subscribe snapshot is immediately populated.
func (w *AgentStateWatcher) Init(ctx context.Context) {
	if w == nil {
		return
	}
	if w.users != nil {
		w.refreshDirectory(ctx)
	}
	w.scan(ctx, false)
}

// Run polls state changes until ctx is cancelled.
func (w *AgentStateWatcher) Run(ctx context.Context) {
	if w == nil {
		return
	}
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			w.tick(ctx)
		}
	}
}

func (w *AgentStateWatcher) tick(ctx context.Context) {
	if w.users != nil && w.directoryRefreshDue() {
		w.refreshDirectory(ctx)
	}
	w.scan(ctx, true)
}

func (w *AgentStateWatcher) directoryRefreshDue() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.lastDir.IsZero() || time.Since(w.lastDir) >= w.directoryRefresh
}

func (w *AgentStateWatcher) refreshDirectory(ctx context.Context) {
	if w.users == nil {
		return
	}
	loaded := make(map[string]map[uint64]store.User, len(w.domains))
	ready := make(map[string]bool, len(w.domains))
	for _, domain := range w.domains {
		users, err := w.users.ListUsers(ctx, domain)
		if err != nil {
			if w.logger != nil {
				w.logger.Warn("agent state directory refresh failed", "domain", domain, "error", err)
			}
			continue
		}
		byID := make(map[uint64]store.User, len(users))
		for _, user := range users {
			if !user.Enabled || !user.ACDEnabled || user.Role != store.UserRoleAgent {
				continue
			}
			byID[user.ID] = user
		}
		loaded[domain] = byID
		ready[domain] = true
	}
	w.mu.Lock()
	for domain, users := range loaded {
		w.directory[domain] = users
	}
	for domain := range ready {
		w.dirReady[domain] = true
	}
	w.lastDir = time.Now()
	w.mu.Unlock()
}

// Snapshot returns the current matching agent states and the domain revision.
func (w *AgentStateWatcher) Snapshot(domain string, filter events.Filter) ([]events.AgentState, uint64) {
	if w == nil {
		return nil, 0
	}
	domain = normalizeDomain(domain)
	w.mu.Lock()
	defer w.mu.Unlock()
	states := w.states[domain]
	items := make([]events.AgentState, 0, len(states))
	for _, state := range states {
		if !filter.MatchAgent(state.UserID, state.CurrentDeviceNumber) {
			continue
		}
		items = append(items, state)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].UserID < items[j].UserID })
	return items, w.revisions[domain]
}

func (w *AgentStateWatcher) scan(ctx context.Context, publish bool) {
	if w == nil {
		return
	}
	for _, domain := range w.domains {
		if err := ctx.Err(); err != nil {
			return
		}
		candidates := w.buildCandidates(ctx, domain)
		w.applyCandidates(domain, candidates, publish)
	}
}

func (w *AgentStateWatcher) buildCandidates(ctx context.Context, domain string) map[uint64]events.AgentState {
	var views []telephony.AgentView
	if w.views != nil {
		views = w.views.Agents(domain)
	}
	viewByID := make(map[uint64]telephony.AgentView, len(views))
	for _, view := range views {
		viewByID[view.UserID] = view
	}
	w.mu.Lock()
	users := w.directory[domain]
	ready := w.dirReady[domain]
	w.mu.Unlock()

	candidates := make(map[uint64]events.AgentState)
	if w.users != nil && ready {
		for id, user := range users {
			item := events.AgentState{
				UserID:      id,
				Domain:      domain,
				Username:    user.Username,
				DisplayName: user.DisplayName,
				ACDState:    string(telephony.AcdLoggedOut),
			}
			if view, ok := viewByID[id]; ok {
				applyView(&item, view)
			}
			candidates[id] = item
		}
		return candidates
	}
	// Fallback when no directory is configured (or the very first directory
	// load failed): expose the runtime registry entries only.
	for id, view := range viewByID {
		item := events.AgentState{UserID: id, Domain: domain}
		applyView(&item, view)
		candidates[id] = item
	}
	return candidates
}

func (w *AgentStateWatcher) applyCandidates(domain string, candidates map[uint64]events.AgentState, publish bool) {
	type change struct {
		action string
		prev   events.AgentState
		next   events.AgentState
		key    uint64
	}
	var changes []change
	w.mu.Lock()
	initialized := w.initialized[domain]
	prev := w.states[domain]
	w.mu.Unlock()
	if initialized {
		for id, next := range candidates {
			old, ok := prev[id]
			if ok && agentStateEqual(old, next) {
				continue
			}
			changes = append(changes, change{action: events.ActionUpsert, prev: old, next: next, key: id})
		}
		for id, old := range prev {
			if _, ok := candidates[id]; !ok {
				changes = append(changes, change{action: events.ActionRemove, prev: old, key: id})
			}
		}
	}

	if len(changes) == 0 {
		if initialized {
			return
		}
		w.mu.Lock()
		w.states[domain] = candidates
		if _, ok := w.revisions[domain]; !ok {
			w.revisions[domain] = 0
		}
		w.initialized[domain] = true
		w.mu.Unlock()
		return
	}

	sort.Slice(changes, func(i, j int) bool { return changes[i].key < changes[j].key })
	var revision uint64
	w.mu.Lock()
	revision = w.revisions[domain] + 1
	w.revisions[domain] = revision
	w.initialized[domain] = true
	nextStates := make(map[uint64]events.AgentState, len(candidates))
	for id, item := range candidates {
		old, existed := prev[id]
		if existed && agentStateEqual(old, item) {
			item.Revision = old.Revision
		} else {
			item.Revision = revision
		}
		nextStates[id] = item
	}
	w.states[domain] = nextStates
	w.mu.Unlock()

	if !publish || w.publisher == nil {
		return
	}
	for _, item := range changes {
		payload := events.AgentStateChange{
			Action:   item.action,
			Key:      strconv.FormatUint(item.key, 10),
			UserID:   item.key,
			Revision: revision,
		}
		if item.action == events.ActionUpsert {
			stateCopy := candidates[item.key]
			stateCopy.Revision = revision
			payload.State = &stateCopy
			payload.DeviceNumber = stateCopy.CurrentDeviceNumber
		} else {
			payload.DeviceNumber = item.prev.CurrentDeviceNumber
		}
		event, err := events.NewEvent(events.TypeDeviceState, domain, payload)
		if err != nil {
			if w.logger != nil {
				w.logger.Warn("build device.state.changed event failed", "domain", domain, "user_id", item.key, "error", err)
			}
			continue
		}
		if err := w.publisher.Publish(context.Background(), event); err != nil && w.logger != nil {
			w.logger.Debug("publish device.state.changed failed", "error", err)
		}
	}
}

func applyView(item *events.AgentState, view telephony.AgentView) {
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
	item.Stats = events.AgentStats{
		Answered:    view.Stats.Answered,
		Missed:      view.Stats.Missed,
		TalkSeconds: view.Stats.TalkSeconds,
	}
	if view.Assignment != nil {
		item.Assignment = &events.AgentAssignment{
			QueueName:    view.Assignment.QueueName,
			CallID:       view.Assignment.CallID,
			Node:         view.Assignment.Node,
			ConnectID:    view.Assignment.ConnectID,
			DeviceNumber: view.Assignment.DeviceNumber,
			OfferedAt:    view.Assignment.OfferedAt,
			ConnectedAt:  copyTime(view.Assignment.ConnectedAt),
		}
	}
}

func agentStateEqual(a, b events.AgentState) bool {
	a.Revision = 0
	b.Revision = 0
	return reflect.DeepEqual(a, b)
}

func normalizeDomain(domain string) string {
	return events.NormalizeDomain(domain)
}

func normalizeDomains(domains []string) []string {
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
	return result
}
