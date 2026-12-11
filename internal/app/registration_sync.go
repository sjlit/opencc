package app

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/sjlit/opencc/internal/config"
	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/metrics"
	"github.com/sjlit/opencc/internal/telephony"
)

// registrationSyncLoop seeds the in-memory registry from FreeSWITCH after an
// opencc restart, then reconciles a node whenever its ESL reader reconnects.
// Registration events only arrive on the next REGISTER, so without this the API
// can report every device as unregistered after an outage.
func (a *App) registrationSyncLoop(ctx context.Context) {
	if a.calls == nil || a.nodes == nil {
		return
	}
	a.syncRegistrations(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case node := <-a.nodes.ReconnectEvents():
			if node == "" {
				continue
			}
			a.logger.Info("esl reconnected, reconciling node", "node", node)
			a.reconcileNodeAfterReconnect(ctx, node)
			a.reconcileNodeRegistrations(ctx, node)
		}
	}
}

// reconcileNodeAfterReconnect runs the call-side cleanup before registration
// sync. It deliberately does not need to distinguish an opencc-side reconnect
// from a FreeSWITCH restart: if FreeSWITCH restarted, all old channels are
// absent and are closed; if only ESL reconnected, live channels remain and are
// left alone. Channels created during the blind window are handled by the
// orphan policy because opencc never saw their CHANNEL_CREATE events.
func (a *App) reconcileNodeAfterReconnect(ctx context.Context, nodeName string) {
	if a == nil || a.calls == nil || a.nodes == nil {
		return
	}
	client, ok := a.nodes.Get(nodeName)
	if !ok || !client.Connected() {
		return
	}
	stats := client.Stats()
	connectedAt := stats.ConnectedAt
	if connectedAt.IsZero() {
		connectedAt = time.Now()
	}
	channels, err := a.queryNodeChannelsWithRetry(ctx, client)
	if err != nil {
		metrics.Counter("node_reconnect_channel_query_failures_total", map[string]string{"node": nodeName}).Add(1)
		a.logger.Warn("reconnect channel listing failed; skip call cleanup",
			"node", nodeName, "error", err)
		return
	}

	live := make(map[string]struct{}, len(channels))
	for _, channel := range channels {
		if channel.UUID != "" {
			live[channel.UUID] = struct{}{}
		}
	}
	endedAt := stats.DisconnectedAt
	if endedAt.IsZero() {
		endedAt = stats.LastEventBeforeDisconnect
	}
	if endedAt.IsZero() {
		endedAt = stats.LastEventAt
	}
	if endedAt.IsZero() {
		endedAt = connectedAt
	}
	if a.acdMgr != nil {
		// Mark before synthetic DESTROY events reach FlowActor; its shutdown
		// can cancel queue handles before CallClosedWithReason arrives.
		// Only calls with missing channels are marked; a live queue call that
		// survived a transient reconnect keeps its normal abandon semantics.
		a.acdMgr.MarkNodeRestartCalls(staleCallKeys(a.calls.Snapshots("", nodeName), live))
	}
	removed := a.calls.ReconcileNodeWithOptions(nodeName, live, telephony.ReconcileOptions{
		Cause:         "NODE_RECONNECT",
		Force:         true,
		CreatedBefore: connectedAt,
		EndedAt:       endedAt,
	})
	metrics.Counter("node_reconnect_total", map[string]string{"node": nodeName}).Add(1)
	if removed > 0 {
		metrics.Counter("node_reconnect_reconciled_calls_total", map[string]string{"node": nodeName}).Add(uint64(removed))
		a.logger.Info("reconnect cleanup closed stale calls", "node", nodeName, "calls", removed)
	}
	a.cleanupOrphanChannels(ctx, nodeName, client, channels, stats, connectedAt)
}

const reconnectChannelQueryAttempts = 3

var reconnectChannelQueryRetryDelay = 500 * time.Millisecond

// queryNodeChannelsWithRetry retries a transient channel listing failure. A
// reader reconnect often races the writer-pool reset, so a single API timeout
// must not permanently skip stale-call and orphan cleanup for this reconnect.
func (a *App) queryNodeChannelsWithRetry(ctx context.Context, client *esl.Client) ([]esl.ChannelInfo, error) {
	if client == nil {
		return nil, errors.New("esl client is nil")
	}
	delay := reconnectChannelQueryRetryDelay
	var lastErr error
	for attempt := 1; attempt <= reconnectChannelQueryAttempts; attempt++ {
		queryCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		channels, err := client.Channels(queryCtx)
		cancel()
		if err == nil {
			return channels, nil
		}
		lastErr = err
		if attempt == reconnectChannelQueryAttempts {
			break
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(delay):
		}
		if delay < 2*time.Second {
			delay *= 2
		}
	}
	return nil, lastErr
}

