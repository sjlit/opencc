package app

import (
	"context"
	"time"

	"github.com/sjlit/opencc/internal/telephony"
)

// syncRegistrations seeds the in-memory registry from FreeSWITCH after an
// opencc restart. Registration events only arrive on the next REGISTER, so
// without this the API reports every extension as unregistered until expiry.
func (a *App) syncRegistrations(ctx context.Context) {
	if a.calls == nil || a.nodes == nil {
		return
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		synced := 0
		for _, stats := range a.nodes.Stats() {
			if !stats.Connected {
				continue
			}
			client, ok := a.nodes.Get(stats.Name)
			if !ok {
				continue
			}
			queryCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			registrations, err := client.Registrations(queryCtx)
			cancel()
			if err != nil {
				a.logger.Warn("registration sync failed", "node", stats.Name, "error", err)
				continue
			}
			for _, registration := range registrations {
				domain := telephony.NormalizeDomain(registration.Realm)
				if domain == "" || registration.User == "" {
					continue
				}
				now := time.Now()
				info := telephony.Registration{
					Contact:      registration.Contact,
					Profile:      registration.Profile,
					Node:         stats.Name,
					NetworkIP:    registration.NetworkIP,
					NetworkPort:  registration.NetworkPort,
					RegisteredAt: &now,
				}
				if registration.Expires > 0 {
					expires := time.Unix(registration.Expires, 0)
					info.ExpiresAt = &expires
				}
				a.calls.Devices().SetRegistration(domain, registration.User, info)
				synced++
			}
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
