package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/sjlit/opencc/internal/acd"
	"github.com/sjlit/opencc/internal/config"
	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/metrics"
	"github.com/sjlit/opencc/internal/telephony"
)

// Node recovery follows a clean-slate policy: when call-state continuity cannot
// be proven (process startup, ESL reconnect, event-ingress failure or a stale
// node), all local calls on the node are closed and every channel on the node
// is hung up before the node becomes ready again.
//
// The supported production shape is one opencc + one dedicated FreeSWITCH node;
// therefore cleanup hangs up every channel on configured nodes. A shared node
// must not enable this policy without adding a managed-channel filter.

var (
	errNodeDisconnected = errors.New("freeswitch node is not connected")

	recoveryPollInterval   = 100 * time.Millisecond
	recoveryQuietPeriod    = 500 * time.Millisecond
	recoveryRetryDelay     = time.Second
	recoveryStatusInterval = 200 * time.Millisecond
)

type nodeRecovery struct {
	cfg        *config.Config
	logger     *slog.Logger
	nodes      *esl.NodeManager
	calls      *telephony.Manager
	acd        acd.Manager
	singleNode bool

	syncRegistrations  func(ctx context.Context, node string) error
	retryRegistrations func(ctx context.Context, node string)
	onReady            func(node string)

	mu      sync.Mutex
	states  map[string]string
	running map[string]bool
	rerun   map[string]bool
	wake    map[string]chan struct{}
}

const (
	nodeStateRecovering = "recovering"
	nodeStateReady      = "ready"
)

func newNodeRecovery(
	cfg *config.Config,
	logger *slog.Logger,
	nodes *esl.NodeManager,
	calls *telephony.Manager,
	acdMgr acd.Manager,
) *nodeRecovery {
	if logger == nil {
		logger = slog.Default()
	}
	r := &nodeRecovery{
		cfg:     cfg,
		logger:  logger,
		nodes:   nodes,
		calls:   calls,
		acd:     acdMgr,
		states:  make(map[string]string),
		running: make(map[string]bool),
		rerun:   make(map[string]bool),
		wake:    make(map[string]chan struct{}),
	}
	if cfg != nil {
		enabled := 0
		for _, node := range cfg.FreeSWITCH.Nodes {
			if !node.IsEnabled() {
				continue
			}
			enabled++
			r.states[node.Name] = nodeStateRecovering
			r.wake[node.Name] = make(chan struct{}, 1)
			if calls != nil {
				calls.SetNodeReady(node.Name, false)
			}
		}
		r.singleNode = enabled <= 1
	}
	return r
}

