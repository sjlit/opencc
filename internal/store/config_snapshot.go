package store

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sjlit/opencc/internal/acd"
)

// ConfigSnapshot is an immutable view of all configuration read by /fs/xml.
// The manager swaps snapshots atomically after every successful config write.
type ConfigSnapshot struct {
	Generation uint64
	LoadedAt   time.Time
	devices    map[string]map[string]Device
	inbound    map[string]map[string]InboundRoute
	trunks     map[string]map[string]Trunk
	remote     map[string]map[string]Trunk
	gateways   []Trunk
	outbound   map[string][]OutboundRoute
	queues     map[string]map[string]acd.QueueDefinition
}

type SnapshotStatus struct {
	Generation     uint64
	LoadedAt       time.Time
	Devices        int
	InboundRoutes  int
	Trunks         int
	OutboundRoutes int
	Queues         int
}

type SnapshotManager struct {
	store    *Store
	current  atomic.Pointer[ConfigSnapshot]
	reloadMu sync.Mutex
}

func (s *Store) SnapshotManager() *SnapshotManager {
	return &SnapshotManager{store: s}
}

func (m *SnapshotManager) Reload(ctx context.Context) error {
	if m == nil || m.store == nil {
		return errors.New("snapshot manager is not configured")
	}
	m.reloadMu.Lock()
	defer m.reloadMu.Unlock()

	devices, err := m.store.Devices().ListAllDevices(ctx)
	if err != nil {
		return err
	}
	trunks, err := m.store.Trunks().ListAllTrunks(ctx)
	if err != nil {
		return err
	}
	inbound, err := m.store.InboundRoutes().ListAllInboundRoutes(ctx)
	if err != nil {
		return err
	}
	outbound, err := m.store.OutboundRoutes().ListAllOutboundRoutes(ctx)
	if err != nil {
		return err
	}
	queues, err := m.store.Queues().ListAllQueues(ctx)
	if err != nil {
		return err
	}

	snapshot := &ConfigSnapshot{
		devices:  make(map[string]map[string]Device),
		inbound:  make(map[string]map[string]InboundRoute),
		trunks:   make(map[string]map[string]Trunk),
		remote:   make(map[string]map[string]Trunk),
		outbound: make(map[string][]OutboundRoute),
		queues:   make(map[string]map[string]acd.QueueDefinition),
	}
	for _, device := range devices {
		domain := normalizeFlowDomain(device.Domain)
		if snapshot.devices[domain] == nil {
			snapshot.devices[domain] = make(map[string]Device)
		}
		snapshot.devices[domain][device.Extension] = device
	}
	for _, trunk := range trunks {
		domain := normalizeFlowDomain(trunk.Domain)
		if snapshot.trunks[domain] == nil {
			snapshot.trunks[domain] = make(map[string]Trunk)
		}
		snapshot.trunks[domain][trunk.Name] = trunk
		if trunk.Enabled && trunk.Mode == TrunkModeRemoteRegister && trunk.RegisterUser != "" {
			if snapshot.remote[domain] == nil {
				snapshot.remote[domain] = make(map[string]Trunk)
			}
			snapshot.remote[domain][trunk.RegisterUser] = trunk
		}
		if trunk.Enabled && (trunk.Mode == TrunkModePeer || trunk.Mode == TrunkModeRegister) {
			snapshot.gateways = append(snapshot.gateways, trunk)
		}
	}
	for _, route := range inbound {
		domain := normalizeFlowDomain(route.Domain)
		if snapshot.inbound[domain] == nil {
			snapshot.inbound[domain] = make(map[string]InboundRoute)
		}
		snapshot.inbound[domain][route.Destination] = route
	}
	for _, route := range outbound {
		domain := normalizeFlowDomain(route.Domain)
		snapshot.outbound[domain] = append(snapshot.outbound[domain], route)
	}
	for _, queue := range queues {
		domain := normalizeFlowDomain(queue.Domain)
		if snapshot.queues[domain] == nil {
			snapshot.queues[domain] = make(map[string]acd.QueueDefinition)
		}
		snapshot.queues[domain][queue.Name] = queue
	}
	for domain := range snapshot.outbound {
		routes := snapshot.outbound[domain]
		sort.Slice(routes, func(i, j int) bool {
			if len(routes[i].MatchPrefix) != len(routes[j].MatchPrefix) {
				return len(routes[i].MatchPrefix) > len(routes[j].MatchPrefix)
			}
			if routes[i].Priority != routes[j].Priority {
				return routes[i].Priority < routes[j].Priority
			}
			return routes[i].Name < routes[j].Name
		})
		snapshot.outbound[domain] = routes
	}
	sort.Slice(snapshot.gateways, func(i, j int) bool {
		return snapshot.gateways[i].GatewayName < snapshot.gateways[j].GatewayName
	})

	previous := m.current.Load()
	snapshot.Generation = 1
	if previous != nil {
		snapshot.Generation = previous.Generation + 1
	}
	snapshot.LoadedAt = time.Now()
	m.current.Store(snapshot)
	return nil
}

func (m *SnapshotManager) Current() *ConfigSnapshot {
	if m == nil {
		return nil
	}
	return m.current.Load()
}

