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

	LastAttemptAt       time.Time
	LastError           string
	ConsecutiveFailures int
	Stale               bool
}

type SnapshotManager struct {
	store    *Store
	current  atomic.Pointer[ConfigSnapshot]
	previous atomic.Pointer[ConfigSnapshot]
	reloadMu sync.Mutex

	statusMu            sync.RWMutex
	lastAttemptAt       time.Time
	lastError           string
	consecutiveFailures int
	onRecover           func()

	// dirty wakes RetryLoop after a failed Reload. It has capacity one so a
	// burst of failed writes only schedules one retry pass.
	dirty chan struct{}
}

func (s *Store) SnapshotManager() *SnapshotManager {
	return &SnapshotManager{store: s, dirty: make(chan struct{}, 1)}
}

// SetOnRecover installs a callback that runs after a Reload succeeds following
// one or more failures. It is used to re-apply derived state (gateway reloads,
// ACD queue definitions) that may have missed the failed write.
func (m *SnapshotManager) SetOnRecover(fn func()) {
	if m == nil {
		return
	}
	m.statusMu.Lock()
	m.onRecover = fn
	m.statusMu.Unlock()
}

// RetryLoop reloads the snapshot with exponential backoff until it succeeds.
// It only runs when a previous Reload failed, so a healthy process does not
// poll the database.
func (m *SnapshotManager) RetryLoop(ctx context.Context) {
	if m == nil || m.dirty == nil {
		return
	}
	const (
		minDelay = time.Second
		maxDelay = 30 * time.Second
	)
	for {
		select {
		case <-ctx.Done():
			return
		case <-m.dirty:
		}
		delay := minDelay
		for {
			if err := m.Reload(ctx); err == nil {
				break
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
			}
			delay *= 2
			if delay > maxDelay {
				delay = maxDelay
			}
		}
	}
}

func (m *SnapshotManager) notifyDirty() {
	if m == nil || m.dirty == nil {
		return
	}
	select {
	case m.dirty <- struct{}{}:
	default:
	}
}

func (m *SnapshotManager) recordFailure(err error) {
	if m == nil {
		return
	}
	m.statusMu.Lock()
	m.lastAttemptAt = time.Now()
	m.consecutiveFailures++
	m.lastError = err.Error()
	m.statusMu.Unlock()
	m.notifyDirty()
}

func (m *SnapshotManager) recordSuccess() (recovered bool) {
	if m == nil {
		return false
	}
	m.statusMu.Lock()
	recovered = m.consecutiveFailures > 0
	m.lastAttemptAt = time.Now()
	m.consecutiveFailures = 0
	m.lastError = ""
	fn := m.onRecover
	m.statusMu.Unlock()
	if recovered && fn != nil {
		// Re-applying gateways/queues can touch the database and FreeSWITCH.
		// Never block the caller (often an HTTP handler) on recovery work.
		go fn()
	}
	return recovered
}

func (m *SnapshotManager) Reload(ctx context.Context) error {
	if m == nil || m.store == nil {
		return errors.New("snapshot manager is not configured")
	}
	m.reloadMu.Lock()
	unlocked := false
	unlock := func() {
		if !unlocked {
			m.reloadMu.Unlock()
			unlocked = true
		}
	}
	defer unlock()
	fail := func(err error) error {
		m.recordFailure(err)
		return err
	}

	devices, err := m.store.Devices().ListAllDevices(ctx)
	if err != nil {
		return fail(err)
	}
	trunks, err := m.store.Trunks().ListAllTrunks(ctx)
	if err != nil {
		return fail(err)
	}
	inbound, err := m.store.InboundRoutes().ListAllInboundRoutes(ctx)
	if err != nil {
		return fail(err)
	}
	outbound, err := m.store.OutboundRoutes().ListAllOutboundRoutes(ctx)
	if err != nil {
		return fail(err)
	}
	queues, err := m.store.Queues().ListAllQueues(ctx)
	if err != nil {
		return fail(err)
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
	m.previous.Store(previous)
	unlock()
	m.recordSuccess()
	return nil
}

func (m *SnapshotManager) Current() *ConfigSnapshot {
	if m == nil {
		return nil
	}
	return m.current.Load()
}

// Previous returns the snapshot that was active before the latest successful
// reload. Recovery uses it to find gateways and queues removed by a write whose
// first reload failed.
func (m *SnapshotManager) Previous() *ConfigSnapshot {
	if m == nil {
		return nil
	}
	return m.previous.Load()
}

func (m *SnapshotManager) Status() SnapshotStatus {
	status := SnapshotStatus{}
	if snapshot := m.Current(); snapshot != nil {
		status.Generation = snapshot.Generation
		status.LoadedAt = snapshot.LoadedAt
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
	}
	if m != nil {
		m.statusMu.RLock()
		status.LastAttemptAt = m.lastAttemptAt
		status.LastError = m.lastError
		status.ConsecutiveFailures = m.consecutiveFailures
		status.Stale = m.consecutiveFailures > 0
		m.statusMu.RUnlock()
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

// GatewayProfiles returns the distinct sofia profiles that currently have
// generated gateways. It is used to re-apply gateway configuration after a
// failed snapshot reload recovers.
func (s *ConfigSnapshot) GatewayProfiles() []string {
	if s == nil {
		return nil
	}
	seen := make(map[string]struct{}, len(s.gateways))
	for _, trunk := range s.gateways {
		if trunk.Profile == "" {
			continue
		}
		seen[trunk.Profile] = struct{}{}
	}
	profiles := make([]string, 0, len(seen))
	for profile := range seen {
		profiles = append(profiles, profile)
	}
	sort.Strings(profiles)
	return profiles
}

// QueueDefinitions returns every configured queue. It is used to refresh ACD
// state after a failed snapshot reload recovers.
func (s *ConfigSnapshot) QueueDefinitions() []acd.QueueDefinition {
	if s == nil {
		return nil
	}
	result := make([]acd.QueueDefinition, 0)
	for _, byName := range s.queues {
		for _, queue := range byName {
			result = append(result, queue)
		}
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Domain == result[j].Domain {
			return result[i].Name < result[j].Name
		}
		return result[i].Domain < result[j].Domain
	})
	return result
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
