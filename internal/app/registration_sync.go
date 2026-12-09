package app

import (
	"context"
	"time"

	"github.com/sjlit/opencc/internal/telephony"
)

// registrationSyncLoop seeds the in-memory registry from FreeSWITCH after an
// opencc restart, then re-reconciles a node whenever its ESL reader reconnects.
// Registration events only arrive on the next REGISTER, so without this the API
// can report every extension as unregistered after an outage.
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
			a.logger.Info("esl reconnected, reconciling registrations", "node", node)
			a.syncNodeRegistrations(ctx, node, true)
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
			synced += a.syncNodeRegistrations(ctx, stats.Name, false)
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
func (a *App) syncNodeRegistrations(ctx context.Context, nodeName string, prune bool) int {
	client, ok := a.nodes.Get(nodeName)
	if !ok || !client.Connected() {
		return 0
	}
	startedAt := time.Now()
	queryCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	registrations, err := client.Registrations(queryCtx)
	cancel()
	if err != nil {
		a.logger.Warn("registration sync failed", "node", nodeName, "error", err)
		return 0
	}

	seen := make(map[telephony.ExtensionKey]struct{}, len(registrations))
	for _, registration := range registrations {
		domain := telephony.NormalizeDomain(registration.Realm)
		if domain == "" || registration.User == "" {
			continue
		}
		seen[telephony.NewExtensionKey(domain, registration.User)] = struct{}{}

		now := time.Now()
		info := telephony.Registration{
			Contact:      registration.Contact,
			Profile:      registration.Profile,
			Node:         nodeName,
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
	return len(seen)
}
