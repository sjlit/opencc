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

const defaultCallStateInterval = 500 * time.Millisecond

// CallSnapshotSource provides active call snapshots for one domain.
// *telephony.Manager implements it via Snapshots(domain, node).
type CallSnapshotSource interface {
	Snapshots(domain, node string) []telephony.CallInfo
}

type CallStateWatcherOptions struct {
	Domains   []string
	Source    CallSnapshotSource
	Publisher events.Publisher
	Logger    *slog.Logger
	Interval  time.Duration
}

type callStateItem struct {
	key           string
	callID        string
	node          string
	raw           json.RawMessage
	userIDs       []uint64
	deviceNumbers []string
	queueNames    []string
}

// CallStateWatcher polls active call snapshots, diffs them and publishes
// call.state.changed upsert/remove events. It also serves snapshots for push
// subscriptions.
type CallStateWatcher struct {
	domains   []string
	source    CallSnapshotSource
	publisher events.Publisher
	logger    *slog.Logger
	interval  time.Duration

	mu          sync.Mutex
	states      map[string]map[string]callStateItem
	revisions   map[string]uint64
	initialized map[string]bool
}

func NewCallStateWatcher(opts CallStateWatcherOptions) *CallStateWatcher {
	interval := opts.Interval
	if interval <= 0 {
		interval = defaultCallStateInterval
	}
	return &CallStateWatcher{
		domains:     normalizeDomains(opts.Domains),
		source:      opts.Source,
		publisher:   opts.Publisher,
		logger:      opts.Logger,
		interval:    interval,
		states:      make(map[string]map[string]callStateItem),
		revisions:   make(map[string]uint64),
		initialized: make(map[string]bool),
	}
}

func (w *CallStateWatcher) Init(ctx context.Context) {
	if w == nil {
		return
	}
	for _, domain := range w.domains {
		items, err := w.fetch(domain)
		if err != nil {
			if w.logger != nil {
				w.logger.Warn("call state initial snapshot failed", "domain", domain, "error", err)
			}
			continue
		}
		w.apply(domain, items, false)
	}
}

func (w *CallStateWatcher) Run(ctx context.Context) {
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
				items, err := w.fetch(domain)
				if err != nil {
					if w.logger != nil {
						w.logger.Warn("call state poll failed", "domain", domain, "error", err)
					}
					continue
				}
				w.apply(domain, items, true)
			}
		}
	}
}

func (w *CallStateWatcher) fetch(domain string) (map[string]callStateItem, error) {
	result := make(map[string]callStateItem)
	if w.source == nil {
		return result, nil
	}
	infos := w.source.Snapshots(domain, "")
	for _, info := range infos {
		if info.CallID == "" || info.State == string(telephony.StateEnded) {
			continue
		}
		key := info.Node + ":" + info.CallID
		data, err := json.Marshal(info)
		if err != nil {
			if w.logger != nil {
				w.logger.Warn("marshal call snapshot failed", "call_id", info.CallID, "error", err)
			}
			continue
		}
		item := callStateItem{key: key, callID: info.CallID, node: info.Node, raw: data}
		userSeen := make(map[uint64]struct{}, 2)
		deviceSeen := make(map[string]struct{}, 2)
		queueSeen := make(map[string]struct{}, 2)
		for _, leg := range info.Legs {
			if leg.UserID > 0 {
				if _, ok := userSeen[leg.UserID]; !ok {
					userSeen[leg.UserID] = struct{}{}
					item.userIDs = append(item.userIDs, leg.UserID)
				}
			}
			if leg.DeviceNumber != "" {
				if _, ok := deviceSeen[leg.DeviceNumber]; !ok {
					deviceSeen[leg.DeviceNumber] = struct{}{}
					item.deviceNumbers = append(item.deviceNumbers, leg.DeviceNumber)
				}
			}
			if leg.QueueName != "" {
				if _, ok := queueSeen[leg.QueueName]; !ok {
					queueSeen[leg.QueueName] = struct{}{}
					item.queueNames = append(item.queueNames, leg.QueueName)
				}
			}
		}
		sort.Strings(item.deviceNumbers)
		sort.Strings(item.queueNames)
		sort.Slice(item.userIDs, func(i, j int) bool { return item.userIDs[i] < item.userIDs[j] })
		result[key] = item
	}
	return result, nil
}

func (w *CallStateWatcher) apply(domain string, current map[string]callStateItem, publish bool) {
	w.mu.Lock()
	prev := w.states[domain]
	initialized := w.initialized[domain]
	type change struct {
		action string
		item   callStateItem
	}
	var changes []change
	if initialized {
		keys := make([]string, 0, len(current)+len(prev))
		seen := make(map[string]struct{}, len(current)+len(prev))
		for key := range current {
			if _, ok := seen[key]; !ok {
				seen[key] = struct{}{}
				keys = append(keys, key)
			}
		}
		for key := range prev {
			if _, ok := seen[key]; !ok {
				seen[key] = struct{}{}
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
		payload := events.CallStateChange{
			Action:   item.action,
			Key:      item.item.key,
			CallID:   item.item.callID,
			Node:     item.item.node,
			Revision: revision,
		}
		if item.action == events.ActionUpsert {
			payload.UserIDs = item.item.userIDs
			payload.DeviceNumbers = item.item.deviceNumbers
			payload.QueueNames = item.item.queueNames
			payload.State = item.item.raw
		} else {
			// Remove events carry the removed snapshot metadata for matching.
			payload.UserIDs = item.item.userIDs
			payload.DeviceNumbers = item.item.deviceNumbers
			payload.QueueNames = item.item.queueNames
		}
		event, err := events.NewEvent(events.TypeCallState, domain, payload)
		if err != nil {
			if w.logger != nil {
				w.logger.Warn("build call.state.changed event failed", "call_id", item.item.callID, "error", err)
			}
			continue
		}
		if err := w.publisher.Publish(context.Background(), event); err != nil && w.logger != nil {
			w.logger.Debug("publish call.state.changed failed", "error", err)
		}
	}
}

// Snapshot returns the current active calls matching filter and the domain
// revision.
func (w *CallStateWatcher) Snapshot(domain string, filter events.Filter) ([]json.RawMessage, uint64) {
	if w == nil {
		return nil, 0
	}
	domain = normalizeDomain(domain)
	w.mu.Lock()
	defer w.mu.Unlock()
	states := w.states[domain]
	items := make([]json.RawMessage, 0, len(states))
	keys := make([]string, 0, len(states))
	for key := range states {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		item := states[key]
		if !filter.MatchCallState(item.callID, item.userIDs, item.deviceNumbers, item.queueNames) {
			continue
		}
		items = append(items, item.raw)
	}
	return items, w.revisions[domain]
}