// cleanupOrphanChannels handles channels that appeared while opencc was not
// connected. They have no local Call, so there is no FlowActor/ACD state to
// clean up; the configured policy decides whether they are only logged or
// actively hung up. The time window is bounded on both sides to avoid killing
// calls that were created after the new ESL connection was established.
func (a *App) cleanupOrphanChannels(
	ctx context.Context,
	nodeName string,
	client *esl.Client,
	channels []esl.ChannelInfo,
	stats esl.Stats,
	connectedAt time.Time,
) {
	if a == nil || a.calls == nil || a.cfg == nil || client == nil {
		return
	}
	policy := a.cfg.FreeSWITCH.Reconnect.OrphanPolicy
	if policy == "" || policy == config.OrphanPolicyIgnore {
		return
	}
	disconnectedAt := stats.LastEventBeforeDisconnect
	if disconnectedAt.IsZero() {
		disconnectedAt = stats.LastEventAt
	}
	if disconnectedAt.IsZero() {
		disconnectedAt = stats.DisconnectedAt
	}
	if disconnectedAt.IsZero() || connectedAt.IsZero() {
		return
	}
	lookback := a.cfg.FreeSWITCH.Reconnect.OrphanLookback.Duration
	settle := a.cfg.FreeSWITCH.Reconnect.OrphanSettle.Duration
	if settle < time.Second {
		// ChannelInfo.CreatedEpoch is second-precision. Never use a window
		// narrower than one second even if a caller skipped config.Validate.
		settle = time.Second
	}
	lower := disconnectedAt.Add(-lookback)
	upper := connectedAt.Add(-settle)
	if !lower.Before(upper) {
		return
	}

	localLegs := make(map[string]struct{})
	for _, info := range a.calls.Snapshots("", nodeName) {
		for _, leg := range info.Legs {
			if leg.LegID != "" {
				localLegs[leg.LegID] = struct{}{}
			}
		}
	}
	orphans := selectOrphanChannels(channels, localLegs, lower, upper)
	if len(orphans) == 0 {
		return
	}
	if policy == config.OrphanPolicyAlert {
		metrics.Counter("node_orphan_channels_total", map[string]string{"node": nodeName, "action": "alert"}).Add(uint64(len(orphans)))
		for _, channel := range orphans {
			a.logger.Warn("orphan channel detected after reconnect",
				"node", nodeName,
				"channel_uuid", channel.UUID,
				"created_epoch", channel.CreatedEpoch,
				"policy", policy,
			)
		}
		return
	}
	if policy != config.OrphanPolicyHangup {
		return
	}
	for _, channel := range orphans {
		hangupCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		err := client.Hangup(hangupCtx, channel.UUID, "ORPHAN_RECOVERY")
		cancel()
		if err != nil {
			if isGoneChannelError(err) {
				metrics.Counter("node_orphan_channels_total", map[string]string{"node": nodeName, "action": "already_gone"}).Add(1)
				a.logger.Debug("orphan channel already gone",
					"node", nodeName,
					"channel_uuid", channel.UUID,
				)
				continue
			}
			metrics.Counter("node_orphan_channels_total", map[string]string{"node": nodeName, "action": "error"}).Add(1)
			a.logger.Warn("orphan channel hangup failed",
				"node", nodeName,
				"channel_uuid", channel.UUID,
				"created_epoch", channel.CreatedEpoch,
				"error", err,
			)
			continue
		}
		metrics.Counter("node_orphan_channels_total", map[string]string{"node": nodeName, "action": "hangup"}).Add(1)
		a.logger.Info("orphan channel hung up after reconnect",
			"node", nodeName,
			"channel_uuid", channel.UUID,
			"created_epoch", channel.CreatedEpoch,
		)
	}
}

// selectOrphanChannels is deliberately pure so the time-window and local-leg
// filtering can be tested without a live ESL connection.
func selectOrphanChannels(channels []esl.ChannelInfo, localLegs map[string]struct{}, lower, upper time.Time) []esl.ChannelInfo {
	if len(channels) == 0 || !lower.Before(upper) {
		return nil
	}
	orphans := make([]esl.ChannelInfo, 0)
	for _, channel := range channels {
		if channel.UUID == "" || channel.CreatedEpoch <= 0 {
			continue
		}
		if _, ok := localLegs[channel.UUID]; ok {
			continue
		}
		created := time.Unix(channel.CreatedEpoch, 0)
		if created.Before(lower) || !created.Before(upper) {
			continue
		}
		orphans = append(orphans, channel)
	}
	return orphans
}

