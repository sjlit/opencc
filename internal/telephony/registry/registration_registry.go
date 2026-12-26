package registry

import (
	"context"
	"strings"
	"time"
)

// SetEdgeMode switches registration reachability semantics. In direct FS mode
// a device is only reachable from the node it registered on. In edge mode a
// live registration is reachable from any node that can route via the edge.
func (r *DeviceRegistry) SetEdgeMode(enabled bool) {
	if r == nil {
		return
	}
	r.mutex.Lock()
	r.edgeMode = enabled
	r.mutex.Unlock()
}

func (r *DeviceRegistry) EdgeMode() bool {
	if r == nil {
		return false
	}
	r.mutex.RLock()
	defer r.mutex.RUnlock()
	return r.edgeMode
}

// SetRegistrationAuthority limits registration writes to one source kind.
// Empty accepts both; the application sets it to edge when an edge is
// configured and to fs otherwise.
func (r *DeviceRegistry) SetRegistrationAuthority(source RegistrationSource) {
	if r == nil {
		return
	}
	r.mutex.Lock()
	r.registrationAuthority = source
	r.mutex.Unlock()
}

func (r *DeviceRegistry) RegistrationAuthority() RegistrationSource {
	if r == nil {
		return ""
	}
	r.mutex.RLock()
	defer r.mutex.RUnlock()
	return r.registrationAuthority
}

func registrationDeviceKey(domain, number string) (DeviceKey, bool) {
	key := NewDeviceKey(domain, number)
	if !domainPattern.MatchString(key.Domain) || !deviceNumberPattern.MatchString(key.Number) {
		return DeviceKey{}, false
	}
	return key, true
}

func (r *DeviceRegistry) logRegistrationError(msg string, err error, attrs ...any) {
	if r == nil || r.logger == nil || err == nil {
		return
	}
	r.logger.Warn(msg, append(attrs, "error", err)...)
}

func (r *DeviceRegistry) registrationAuthoritative(source RegistrationSource) bool {
	if r == nil {
		return false
	}
	r.mutex.RLock()
	authority := r.registrationAuthority
	r.mutex.RUnlock()
	return authority == "" || source == "" || authority == source
}

// SetRegistration records the latest live SIP registration for a device.
func (r *DeviceRegistry) SetRegistration(domain, number string, reg Registration) {
	if r == nil {
		return
	}
	key, ok := registrationDeviceKey(domain, number)
	if !ok {
		return
	}
	reg = normalizeRegistrationRecord(reg)
	if !r.registrationAuthoritative(reg.Source) {
		return
	}
	if _, err := r.registrations.Apply(context.Background(), key, reg, RegistrationApplyOptions{}); err != nil {
		r.logRegistrationError("set registration failed", err, "domain", key.Domain, "device_number", key.Number)
	}
}

