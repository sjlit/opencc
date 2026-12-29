package registration

import (
	"context"
	"log/slog"
	"time"

	"github.com/sjlit/opencc/internal/esl"
	tpdomain "github.com/sjlit/opencc/internal/telephony/domain"
	tpregistry "github.com/sjlit/opencc/internal/telephony/registry"
)

const (
	reconnectSyncMaxAttempts = 5
	reconnectSyncMaxDelay    = 30 * time.Second
)

var reconnectSyncRetryDelay = time.Second

// reconcileNodeRegistrations retries a transient reconciliation query failure
// with exponential backoff. Recovery uses the same registration sync after it
// has hung up all channels on the node.
func ReconcileNode(ctx context.Context, nodes NodeLookup, devices DeviceRegistry, logger *slog.Logger, nodeName string) {
	delay := reconnectSyncRetryDelay
	attempt := 0
	for {
		attempt++
		if _, err := SyncNode(ctx, nodes, devices, logger, nodeName, true); err == nil {
			return
		}
		if attempt >= reconnectSyncMaxAttempts {
			if logger != nil {
				logger.Warn("registration reconciliation retries exhausted",
					"node", nodeName, "attempts", attempt)
			}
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
type NodeLookup interface {
	Get(node string) (*esl.Client, bool)
}

type DeviceRegistry interface {
	SetRegistrationFromSync(domain, user string, info tpregistry.Registration, startedAt time.Time) bool
	ReconcileNodeRegistrations(nodeName string, seen map[tpregistry.DeviceKey]struct{}, startedAt time.Time) int
}

func SyncNode(ctx context.Context, nodes NodeLookup, devices DeviceRegistry, logger *slog.Logger, nodeName string, prune bool) (int, error) {
	client, ok := nodes.Get(nodeName)
	if !ok || !client.Connected() {
		return 0, nil
	}
	startedAt := time.Now()
	queryCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	registrations, err := client.Registrations(queryCtx)
	cancel()
	if err != nil {
		if logger != nil {
			logger.Warn("registration sync failed", "node", nodeName, "error", err)
		}
		return 0, err
	}

	seen := make(map[tpregistry.DeviceKey]struct{}, len(registrations))
	for _, registration := range registrations {
		domain := tpdomain.NormalizeDomain(registration.Realm)
		if domain == "" || registration.User == "" {
			continue
		}
		seen[tpregistry.NewDeviceKey(domain, registration.User)] = struct{}{}

		now := time.Now()
		info := tpregistry.Registration{
			Source:       tpregistry.RegistrationSourceFS,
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
		devices.SetRegistrationFromSync(domain, registration.User, info, startedAt)
	}

	if prune {
		if removed := devices.ReconcileNodeRegistrations(nodeName, seen, startedAt); removed > 0 {
			if logger != nil {
				logger.Info("stale registrations removed", "node", nodeName, "count", removed)
			}
		}
	}
	return len(seen), nil
}
