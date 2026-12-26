package runtime

import (
	"context"
	"time"
)

// DeviceAPI is the device/agent state surface exposed by Manager. Every method
// takes the Manager state lock, so callers cannot mutate device or agent state
// outside the single runtime transaction boundary.
type DeviceAPI struct {
	m *Manager
}

func (d *DeviceAPI) notifyChanged() {
	if d != nil && d.m != nil {
		d.m.notifyStateChanged()
	}
}

func (d *DeviceAPI) SetRequireRegistration(required bool) {
	if d == nil || d.m == nil {
		return
	}
	d.m.mu.Lock()
	d.m.devices.SetRequireRegistration(required)
	d.m.mu.Unlock()
	d.notifyChanged()
}

func (d *DeviceAPI) RegistrationRequired() bool {
	if d == nil || d.m == nil {
		return false
	}
	d.m.mu.Lock()
	defer d.m.mu.Unlock()
	return d.m.devices.RegistrationRequired()
}

func (d *DeviceAPI) Registration(domain, number string) (Registration, bool) {
	if d == nil || d.m == nil {
		return Registration{}, false
	}
	d.m.mu.Lock()
	defer d.m.mu.Unlock()
	return d.m.devices.Registration(domain, number)
}

func (d *DeviceAPI) SetRegistration(domain, number string, reg Registration) {
	if d == nil || d.m == nil {
		return
	}
	d.m.mu.Lock()
	d.m.devices.SetRegistration(domain, number, reg)
	d.m.mu.Unlock()
	d.notifyChanged()
}

func (d *DeviceAPI) SetRegistrationFromSync(domain, number string, reg Registration, queryStarted time.Time) bool {
	if d == nil || d.m == nil {
		return false
	}
	d.m.mu.Lock()
	changed := d.m.devices.SetRegistrationFromSync(domain, number, reg, queryStarted)
	d.m.mu.Unlock()
	if changed {
		d.notifyChanged()
	}
	return changed
}

func (d *DeviceAPI) ClearRegistration(domain, number string) {
	if d == nil || d.m == nil {
		return
	}
	d.m.mu.Lock()
	d.m.devices.ClearRegistration(domain, number)
	d.m.mu.Unlock()
	d.notifyChanged()
}

func (d *DeviceAPI) ReconcileNodeRegistrations(registrar string, seen map[DeviceKey]struct{}, startedAt time.Time) int {
	if d == nil || d.m == nil {
		return 0
	}
	d.m.mu.Lock()
	removed := d.m.devices.ReconcileNodeRegistrations(registrar, seen, startedAt)
	d.m.mu.Unlock()
	if removed > 0 {
		d.notifyChanged()
	}
	return removed
}

func (d *DeviceAPI) ClearNodeRegistrations(node string) {
	if d == nil || d.m == nil {
		return
	}
	d.m.mu.Lock()
	d.m.devices.ClearNodeRegistrations(node)
	d.m.mu.Unlock()
	d.notifyChanged()
}

func (d *DeviceAPI) ClearAllRegistrations() {
	if d == nil || d.m == nil {
		return
	}
	d.m.mu.Lock()
	d.m.devices.ClearAllRegistrations()
	d.m.mu.Unlock()
	d.notifyChanged()
}

func (d *DeviceAPI) SweepExpiredRegistrations(now time.Time) int {
	if d == nil || d.m == nil {
		return 0
	}
	d.m.mu.Lock()
	removed := d.m.devices.SweepExpiredRegistrations(now)
	d.m.mu.Unlock()
	if removed > 0 {
		d.notifyChanged()
	}
	return removed
}

func (d *DeviceAPI) AgentLogin(domain string, userID uint64, deviceNumber string) (AgentView, error) {
	if d == nil || d.m == nil {
		return AgentView{}, ErrNodeUnavailable
	}
	d.m.mu.Lock()
	view, err := d.m.devices.AgentLogin(domain, userID, deviceNumber)
	d.m.mu.Unlock()
	d.notifyChanged()
	return view, err
}

