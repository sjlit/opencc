package source

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/sjlit/opencc/internal/events"
	"github.com/sjlit/opencc/internal/telephony"
)

const defaultMonitorStateInterval = 500 * time.Millisecond

// MonitorLister lists monitor sessions for a domain.
// *telephony.MonitorManager implements it.
type MonitorLister interface {
	List(ctx context.Context, domain string, all bool) []telephony.MonitorState
}

type MonitorStateWatcherOptions struct {
	Domains   []string
	Source    MonitorLister
	Publisher events.Publisher
	Logger    *slog.Logger
	Interval  time.Duration
}

type monitorStateItem struct {
	key           string
	callID        string
	raw           json.RawMessage
	deviceNumbers []string
}

// MonitorStateWatcher polls monitor sessions and publishes
// monitor.state.changed upsert/remove events with snapshot support.
type MonitorStateWatcher struct {
	domains   []string
	source    MonitorLister
	publisher events.Publisher
	logger    *slog.Logger
	interval  time.Duration

	mu          sync.Mutex
	states      map[string]map[string]monitorStateItem
	revisions   map[string]uint64
	initialized map[string]bool
}

func NewMonitorStateWatcher(opts MonitorStateWatcherOptions) *MonitorStateWatcher {
	interval := opts.Interval
	if interval <= 0 {
		interval = defaultMonitorStateInterval
	}
	return &MonitorStateWatcher{
		domains:     normalizeDomains(opts.Domains),
		source:      opts.Source,
		publisher:   opts.Publisher,
		logger:      opts.Logger,
		interval:    interval,
		states:      make(map[string]map[string]monitorStateItem),
		revisions:   make(map[string]uint64),
		initialized: make(map[string]bool),
	}
}

func (w *MonitorStateWatcher) Init(ctx context.Context) {
	if w == nil {
		return
	}
	for _, domain := range w.domains {
		items, err := w.fetch(ctx, domain)
		if err != nil {
			if w.logger != nil {
				w.logger.Warn("monitor state initial snapshot failed", "domain", domain, "error", err)
			}
			continue
		}
		w.apply(domain, items, false)
	}
}

func (w *MonitorStateWatcher) Run(ctx context.Context) {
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
			for _, domain := range w.domains {
				if ctx.Err() != nil {
					return
				}
				items, err := w.fetch(ctx, domain)
				if err != nil {
					continue
				}
				w.apply(domain, items, true)
			}
		}
	}
}

func (w *MonitorStateWatcher) fetch(ctx context.Context, domain string) (map[string]monitorStateItem, error) {
	result := make(map[string]monitorStateItem)
	if w.source == nil {
		return result, nil
	}
	sessions := w.source.List(ctx, domain, true)
	for _, state := range sessions {
		if state.ID == "" {
			continue
		}
		data, err := json.Marshal(state)
		if err != nil {
			continue
		}
		item := monitorStateItem{
			key:    state.ID,
			callID: state.TargetCallID,
			raw:    data,
		}
		seen := make(map[string]struct{}, 2)
		if state.SupervisorDeviceNumber != "" {
			seen[state.SupervisorDeviceNumber] = struct{}{}
			item.deviceNumbers = append(item.deviceNumbers, state.SupervisorDeviceNumber)
		}
		if state.TargetDeviceNumber != "" {
			if _, ok := seen[state.TargetDeviceNumber]; !ok {
				item.deviceNumbers = append(item.deviceNumbers, state.TargetDeviceNumber)
			}
		}
		sort.Strings(item.deviceNumbers)
		result[state.ID] = item
	}
	return result, nil
}

func (w *MonitorStateWatcher) apply(domain string, current map[string]monitorStateItem, publish bool) {
	w.mu.Lock()
	prev := w.states[domain]
	initialized := w.initialized[domain]
	type change struct {
		action string
		item   monitorStateItem
	}
	var changes []change
	if initialized {
		keys := make([]string, 0, len(current)+len(prev))
		seen := make(map[string]struct{}, len(current)+len(prev))
		for key := range current {
			seen[key] = struct{}{}
			keys = append(keys, key)
		}
		for key := range prev {
			if _, ok := seen[key]; !ok {
				keys = append(keys, key)
			}
		}
		sort.Strings(keys)
		for _, key := range keys {
			next, okNext := current[key]
			old, okOld := prev[key]
			switch {
			case okNext && okOld && bytes.Equal(old.raw, next.raw):
				continue
			case okNext:
				changes = append(changes, change{action: events.ActionUpsert, item: next})
			case okOld:
				changes = append(changes, change{action: events.ActionRemove, item: old})
			}
		}
	}
	if len(changes) == 0 {
		if !initialized {
			w.states[domain] = current
			if _, ok := w.revisions[domain]; !ok {
				w.revisions[domain] = 0
			}
			w.initialized[domain] = true
		}
		w.mu.Unlock()
		return
	}
	revision := w.revisions[domain] + 1
	w.revisions[domain] = revision
	w.states[domain] = current
	w.initialized[domain] = true
	w.mu.Unlock()

	if !publish || w.publisher == nil {
		return
	}
	for _, item := range changes {
		payload := events.MonitorStateChange{
			Action:        item.action,
			Key:           item.item.key,
			CallID:        item.item.callID,
			DeviceNumbers: item.item.deviceNumbers,
			Revision:      revision,
		}
		if item.action == events.ActionUpsert {
			payload.State = item.item.raw
		}
		event, err := events.NewEvent(events.TypeMonitorState, domain, payload)
		if err != nil {
			continue
		}
		if err := w.publisher.Publish(context.Background(), event); err != nil && w.logger != nil {
			w.logger.Debug("publish monitor.state.changed failed", "error", err)
		}
	}
}

func (w *MonitorStateWatcher) Snapshot(domain string, filter events.Filter) ([]json.RawMessage, uint64) {
	if w == nil {
		return nil, 0
	}
	domain = normalizeDomain(domain)
	w.mu.Lock()
	defer w.mu.Unlock()
	states := w.states[domain]
	keys := make([]string, 0, len(states))
	for key := range states {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	items := make([]json.RawMessage, 0, len(keys))
	for _, key := range keys {
		item := states[key]
		if !filter.MatchMonitorState(item.callID, item.deviceNumbers) {
			continue
		}
		items = append(items, item.raw)
	}
	return items, w.revisions[domain]
}
