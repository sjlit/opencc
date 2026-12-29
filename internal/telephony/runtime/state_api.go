package runtime

import "context"

// GetCall returns an immutable snapshot for one call key.
func (m *Manager) GetCall(key CallKey) (CallInfo, bool) {
	if m == nil {
		return CallInfo{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	state, ok := m.calls[key]
	if !ok {
		return CallInfo{}, false
	}
	return state.buildSnapshot(), true
}

// FindCallKeys returns the matching call keys ordered by node.
func (m *Manager) FindCallKeys(domain, id string) []CallKey {
	calls := m.FindByID(domain, id)
	keys := make([]CallKey, 0, len(calls))
	for _, call := range calls {
		keys = append(keys, call.Key())
	}
	return keys
}

func (m *Manager) AgentInfo(domain string, userID uint64) (AgentView, bool) {
	return m.Devices().AgentInfo(domain, userID)
}

func (m *Manager) DisableAgentACD(domain string, userID uint64) bool {
	return m.Devices().DisableAgentACD(domain, userID)
}

func (m *Manager) RestoreAgentACD(domain string, userID uint64) {
	m.Devices().RestoreAgentACD(domain, userID)
}

func (m *Manager) UserByDevice(domain, number string) (DeviceUser, bool) {
	return m.Devices().UserByDevice(domain, number)
}

func (m *Manager) DeviceByUser(domain string, userID uint64) (string, bool) {
	return m.Devices().DeviceByUser(domain, userID)
}

func (m *Manager) ApplyRegistration(ctx context.Context, domain, number string, reg Registration) (bool, error) {
	return m.Devices().ApplyRegistration(ctx, domain, number, reg)
}

func (m *Manager) ClearRegistrationFromSource(
	ctx context.Context,
	domain, number string,
	source RegistrationSource,
	scope string,
	identity RegistrationIdentity,
) (bool, error) {
	return m.Devices().ClearRegistrationFromSource(ctx, domain, number, source, scope, identity)
}