func (d *DeviceAPI) AgentLogout(domain string, userID uint64) (AgentView, error) {
	if d == nil || d.m == nil {
		return AgentView{}, ErrNodeUnavailable
	}
	d.m.mu.Lock()
	view, err := d.m.devices.AgentLogout(domain, userID)
	d.m.mu.Unlock()
	d.notifyChanged()
	return view, err
}

func (d *DeviceAPI) AgentPause(domain string, userID uint64, reason string) (AgentView, error) {
	if d == nil || d.m == nil {
		return AgentView{}, ErrNodeUnavailable
	}
	d.m.mu.Lock()
	view, err := d.m.devices.AgentPause(domain, userID, reason)
	d.m.mu.Unlock()
	d.notifyChanged()
	return view, err
}

func (d *DeviceAPI) AgentResume(domain string, userID uint64) (AgentView, error) {
	if d == nil || d.m == nil {
		return AgentView{}, ErrNodeUnavailable
	}
	d.m.mu.Lock()
	view, err := d.m.devices.AgentResume(domain, userID)
	d.m.mu.Unlock()
	d.notifyChanged()
	return view, err
}

func (d *DeviceAPI) FinishWrapUp(domain string, userID uint64) (AgentView, error) {
	if d == nil || d.m == nil {
		return AgentView{}, ErrNodeUnavailable
	}
	d.m.mu.Lock()
	view, err := d.m.devices.FinishWrapUp(domain, userID)
	d.m.mu.Unlock()
	if err == nil {
		d.notifyChanged()
	}
	return view, err
}

func (d *DeviceAPI) DisableAgentACD(domain string, userID uint64) bool {
	if d == nil || d.m == nil {
		return false
	}
	d.m.mu.Lock()
	ok := d.m.devices.DisableAgentACD(domain, userID)
	d.m.mu.Unlock()
	d.notifyChanged()
	return ok
}

func (d *DeviceAPI) RestoreAgentACD(domain string, userID uint64) {
	if d == nil || d.m == nil {
		return
	}
	d.m.mu.Lock()
	d.m.devices.RestoreAgentACD(domain, userID)
	d.m.mu.Unlock()
	d.notifyChanged()
}

func (d *DeviceAPI) AgentInfo(domain string, userID uint64) (AgentView, bool) {
	if d == nil || d.m == nil {
		return AgentView{}, false
	}
	d.m.mu.Lock()
	defer d.m.mu.Unlock()
	return d.m.devices.AgentInfo(domain, userID)
}

func (d *DeviceAPI) Agents(domain string) []AgentView {
	if d == nil || d.m == nil {
		return nil
	}
	d.m.mu.Lock()
	defer d.m.mu.Unlock()
	return d.m.devices.Agents(domain)
}

func (d *DeviceAPI) AgentAvailable(domain string, userID uint64, node string) bool {
	if d == nil || d.m == nil {
		return false
	}
	d.m.mu.Lock()
	defer d.m.mu.Unlock()
	return d.m.devices.AgentAvailable(domain, userID, node)
}

func (d *DeviceAPI) AvailableIdle(domain string, userIDs []uint64, node string) map[uint64]IdleAgent {
	if d == nil || d.m == nil {
		return nil
	}
	d.m.mu.Lock()
	defer d.m.mu.Unlock()
	return d.m.devices.AvailableIdle(domain, userIDs, node)
}

func (d *DeviceAPI) TryAcquireForACD(domain string, userID uint64, req AcquireRequest) (AgentView, error) {
	if d == nil || d.m == nil {
		return AgentView{}, ErrNodeUnavailable
	}
	d.m.mu.Lock()
	view, err := d.m.devices.TryAcquireForACD(domain, userID, req)
	d.m.mu.Unlock()
	d.notifyChanged()
	return view, err
}

func (d *DeviceAPI) MarkConnected(domain string, userID uint64, callKey CallKey) {
	if d == nil || d.m == nil {
		return
	}
	d.m.mu.Lock()
	d.m.devices.MarkConnected(domain, userID, callKey)
	d.m.mu.Unlock()
	d.notifyChanged()
}