func (m *SnapshotManager) Status() SnapshotStatus {
	snapshot := m.Current()
	if snapshot == nil {
		return SnapshotStatus{}
	}
	status := SnapshotStatus{
		Generation: snapshot.Generation,
		LoadedAt:   snapshot.LoadedAt,
	}
	for _, items := range snapshot.devices {
		status.Devices += len(items)
	}
	for _, items := range snapshot.inbound {
		status.InboundRoutes += len(items)
	}
	for _, items := range snapshot.trunks {
		status.Trunks += len(items)
	}
	for _, items := range snapshot.outbound {
		status.OutboundRoutes += len(items)
	}
	for _, items := range snapshot.queues {
		status.Queues += len(items)
	}
	return status
}

// The manager itself implements the fsxml provider interfaces by delegating to
// the current snapshot. A config write only has to call Reload once.

func (m *SnapshotManager) GetDevice(_ context.Context, domain, extension string) (*Device, error) {
	return m.Current().GetDevice(domain, extension)
}

func (m *SnapshotManager) ListDevices(_ context.Context, domain string) ([]Device, error) {
	return m.Current().ListDevices(domain), nil
}

func (m *SnapshotManager) CountDevices(_ context.Context, domain string) (int64, error) {
	return m.Current().CountDevices(domain), nil
}

func (m *SnapshotManager) GetRemoteRegister(_ context.Context, domain, user string) (*Trunk, error) {
	return m.Current().GetRemoteRegister(domain, user)
}

func (m *SnapshotManager) ListRemoteRegisters(_ context.Context, domain string) ([]Trunk, error) {
	return m.Current().ListRemoteRegisters(domain), nil
}

func (m *SnapshotManager) CountRemoteRegisters(_ context.Context, domain string) (int64, error) {
	return m.Current().CountRemoteRegisters(domain), nil
}

func (m *SnapshotManager) ListGateways(context.Context) ([]Trunk, error) {
	return m.Current().ListGateways(), nil
}

func (m *SnapshotManager) LookupInbound(_ context.Context, domain, destination string) (string, int, bool, error) {
	return m.Current().LookupInbound(domain, destination)
}

func (m *SnapshotManager) LookupOutbound(_ context.Context, domain, destination string) (*OutboundRoute, *Trunk, error) {
	return m.Current().LookupOutbound(domain, destination)
}

func (s *ConfigSnapshot) GetDevice(domain, extension string) (*Device, error) {
	if s == nil {
		return nil, ErrDeviceNotFound
	}
	domain = normalizeFlowDomain(domain)
	device, ok := s.devices[domain][strings.TrimSpace(extension)]
	if !ok {
		return nil, ErrDeviceNotFound
	}
	return &device, nil
}

func (s *ConfigSnapshot) ListDevices(domain string) []Device {
	if s == nil {
		return nil
	}
	domain = normalizeFlowDomain(domain)
	items := s.devices[domain]
	result := make([]Device, 0, len(items))
	for _, device := range items {
		result = append(result, device)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Extension < result[j].Extension })
	return result
}

func (s *ConfigSnapshot) CountDevices(domain string) int64 {
	if s == nil {
		return 0
	}
	return int64(len(s.devices[normalizeFlowDomain(domain)]))
}

func (s *ConfigSnapshot) GetRemoteRegister(domain, user string) (*Trunk, error) {
	if s == nil {
		return nil, ErrTrunkNotFound
	}
	domain = normalizeFlowDomain(domain)
	trunk, ok := s.remote[domain][strings.TrimSpace(user)]
	if !ok {
		return nil, ErrTrunkNotFound
	}
	return &trunk, nil
}

func (s *ConfigSnapshot) ListRemoteRegisters(domain string) []Trunk {
	if s == nil {
		return nil
	}
	domain = normalizeFlowDomain(domain)
	result := make([]Trunk, 0, len(s.remote[domain]))
	for _, trunk := range s.remote[domain] {
		result = append(result, trunk)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].RegisterUser < result[j].RegisterUser })
	return result
}

func (s *ConfigSnapshot) CountRemoteRegisters(domain string) int64 {
	if s == nil {
		return 0
	}
	return int64(len(s.remote[normalizeFlowDomain(domain)]))
}

func (s *ConfigSnapshot) ListGateways() []Trunk {
	if s == nil {
		return nil
	}
	return append([]Trunk(nil), s.gateways...)
}

func (s *ConfigSnapshot) LookupInbound(domain, destination string) (string, int, bool, error) {
	if s == nil {
		return "", 0, false, nil
	}
	domain = normalizeFlowDomain(domain)
	route, ok := s.inbound[domain][strings.TrimSpace(destination)]
	if !ok || !route.Enabled {
		return "", 0, false, nil
	}
	return route.FlowID, route.FlowVersion, true, nil
}

func (s *ConfigSnapshot) LookupOutbound(domain, destination string) (*OutboundRoute, *Trunk, error) {
	if s == nil {
		return nil, nil, ErrOutboundRouteNotFound
	}
	domain = normalizeFlowDomain(domain)
	destination = strings.TrimSpace(destination)
	for i := range s.outbound[domain] {
		route := &s.outbound[domain][i]
		if !route.Enabled || !strings.HasPrefix(destination, route.MatchPrefix) {
			continue
		}
		trunk, ok := s.trunks[domain][route.TrunkName]
		if !ok || !trunk.Enabled {
			return nil, nil, fmt.Errorf("%w: trunk %q", ErrTrunkNotFound, route.TrunkName)
		}
		return route, &trunk, nil
	}
	return nil, nil, ErrOutboundRouteNotFound
}
