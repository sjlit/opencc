package app

import (
	"context"
	"time"

	"github.com/sjlit/opencc/internal/telephony"
)

const (
	reconnectSyncMaxAttempts = 5
	reconnectSyncMaxDelay    = 30 * time.Second
)

var reconnectSyncRetryDelay = time.Second

// reconcileNodeRegistrations retries a transient reconciliation query failure
// with exponential backoff. Recovery uses the same registration sync after it
// has hung up all channels on the node.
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
			Source:       telephony.RegistrationSourceFS,
			Scope:        nodeName,
			Node:         nodeName,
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