func (d *DeviceAPI) SetConnectID(domain string, userID uint64, callKey CallKey, connectID string) {
	if d == nil || d.m == nil {
		return
	}
	d.m.mu.Lock()
	d.m.devices.SetConnectID(domain, userID, callKey, connectID)
	d.m.mu.Unlock()
	d.notifyChanged()
}

func (d *DeviceAPI) MarkLegAnswered(node, legID string) {
	if d == nil || d.m == nil {
		return
	}
	d.m.mu.Lock()
	d.m.devices.MarkLegAnswered(node, legID)
	d.m.mu.Unlock()
	d.notifyChanged()
}

func (d *DeviceAPI) MarkLegConnected(node string, legIDs ...string) {
	if d == nil || d.m == nil {
		return
	}
	d.m.mu.Lock()
	d.m.devices.MarkLegConnected(node, legIDs...)
	d.m.mu.Unlock()
	d.notifyChanged()
}

func (d *DeviceAPI) ReleaseOffer(domain string, userID uint64, callKey CallKey, cooldown time.Duration, missed bool) {
	if d == nil || d.m == nil {
		return
	}
	d.m.mu.Lock()
	d.m.devices.ReleaseOffer(domain, userID, callKey, cooldown, missed)
	d.m.mu.Unlock()
	d.notifyChanged()
}

func (d *DeviceAPI) UserByDevice(domain, number string) (DeviceUser, bool) {
	if d == nil || d.m == nil {
		return DeviceUser{}, false
	}
	d.m.mu.Lock()
	defer d.m.mu.Unlock()
	return d.m.devices.UserByDevice(domain, number)
}

func (d *DeviceAPI) DeviceByUser(domain string, userID uint64) (string, bool) {
	if d == nil || d.m == nil {
		return "", false
	}
	d.m.mu.Lock()
	defer d.m.mu.Unlock()
	return d.m.devices.DeviceByUser(domain, userID)
}

func (d *DeviceAPI) DeviceInfo(domain, number string) (DeviceInfo, bool) {
	if d == nil || d.m == nil {
		return DeviceInfo{}, false
	}
	return d.m.DeviceSnapshot(domain, number), true
}

func (d *DeviceAPI) Get(domain, number string) (DeviceBinding, bool) {
	if d == nil || d.m == nil {
		return DeviceBinding{}, false
	}
	d.m.mu.Lock()
	defer d.m.mu.Unlock()
	return d.m.devices.Get(domain, number)
}

func (d *DeviceAPI) Busy(domain, number string) bool {
	if d == nil || d.m == nil {
		return false
	}
	d.m.mu.Lock()
	defer d.m.mu.Unlock()
	return d.m.devices.Busy(domain, number)
}

func (d *DeviceAPI) SetEdgeMode(enabled bool) {
	if d == nil || d.m == nil {
		return
	}
	d.m.devices.SetEdgeMode(enabled)
}

func (d *DeviceAPI) EdgeMode() bool {
	if d == nil || d.m == nil {
		return false
	}
	return d.m.devices.EdgeMode()
}

func (d *DeviceAPI) SetRegistrationAuthority(source RegistrationSource) {
	if d == nil || d.m == nil {
		return
	}
	d.m.devices.SetRegistrationAuthority(source)
}

func (d *DeviceAPI) RegistrationAuthority() RegistrationSource {
	if d == nil || d.m == nil {
		return ""
	}
	return d.m.devices.RegistrationAuthority()
}

func (d *DeviceAPI) ApplyRegistration(ctx context.Context, domain, number string, reg Registration) (bool, error) {
	if d == nil || d.m == nil {
		return false, ErrNodeUnavailable
	}
	applied, err := d.m.devices.ApplyRegistration(ctx, domain, number, reg)
	if applied {
		d.notifyChanged()
	}
	return applied, err
}

func (d *DeviceAPI) ClearRegistrationFromSource(
	ctx context.Context,
	domain, number string,
	source RegistrationSource,
	scope string,
	identity RegistrationIdentity,
) (bool, error) {
	if d == nil || d.m == nil {
		return false, ErrNodeUnavailable
	}
	applied, err := d.m.devices.ClearRegistrationFromSource(ctx, domain, number, source, scope, identity)
	if applied {
		d.notifyChanged()
	}
	return applied, err
}