// AllReady reports whether every configured node has completed recovery.
// It is used by /readyz and by the /fs/xml dialplan gate.
func (r *nodeRecovery) AllReady() bool {
	if r == nil {
		return true
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, state := range r.states {
		if state != nodeStateReady {
			return false
		}
	}
	return true
}

func (r *nodeRecovery) NodeState(node string) string {
	if r == nil {
		return nodeStateReady
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if state, ok := r.states[node]; ok {
		return state
	}
	return nodeStateReady
}

func (r *nodeRecovery) isReady(node string) bool {
	return r.NodeState(node) == nodeStateReady
}

// Run starts the recovery workers and reacts to reconnects and disconnects.
func (r *nodeRecovery) Run(ctx context.Context) {
	if r == nil || r.nodes == nil {
		return
	}
	r.mu.Lock()
	nodes := make([]string, 0, len(r.states))
	for node := range r.states {
		nodes = append(nodes, node)
	}
	r.mu.Unlock()
	if len(nodes) == 0 {
		return
	}
	var wg sync.WaitGroup
	for _, node := range nodes {
		node := node
		r.mu.Lock()
		r.running[node] = true
		r.states[node] = nodeStateRecovering
		r.rerun[node] = false
		r.mu.Unlock()
		if r.calls != nil {
			r.calls.SetNodeReady(node, false)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			r.worker(ctx, node)
		}()
	}
	ticker := time.NewTicker(recoveryStatusInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			wg.Wait()
			return
		case node := <-r.nodes.ReconnectEvents():
			if node == "" {
				continue
			}
			r.triggerRecovery(node)
		case <-ticker.C:
			for _, node := range nodes {
				client, ok := r.nodes.Get(node)
				if !ok {
					continue
				}
				if r.isReady(node) && !client.Connected() {
					r.logger.Warn("freeswitch node disconnected; entering recovery", "node", node)
					r.triggerRecovery(node)
				}
			}
		}
	}
}

func (r *nodeRecovery) triggerRecovery(node string) {
	if r == nil || node == "" {
		return
	}
	r.mu.Lock()
	ch, ok := r.wake[node]
	if !ok {
		r.mu.Unlock()
		return
	}
	r.states[node] = nodeStateRecovering
	if r.running[node] {
		r.rerun[node] = true
		r.mu.Unlock()
		if r.calls != nil {
			r.calls.SetNodeReady(node, false)
		}
		select {
		case ch <- struct{}{}:
		default:
		}
		return
	}
	r.running[node] = true
	r.rerun[node] = false
	r.mu.Unlock()
	if r.calls != nil {
		r.calls.SetNodeReady(node, false)
		r.clearNodeRegistrations(node)
	}
	select {
	case ch <- struct{}{}:
	default:
	}
}

func (r *nodeRecovery) worker(ctx context.Context, node string) {
	for {
		if ctx.Err() != nil {
			return
		}
		recovering := true
		for recovering {
			if ctx.Err() != nil {
				return
			}
			err := r.recoverNodeOnce(ctx, node)
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				if !errors.Is(err, errNodeDisconnected) {
					metrics.Counter("node_recovery_failures_total", map[string]string{"node": node}).Add(1)
					r.logger.Warn("node recovery failed; retrying", "node", node, "error", err)
				}
				if !r.waitRetry(ctx, node) {
					return
				}
				continue
			}
			recovering = !r.completeRecovery(node)
			if recovering {
				// A reconnect or disconnect raced the cleanup. Stay in the
				// recovery loop and prove the node clean again.
				r.logger.Info("node recovery invalidated by concurrent event; retrying", "node", node)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-r.wake[node]:
			// New recovery request after the node became ready.
		}
	}
}

// completeRecovery marks the node ready only if no new recovery trigger and
// no disconnect arrived while cleanup was running.
func (r *nodeRecovery) completeRecovery(node string) bool {
	client, ok := r.nodes.Get(node)
	if !ok || client == nil || !client.Connected() {
		if r.calls != nil {
			r.calls.SetNodeReady(node, false)
		}
		return false
	}
	r.mu.Lock()
	if r.rerun[node] {
		r.rerun[node] = false
		r.mu.Unlock()
		if r.calls != nil {
			r.calls.SetNodeReady(node, false)
		}
		return false
	}
	// Drain a stale wake left by a trigger that raced cleanup; otherwise the
	// worker would immediately start another recovery after becoming ready.
	select {
	case <-r.wake[node]:
	default:
	}
	// Enable the manager before publishing ready: the /fs/xml dialplan gate
	// opens as soon as the node state becomes ready, so a new call must never
	// reach the node while the manager still drops its events.
	if r.calls != nil {
		r.calls.SetNodeReady(node, true)
	}
	r.states[node] = nodeStateReady
	r.running[node] = false
	r.mu.Unlock()
	metrics.Counter("node_recovery_completed_total", map[string]string{"node": node}).Add(1)
	r.logger.Info("freeswitch node recovered and ready", "node", node)
	r.mu.Lock()
	onReady := r.onReady
	r.mu.Unlock()
	if onReady != nil {
		onReady(node)
	}
	return true
}

// recoverNodeOnce performs one complete clean-slate cleanup. It returns nil
// only after every channel has been hung up and a quiet period passed with no
// channels; otherwise the worker retries while the node stays recovering.
func (r *nodeRecovery) recoverNodeOnce(ctx context.Context, node string) error {
	client, ok := r.nodes.Get(node)
	if !ok || client == nil || !client.Connected() {
		return errNodeDisconnected
	}
	if r.calls != nil {
		r.calls.SetNodeReady(node, false)
		// Stop ACD/API availability checks from dispatching work while the node
		// has no trustworthy call state.
		r.clearNodeRegistrations(node)
	}
	metrics.Counter("node_recovery_started_total", map[string]string{"node": node}).Add(1)

	// Mark ACD waiters before closing calls so queue attempts are attributed to
	// the node recovery rather than caller abandonment.
	if r.calls != nil {
		snapshots := r.calls.Snapshots("", node)
		keys := make(map[telephony.CallKey]struct{}, len(snapshots))
		for _, info := range snapshots {
			keys[telephony.CallKey{Node: node, ID: info.CallID}] = struct{}{}
		}
		if r.acd != nil && len(keys) > 0 {
			r.acd.MarkNodeRestartCalls(keys)
		}
		if err := r.calls.CloseNode(ctx, node, "node_reconnect"); err != nil {
			return err
		}
	}

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		quietSince := time.Time{}
		for {
			queryCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
			channels, err := client.Channels(queryCtx)
			cancel()
			if err != nil {
				return fmt.Errorf("list channels: %w", err)
			}
			if len(channels) == 0 {
				if quietSince.IsZero() {
					quietSince = time.Now()
				} else if time.Since(quietSince) >= recoveryQuietPeriod {
					break
				}
			} else {
				quietSince = time.Time{}
				for _, channel := range channels {
					if channel.UUID == "" {
						continue
					}
					hangupCtx, hangupCancel := context.WithTimeout(ctx, 2*time.Second)
					hangupErr := client.Hangup(hangupCtx, channel.UUID, "ORPHAN_RECOVERY")
					hangupCancel()
					if hangupErr != nil && !esl.IsGoneChannel(hangupErr) {
						r.logger.Warn("recovery channel hangup failed",
							"node", node, "channel_uuid", channel.UUID, "error", hangupErr)
					}
				}
			}
			if !sleepContext(ctx, recoveryPollInterval) {
				return ctx.Err()
			}
		}

		// All old calls/channels are gone. Clear leftover reservations before
		// enabling event ingestion for the final race guard.
		if r.calls != nil {
			r.calls.ReleaseNodeDevices(node)
		}

		// Final race guard: enable event ingestion, then check once more.
		// Channels created after the quiet window are tracked by the manager;
		// any channel without a local leg is an untracked leftover and is hung
		// up before the node can become ready. This also covers deployments
		// where the /fs/xml dialplan gate is not enabled.
		if r.calls != nil {
			r.calls.SetNodeReady(node, true)
		}
		queryCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		channels, err := client.Channels(queryCtx)
		cancel()
		if err != nil {
			if r.calls != nil {
				r.calls.SetNodeReady(node, false)
			}
			return fmt.Errorf("final channel check: %w", err)
		}
		localLegs := make(map[string]struct{})
		if r.calls != nil {
			for _, info := range r.calls.Snapshots("", node) {
				for _, leg := range info.Legs {
					if leg.LegID != "" {
						localLegs[leg.LegID] = struct{}{}
					}
				}
			}
		}
		untracked := 0
		for _, channel := range channels {
			if channel.UUID == "" {
				continue
			}
			if _, ok := localLegs[channel.UUID]; ok {
				continue
			}
			untracked++
			hangupCtx, hangupCancel := context.WithTimeout(ctx, 2*time.Second)
			hangupErr := client.Hangup(hangupCtx, channel.UUID, "ORPHAN_RECOVERY")
			hangupCancel()
			if hangupErr != nil && !esl.IsGoneChannel(hangupErr) {
				r.logger.Warn("recovery final channel hangup failed",
					"node", node, "channel_uuid", channel.UUID, "error", hangupErr)
			}
		}
		if untracked == 0 {
			break
		}
		// New calls were tracked during the guard; close them too before the
		// next cleanup pass so no local call outlives its hung-up channel.
		if r.calls != nil {
			r.calls.SetNodeReady(node, false)
			if err := r.calls.CloseNode(ctx, node, "node_reconnect"); err != nil {
				return err
			}
		}
		if !sleepContext(ctx, recoveryPollInterval) {
			return ctx.Err()
		}
	}
	if r.syncRegistrations != nil {
		if err := r.syncRegistrations(ctx, node); err != nil {
			r.logger.Warn("registration sync after recovery failed", "node", node, "error", err)
			if r.retryRegistrations != nil {
				go r.retryRegistrations(ctx, node)
			}
		}
	}
	return nil
}

func (r *nodeRecovery) clearNodeRegistrations(node string) {
	if r == nil || r.calls == nil {
		return
	}
	if r.singleNode {
		r.calls.Devices().ClearAllRegistrations()
		return
	}
	r.calls.Devices().ClearNodeRegistrations(node)
}

func (r *nodeRecovery) waitRetry(ctx context.Context, node string) bool {
	timer := time.NewTimer(recoveryRetryDelay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	case <-r.wake[node]:
		r.mu.Lock()
		r.rerun[node] = false
		r.mu.Unlock()
		return true
	}
}

func sleepContext(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