// ApplyRegistration is the error-aware registration write used by edge
// adapters. It returns ErrRegistrationSourceNotAllowed when the configured
// authority rejects the source.
func (r *DeviceRegistry) ApplyRegistration(ctx context.Context, domain, number string, reg Registration) (bool, error) {
	if r == nil {
		return false, ErrInvalidArgument
	}
	key, ok := registrationDeviceKey(domain, number)
	if !ok {
		return false, ErrInvalidArgument
	}
	reg = normalizeRegistrationRecord(reg)
	if !r.registrationAuthoritative(reg.Source) {
		return false, ErrRegistrationSourceNotAllowed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return r.registrations.Apply(ctx, key, reg, RegistrationApplyOptions{})
}

// SetRegistrationFromSync applies one registration read from
// `show registrations as json`.
func (r *DeviceRegistry) SetRegistrationFromSync(domain, number string, reg Registration, queryStarted time.Time) bool {
	if r == nil {
		return false
	}
	key, ok := registrationDeviceKey(domain, number)
	if !ok {
		return false
	}
	reg = normalizeRegistrationRecord(reg)
	if !r.registrationAuthoritative(reg.Source) {
		return false
	}
	applied, err := r.registrations.Apply(context.Background(), key, reg, RegistrationApplyOptions{
		SyncQueryStarted: queryStarted,
	})
	if err != nil {
		r.logRegistrationError("sync registration failed", err, "domain", key.Domain, "device_number", key.Number)
		return false
	}
	return applied
}

// ReconcileNodeRegistrations removes FS registrations for node that are
// absent from a fresh snapshot. Edge registrations are never touched.
func (r *DeviceRegistry) ReconcileNodeRegistrations(registrar string, seen map[DeviceKey]struct{}, startedAt time.Time) int {
	if r == nil {
		return 0
	}
	registrar = strings.TrimSpace(registrar)
	if registrar == "" {
		return 0
	}
	removed, err := r.registrations.ReconcileScope(context.Background(), RegistrationSourceFS, registrar, seen, startedAt)
	if err != nil {
		r.logRegistrationError("reconcile registrations failed", err, "node", registrar)
		return 0
	}
	return removed
}

// ClearRegistration removes whatever registration currently exists for the
// device and records a sync tombstone. Prefer ClearRegistrationFromSource
// when the caller has a source/scope identity.
func (r *DeviceRegistry) ClearRegistration(domain, number string) {
	if r == nil {
		return
	}
	key, ok := registrationDeviceKey(domain, number)
	if !ok {
		return
	}
	if _, err := r.registrations.Clear(context.Background(), key, RegistrationClearOptions{At: time.Now()}); err != nil {
		r.logRegistrationError("clear registration failed", err, "domain", key.Domain, "device_number", key.Number)
	}
}

// ClearRegistrationFromSource removes one registration only when it belongs to
// the given source/scope and is not superseded by a newer SIP binding.
func (r *DeviceRegistry) ClearRegistrationFromSource(
	ctx context.Context,
	domain, number string,
	source RegistrationSource,
	scope string,
	identity RegistrationEventIdentity,
) (bool, error) {
	if r == nil {
		return false, ErrInvalidArgument
	}
	key, ok := registrationDeviceKey(domain, number)
	if !ok {
		return false, ErrInvalidArgument
	}
	if !r.registrationAuthoritative(source) {
		return false, ErrRegistrationSourceNotAllowed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return r.registrations.Clear(ctx, key, RegistrationClearOptions{
		Source:   source,
		Scope:    strings.TrimSpace(scope),
		Identity: identity,
		At:       time.Now(),
	})
}

func (r *DeviceRegistry) SweepExpiredRegistrations(now time.Time) int {
	if r == nil {
		return 0
	}
	removed, err := r.registrations.SweepExpired(context.Background(), now)
	if err != nil {
		r.logRegistrationError("sweep expired registrations failed", err)
		return 0
	}
	return removed
}

func (r *DeviceRegistry) Registration(domain, number string) (Registration, bool) {
	if r == nil {
		return Registration{}, false
	}
	key, ok := registrationDeviceKey(domain, number)
	if !ok {
		return Registration{}, false
	}
	reg, ok, err := r.registrations.Get(context.Background(), key, time.Now())
	if err != nil {
		r.logRegistrationError("get registration failed", err, "domain", key.Domain, "device_number", key.Number)
		return Registration{}, false
	}
	return reg, ok
}

// ClearNodeRegistrations drops FS registrations reported by node while the
// node is recovering. Edge registrations are owned by the edge and survive a
// node cleanup.
func (r *DeviceRegistry) ClearNodeRegistrations(node string) {
	if r == nil || strings.TrimSpace(node) == "" {
		return
	}
	if _, err := r.registrations.ClearScope(context.Background(), RegistrationSourceFS, strings.TrimSpace(node), time.Now()); err != nil {
		r.logRegistrationError("clear node registrations failed", err, "node", node)
	}
}

// ClearAllRegistrations drops every registration and records tombstones so an
// in-flight stale sync query cannot resurrect them.
func (r *DeviceRegistry) ClearAllRegistrations() {
	if r == nil {
		return
	}
	if _, err := r.registrations.ClearAll(context.Background(), time.Now()); err != nil {
		r.logRegistrationError("clear all registrations failed", err)
	}
}

// lookupRegistration is used by device/agent logic while holding a DeviceRegistry
// lock. The store has its own concurrency control.
func (r *DeviceRegistry) lookupRegistration(deviceKey DeviceKey, now time.Time) (Registration, bool) {
	if r == nil || r.registrations == nil {
		return Registration{}, false
	}
	reg, ok, err := r.registrations.Peek(context.Background(), deviceKey, now)
	if err != nil {
		r.logRegistrationError("get registration failed", err, "domain", deviceKey.Domain, "device_number", deviceKey.Number)
		return Registration{}, false
	}
	return reg, ok
}

func (r *DeviceRegistry) registrationReachableFromNode(reg Registration, node string) bool {
	if r != nil && r.edgeMode {
		return true
	}
	node = strings.TrimSpace(node)
	if node == "" {
		return true
	}
	regNode := registrationNode(reg)
	return regNode == "" || regNode == node
}
