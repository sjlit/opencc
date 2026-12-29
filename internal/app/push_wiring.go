package app

import (
	"github.com/sjlit/opencc/internal/config"
	"github.com/sjlit/opencc/internal/realtime/schema"
	"github.com/sjlit/opencc/internal/telephony"
)

// callSinkFanout delivers immutable call snapshots to multiple sinks. Every
// sink must be non-blocking because the callbacks run on runtime callbacks.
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

type waitingChangeSinkFunc func(domain string)

func (f waitingChangeSinkFunc) WaitingChanged(domain string) {
	if f != nil {
		f(domain)
	}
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

// stateSinkFanout forwards one versioned state batch to multiple consumers,
// for example the push Hub and the report history recorder.
type stateSinkFanout struct {
	sinks []schema.StateSink
}

func newStateSinkFanout(sinks ...schema.StateSink) schema.StateSink {
	filtered := make([]schema.StateSink, 0, len(sinks))
	for _, sink := range sinks {
		if sink != nil {
			filtered = append(filtered, sink)
		}
	}
	return stateSinkFanout{sinks: filtered}
}

func (f stateSinkFanout) ApplyState(domain, eventType string, changes []schema.StateChange) {
	for _, sink := range f.sinks {
		sink.ApplyState(domain, eventType, changes)
	}
}
