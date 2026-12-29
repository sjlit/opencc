package projector

import (
	"context"
	"encoding/json"
	"log/slog"
	"sort"
	"sync"

	"github.com/sjlit/opencc/internal/realtime/schema"

	teldomain "github.com/sjlit/opencc/internal/telephony/domain"
	teltypes "github.com/sjlit/opencc/internal/telephony/types"
)

// CallStateProjector turns immutable CallInfo updates from the runtime
// CallSink directly into versioned call.state.changed batches. Updates are
// coalesced per call in a non-blocking mailbox so JSON encoding and Hub fanout
// never run on the runtime event path.
type CallStateProjector struct {
	sink   schema.StateSink
	logger *slog.Logger

	mu      sync.Mutex
	pending map[string]callStatePending
	wake    chan struct{}
}

type callStatePending struct {
	domain string
	info   teltypes.CallInfo
	closed bool
}

func NewCallStateProjector(sink schema.StateSink, logger *slog.Logger) *CallStateProjector {
	if logger == nil {
		logger = slog.Default()
	}
	return &CallStateProjector{
		sink:    sink,
		logger:  logger,
		pending: make(map[string]callStatePending),
		wake:    make(chan struct{}, 1),
	}
}

func (p *CallStateProjector) CallUpdated(info teltypes.CallInfo) {
	p.enqueue(info, info.State == teltypes.StateEnded.String())
}

func (p *CallStateProjector) CallClosed(info teltypes.CallInfo) {
	p.enqueue(info, true)
}

func (p *CallStateProjector) enqueue(info teltypes.CallInfo, closed bool) {
	if p == nil || p.sink == nil {
		return
	}
	domain := teldomain.NormalizeDomain(info.Domain)
	if domain == "" || info.CallID == "" || info.Node == "" {
		return
	}
	key := info.Node + "\x00" + info.CallID
	p.mu.Lock()
	if existing, ok := p.pending[key]; ok && existing.closed && !closed {
		p.mu.Unlock()
		return
	}
	p.pending[key] = callStatePending{domain: domain, info: info, closed: closed}
	p.mu.Unlock()
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

// Run drains coalesced call updates until ctx is cancelled.
func (p *CallStateProjector) Run(ctx context.Context) {
	if p == nil {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-p.wake:
		}
		for {
			p.mu.Lock()
			if len(p.pending) == 0 {
				p.mu.Unlock()
				break
			}
			pending := p.pending
			p.pending = make(map[string]callStatePending)
			p.mu.Unlock()
			p.flush(pending)
		}
	}
}

func (p *CallStateProjector) flush(pending map[string]callStatePending) {
	byDomain := make(map[string][]string)
	for key, item := range pending {
		byDomain[item.domain] = append(byDomain[item.domain], key)
	}
	domains := make([]string, 0, len(byDomain))
	for domain := range byDomain {
		domains = append(domains, domain)
	}
	sort.Strings(domains)
	for _, domain := range domains {
		keys := byDomain[domain]
		sort.Strings(keys)
		changes := make([]schema.StateChange, 0, len(keys))
		for _, key := range keys {
			item := pending[key]
			info := item.info
			changeKey := info.Node + ":" + info.CallID
			if item.closed {
				userIDs, devices, queues := callStateMeta(info)
				changes = append(changes, schema.StateChange{
					Action:        schema.ActionRemove,
					Key:           changeKey,
					CallID:        info.CallID,
					UserIDs:       userIDs,
					DeviceNumbers: devices,
					QueueNames:    queues,
				})
				continue
			}
			raw, err := json.Marshal(info)
			if err != nil {
				if p.logger != nil {
					p.logger.Warn("marshal call state failed", "call_id", info.CallID, "error", err)
				}
				continue
			}
			userIDs, devices, queues := callStateMeta(info)
			changes = append(changes, schema.StateChange{
				Action:        schema.ActionUpsert,
				Key:           changeKey,
				Item:          raw,
				CallID:        info.CallID,
				UserIDs:       userIDs,
				DeviceNumbers: devices,
				QueueNames:    queues,
			})
		}
		if len(changes) > 0 {
			p.sink.ApplyState(domain, schema.TypeCallState, changes)
		}
	}
}

func callStateMeta(info teltypes.CallInfo) ([]uint64, []string, []string) {
	users := make([]uint64, 0, len(info.Legs))
	devices := make([]string, 0, len(info.Legs))
	queues := make([]string, 0, len(info.Legs))
	userSeen := make(map[uint64]struct{}, len(info.Legs))
	deviceSeen := make(map[string]struct{}, len(info.Legs))
	queueSeen := make(map[string]struct{}, len(info.Legs))
	for _, leg := range info.Legs {
		if leg.UserID > 0 {
			if _, ok := userSeen[leg.UserID]; !ok {
				userSeen[leg.UserID] = struct{}{}
				users = append(users, leg.UserID)
			}
		}
		if leg.DeviceNumber != "" {
			if _, ok := deviceSeen[leg.DeviceNumber]; !ok {
				deviceSeen[leg.DeviceNumber] = struct{}{}
				devices = append(devices, leg.DeviceNumber)
			}
		}
		if leg.QueueName != "" {
			if _, ok := queueSeen[leg.QueueName]; !ok {
				queueSeen[leg.QueueName] = struct{}{}
				queues = append(queues, leg.QueueName)
			}
		}
	}
	sort.Slice(users, func(i, j int) bool { return users[i] < users[j] })
	sort.Strings(devices)
	sort.Strings(queues)
	return users, devices, queues
}
