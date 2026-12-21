package app

import (
	"context"
	"encoding/json"

	"github.com/sjlit/opencc/internal/config"
	"github.com/sjlit/opencc/internal/events"
	"github.com/sjlit/opencc/internal/events/source"
	"github.com/sjlit/opencc/internal/push"
	"github.com/sjlit/opencc/internal/telephony"
)

// callSinkFanout delivers immutable call snapshots to multiple sinks. Every
// sink must be non-blocking because the callbacks run on Call actor goroutines.
type callSinkFanout struct {
	sinks []telephony.CallSink
}

func newCallSinkFanout(sinks ...telephony.CallSink) *callSinkFanout {
	filtered := make([]telephony.CallSink, 0, len(sinks))
	for _, sink := range sinks {
		if sink != nil {
			filtered = append(filtered, sink)
		}
	}
	return &callSinkFanout{sinks: filtered}
}

func (f *callSinkFanout) CallUpdated(info telephony.CallInfo) {
	if f == nil {
		return
	}
	for _, sink := range f.sinks {
		sink.CallUpdated(info)
	}
}

func (f *callSinkFanout) CallClosed(info telephony.CallInfo) {
	if f == nil {
		return
	}
	for _, sink := range f.sinks {
		sink.CallClosed(info)
	}
}

type agentSnapshotProvider struct {
	watcher *source.AgentStateWatcher
}

func (p agentSnapshotProvider) Snapshot(_ context.Context, domain, _ string, filter events.Filter) (push.Snapshot, error) {
	states, revision := p.watcher.Snapshot(domain, filter)
	items := make([]json.RawMessage, 0, len(states))
	for i := range states {
		data, err := json.Marshal(states[i])
		if err != nil {
			return push.Snapshot{}, err
		}
		items = append(items, data)
	}
	return push.Snapshot{Items: items, Revision: revision}, nil
}

type queueWaitingSnapshotProvider struct {
	watcher *source.QueueWaitingWatcher
}

func (p queueWaitingSnapshotProvider) Snapshot(_ context.Context, domain, _ string, filter events.Filter) (push.Snapshot, error) {
	items, revision := p.watcher.Snapshot(domain, filter)
	encoded := make([]json.RawMessage, 0, len(items))
	for i := range items {
		data, err := json.Marshal(items[i])
		if err != nil {
			return push.Snapshot{}, err
		}
		encoded = append(encoded, data)
	}
	return push.Snapshot{Items: encoded, Revision: revision}, nil
}

func pushDomains(cfg *config.Config) []string {
	if cfg == nil {
		return nil
	}
	seen := make(map[string]struct{})
	result := make([]string, 0, len(cfg.Telephony.Domains)+1)
	add := func(domain string) {
		normalized := telephony.NormalizeDomain(domain)
		if normalized == "" {
			return
		}
		if _, ok := seen[normalized]; ok {
			return
		}
		seen[normalized] = struct{}{}
		result = append(result, normalized)
	}
	for _, domain := range cfg.Telephony.Domains {
		add(domain.Name)
	}
	if len(result) == 0 {
		defaultDomain := cfg.Telephony.DefaultDomain
		if telephony.NormalizeDomain(defaultDomain) == "" {
			defaultDomain = "default"
		}
		add(defaultDomain)
	}
	return result
}
