package projector

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"sort"
	"time"

	"github.com/sjlit/opencc/internal/realtime/schema"

	telapi "github.com/sjlit/opencc/internal/telephony/api"
)

// MonitorLister lists monitor sessions for a domain.
// *telephony.MonitorManager implements it.
type MonitorLister interface {
	List(ctx context.Context, domain string, all bool) []telapi.MonitorState
}

// MonitorStateProjectorOptions configures MonitorStateProjector.
type MonitorStateProjectorOptions struct {
	Domains []string
	Source  MonitorLister
	Sink    schema.StateSink
	Logger  *slog.Logger
}

// MonitorStateProjector projects monitor sessions into versioned
// monitor.state.changed batches on manager notifications.
type MonitorStateProjector struct {
	domains []string
	source  MonitorLister
	sink    schema.StateSink
	logger  *slog.Logger
	signal  *refreshSignal
	states  map[string]map[string]json.RawMessage
}

func NewMonitorStateProjector(opts MonitorStateProjectorOptions) *MonitorStateProjector {
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	return &MonitorStateProjector{
		domains: normalizeDomains(opts.Domains),
		source:  opts.Source,
		sink:    opts.Sink,
		logger:  opts.Logger,
		signal:  newRefreshSignal(),
		states:  make(map[string]map[string]json.RawMessage),
	}
}

func (w *MonitorStateProjector) Init(ctx context.Context) {
	if w == nil {
		return
	}
	for _, domain := range w.domains {
		w.refresh(ctx, domain)
	}
}

func (w *MonitorStateProjector) Run(ctx context.Context) {
	if w == nil {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-w.signal.wait():
			_, domains := w.signal.take(w.domains)
			for _, domain := range domains {
				if ctx.Err() != nil {
					return
				}
				w.refresh(ctx, domain)
			}
		}
	}
}

func (w *MonitorStateProjector) NotifyStateChanged(domain string) {
	if w == nil {
		return
	}
	w.signal.notify(domain)
}

func (w *MonitorStateProjector) refresh(ctx context.Context, domain string) {
	if w.source == nil || w.sink == nil {
		return
	}
	queryCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	sessions := w.source.List(queryCtx, domain, true)
	nextRaw := make(map[string]json.RawMessage, len(sessions))
	meta := make(map[string]monitorMeta, len(sessions))
	for _, state := range sessions {
		if state.ID == "" {
			continue
		}
		raw, err := json.Marshal(state)
		if err != nil {
			continue
		}
		nextRaw[state.ID] = raw
		seen := make(map[string]struct{}, 2)
		devices := make([]string, 0, 2)
		for _, number := range []string{state.SupervisorDeviceNumber, state.TargetDeviceNumber} {
			if number == "" {
				continue
			}
			if _, ok := seen[number]; ok {
				continue
			}
			seen[number] = struct{}{}
			devices = append(devices, number)
		}
		sort.Strings(devices)
		meta[state.ID] = monitorMeta{callID: state.TargetCallID, devices: devices}
	}
	prev := w.states[domain]
	ids := make(map[string]struct{}, len(nextRaw)+len(prev))
	for id := range nextRaw {
		ids[id] = struct{}{}
	}
	for id := range prev {
		ids[id] = struct{}{}
	}
	sorted := make([]string, 0, len(ids))
	for id := range ids {
		sorted = append(sorted, id)
	}
	sort.Strings(sorted)
	changes := make([]schema.StateChange, 0)
	for _, id := range sorted {
		next, hasNext := nextRaw[id]
		old, hadOld := prev[id]
		switch {
		case hasNext && hadOld:
			if bytes.Equal(old, next) {
				continue
			}
			m := meta[id]
			changes = append(changes, schema.StateChange{
				Action: schema.ActionUpsert, Key: id, Item: next,
				CallID: m.callID, DeviceNumbers: m.devices,
			})
		case hasNext:
			m := meta[id]
			changes = append(changes, schema.StateChange{
				Action: schema.ActionUpsert, Key: id, Item: next,
				CallID: m.callID, DeviceNumbers: m.devices,
			})
		case hadOld:
			changes = append(changes, schema.StateChange{Action: schema.ActionRemove, Key: id})
		}
	}
	w.states[domain] = nextRaw
	if len(changes) == 0 {
		return
	}
	w.sink.ApplyState(domain, schema.TypeMonitorState, changes)
}

type monitorMeta struct {
	callID  string
	devices []string
}