func isGoneChannelError(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "invalid session id") ||
		strings.Contains(message, "no such channel")
}

// staleCallKeys returns local Calls whose active legs are all missing from the
// current channel list. These calls are the ones reconnect cleanup is about to
// close; ACD uses the set to distinguish node restart from caller abandonment
// even if FlowActor cancels its queue handle first. Calls with at least one
// live leg are intentionally left out so a surviving queue call keeps normal
// abandon semantics.
func staleCallKeys(calls []telephony.CallInfo, live map[string]struct{}) map[telephony.CallKey]struct{} {
	result := make(map[telephony.CallKey]struct{})
	for _, info := range calls {
		hasActive := false
		allMissing := true
		for _, leg := range info.Legs {
			if leg.State == string(telephony.LegEnded) {
				continue
			}
			hasActive = true
			if _, ok := live[leg.LegID]; ok {
				allMissing = false
				break
			}
		}
		if hasActive && allMissing {
			result[telephony.CallKey{Node: info.Node, ID: info.CallID}] = struct{}{}
		}
	}
	return result
}

const (
	reconnectSyncMaxAttempts = 5
	reconnectSyncMaxDelay    = 30 * time.Second
)

var reconnectSyncRetryDelay = time.Second

// reconcileNodeRegistrations retries a transient reconciliation query failure
// with exponential backoff. A node that disconnects again is left to its next
// reconnect event instead of retrying forever.
func (a *App) reconcileNodeRegistrations(ctx context.Context, nodeName string) {
	delay := reconnectSyncRetryDelay
	attempt := 0
	for {
		attempt++
		if _, err := a.syncNodeRegistrations(ctx, nodeName, true); err == nil {
			return
		}
		if attempt >= reconnectSyncMaxAttempts {
			a.logger.Warn("registration reconciliation retries exhausted",
				"node", nodeName, "attempts", attempt)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		if delay < reconnectSyncMaxDelay {
			delay *= 2
			if delay > reconnectSyncMaxDelay {
				delay = reconnectSyncMaxDelay
			}
		}
	}
}

func (a *App) syncRegistrations(ctx context.Context) {
	deadline := time.Now().Add(10 * time.Second)
	for {
		synced := 0
		for _, stats := range a.nodes.Stats() {
			if !stats.Connected {
				continue
			}
			syncedCount, err := a.syncNodeRegistrations(ctx, stats.Name, false)
			if err != nil {
				continue
			}
			synced += syncedCount
		}
		if synced > 0 || time.Now().After(deadline) {
			if synced > 0 {
				a.logger.Info("registrations synced", "count", synced)
			}
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

// syncNodeRegistrations reads the authoritative registration list from one
// node. When prune is set, entries that were present before the query and are
// no longer reported are removed, unless a live event refreshed them while the
// query was in flight. Upserts use SetRegistrationFromSync so a concurrent
// unregister is not resurrected by stale query data.
func (a *App) syncNodeRegistrations(ctx context.Context, nodeName string, prune bool) (int, error) {
	client, ok := a.nodes.Get(nodeName)
	if !ok || !client.Connected() {
		return 0, nil
	}
	startedAt := time.Now()
	queryCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	registrations, err := client.Registrations(queryCtx)
	cancel()
	if err != nil {
		a.logger.Warn("registration sync failed", "node", nodeName, "error", err)
		return 0, err
	}

	seen := make(map[telephony.DeviceKey]struct{}, len(registrations))
	for _, registration := range registrations {
		domain := telephony.NormalizeDomain(registration.Realm)
		if domain == "" || registration.User == "" {
			continue
		}
		seen[telephony.NewDeviceKey(domain, registration.User)] = struct{}{}

		now := time.Now()
		info := telephony.Registration{
			Contact:      registration.Contact,
			Profile:      registration.Profile,
			Registrar:    nodeName,
			NetworkIP:    registration.NetworkIP,
			NetworkPort:  registration.NetworkPort,
			RegisteredAt: &now,
		}
		if registration.Expires > 0 {
			expires := time.Unix(registration.Expires, 0)
			info.ExpiresAt = &expires
		}
		a.calls.Devices().SetRegistrationFromSync(domain, registration.User, info, startedAt)
	}

	if prune {
		if removed := a.calls.Devices().ReconcileNodeRegistrations(nodeName, seen, startedAt); removed > 0 {
			a.logger.Info("stale registrations removed", "node", nodeName, "count", removed)
		}
	}
	return len(seen), nil
}
