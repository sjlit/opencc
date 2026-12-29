package projector

import (
	"context"
	"log/slog"
	"reflect"
	"sort"
	"strconv"

	"github.com/sjlit/opencc/internal/realtime/schema"
)

// LocalAgentDirectoryProjector publishes only agents that have local runtime
// state on this instance. Unlike AgentStateProjector it never fills missing
// directory users with logged_out defaults, so several instances can share a
// directory without overwriting each other's agents.
type LocalAgentDirectoryProjector struct {
	domains []string
	views   AgentViewSource
	sink    schema.StateSink
	logger  *slog.Logger
	signal  *refreshSignal
	states  map[string]map[uint64]schema.AgentState
}

type LocalAgentDirectoryOptions struct {
	Domains []string
	Views   AgentViewSource
	Sink    schema.StateSink
	Logger  *slog.Logger
}

func NewLocalAgentDirectoryProjector(opts LocalAgentDirectoryOptions) *LocalAgentDirectoryProjector {
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	return &LocalAgentDirectoryProjector{
		domains: normalizeDomains(opts.Domains),
		views:   opts.Views,
		sink:    opts.Sink,
		logger:  opts.Logger,
		signal:  newRefreshSignal(),
		states:  make(map[string]map[uint64]schema.AgentState),
	}
}

func (w *LocalAgentDirectoryProjector) Init(ctx context.Context) {
	if w == nil {
		return
	}
	w.refreshDomains(w.domains)
}

func (w *LocalAgentDirectoryProjector) Run(ctx context.Context) {
	if w == nil {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-w.signal.wait():
			_, domains := w.signal.take(w.domains)
			w.refreshDomains(uniqueDomains(domains))
		}
	}
}

func (w *LocalAgentDirectoryProjector) NotifyRuntimeChanged() {
	if w == nil {
		return
	}
	w.signal.notifyAll()
}

func (w *LocalAgentDirectoryProjector) refreshDomains(domains []string) {
	for _, domain := range domains {
		w.refreshDomain(domain)
	}
}

func (w *LocalAgentDirectoryProjector) refreshDomain(domain string) {
	if w == nil || w.sink == nil || w.views == nil {
		return
	}
	domain = normalizeDomain(domain)
	if domain == "" {
		return
	}
	candidates := make(map[uint64]schema.AgentState)
	for _, view := range w.views.Agents(domain) {
		item := schema.AgentState{UserID: view.UserID, Domain: domain}
		applyView(&item, view)
		candidates[view.UserID] = item
	}
	prev := w.states[domain]
	ids := make(map[uint64]struct{}, len(prev))
	for _, item := range candidates {
		ids[item.UserID] = struct{}{}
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
	if len(changes) > 0 {
		w.sink.ApplyState(domain, schema.TypeDeviceState, changes)
	}
}
