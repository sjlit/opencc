package store

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/sjlit/opencc/internal/acd"
	"github.com/sjlit/opencc/internal/store/model"
)

// ConfigSnapshot is an immutable view of all configuration read by /fs/xml
// and the active-flow resolver. A single ConfigController swaps it atomically
// after loading all tables in one read-only transaction.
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
	flows      map[string]map[string]int
	domains    map[string]struct{}
}

// GatewayStatus reports the applied state of the gateway reconciler.
type GatewayStatus struct {
	DesiredGeneration   uint64
	AppliedGeneration   uint64
	Pending             bool
	LastAttemptAt       time.Time
	LastSuccessAt       time.Time
	LastError           string
	ConsecutiveFailures int
}

// ConfigStatus is the public status of the desired-state config pipeline.
type ConfigStatus struct {
	Generation                uint64
	RoutingGeneration         uint64
	QueuesAppliedGeneration   uint64
	GatewaysAppliedGeneration uint64
	Pending                   bool
	LoadedAt                  time.Time
	LastAttemptAt             time.Time
	LastSuccessAt             time.Time
	LastError                 string
	ConsecutiveFailures       int

	Devices        int
	InboundRoutes  int
	Trunks         int
	OutboundRoutes int
	Queues         int
}

// LoadConfigSnapshot reads every desired configuration table in one
// repeatable-read transaction and returns an immutable snapshot.
func (s *Store) LoadConfigSnapshot(ctx context.Context) (*ConfigSnapshot, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("store database is not configured")
	}
	var (
		domains  []string
		devices  []Device
		trunks   []Trunk
		inbound  []InboundRoute
		outbound []OutboundRoute
		queues   []acd.QueueDefinition
		releases []FlowRelease
	)
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		if err = tx.WithContext(ctx).Model(&model.Domain{}).Order("name").Pluck("name", &domains).Error; err != nil {
			return fmt.Errorf("list domains: %w", err)
		}
		if devices, err = (&DeviceRepository{db: tx}).ListAllDevices(ctx); err != nil {
			return err
		}
		if trunks, err = (&TrunkRepository{db: tx}).ListAllTrunks(ctx); err != nil {
			return err
		}
		if inbound, err = (&InboundRouteRepository{db: tx}).ListAllInboundRoutes(ctx); err != nil {
			return err
		}
		if outbound, err = (&OutboundRouteRepository{db: tx}).ListAllOutboundRoutes(ctx); err != nil {
			return err
		}
		if queues, err = (&QueueRepository{db: tx}).ListAllQueues(ctx); err != nil {
			return err
		}
		if releases, err = (&FlowRepository{db: tx}).ListFlowReleases(ctx); err != nil {
			return err
		}
		return nil
	}, &sql.TxOptions{
		Isolation: sql.LevelRepeatableRead,
		ReadOnly:  true,
	})
	if err != nil {
		return nil, fmt.Errorf("load config snapshot: %w", err)
	}
	return buildConfigSnapshot(domains, devices, trunks, inbound, outbound, queues, releases), nil
}

// buildConfigSnapshot converts the rows read in one transaction into the
// immutable lookup structure served by /fs/xml.
func buildConfigSnapshot(
	domains []string,
	devices []Device,
	trunks []Trunk,
	inbound []InboundRoute,
	outbound []OutboundRoute,
	queues []acd.QueueDefinition,
	releases []FlowRelease,
) *ConfigSnapshot {
	snapshot := &ConfigSnapshot{
		domains:  make(map[string]struct{}, len(domains)),
		devices:  make(map[string]map[string]Device),
		inbound:  make(map[string]map[string]InboundRoute),
		trunks:   make(map[string]map[string]Trunk),
		remote:   make(map[string]map[string]Trunk),
		outbound: make(map[string][]OutboundRoute),
		queues:   make(map[string]map[string]acd.QueueDefinition),
		flows:    make(map[string]map[string]int),
	}
	for _, domain := range domains {
		domain = normalizeFlowDomain(domain)
		if domain != "" {
			snapshot.domains[domain] = struct{}{}
		}
	}
	for _, device := range devices {
		domain := normalizeFlowDomain(device.Domain)
		if snapshot.devices[domain] == nil {
			snapshot.devices[domain] = make(map[string]Device)
		}
		snapshot.devices[domain][device.Number] = device
	}
	for _, trunk := range trunks {
		domain := normalizeFlowDomain(trunk.Domain)
		if snapshot.trunks[domain] == nil {
			snapshot.trunks[domain] = make(map[string]Trunk)
		}
		snapshot.trunks[domain][trunk.Name] = trunk
		if trunk.Enabled && trunk.TrunkMode == TrunkModeRemoteRegister && trunk.RegisterUser != "" {
			if snapshot.remote[domain] == nil {
				snapshot.remote[domain] = make(map[string]Trunk)
			}
			snapshot.remote[domain][trunk.RegisterUser] = trunk
		}
		if trunk.Enabled && (trunk.TrunkMode == TrunkModePeer || trunk.TrunkMode == TrunkModeRegister) {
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
	for _, release := range releases {
		domain := normalizeFlowDomain(release.Domain)
		if snapshot.flows[domain] == nil {
			snapshot.flows[domain] = make(map[string]int)
		}
		snapshot.flows[domain][release.FlowID] = release.ActiveVersion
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
	return snapshot
}

// Counts returns the item counts shown by the config status API.
func (s *ConfigSnapshot) Counts() (devices, inbound, trunks, outbound, queues int) {
	if s == nil {
		return
	}
	for _, items := range s.devices {
		devices += len(items)
	}
	for _, items := range s.inbound {
		inbound += len(items)
	}
	for _, items := range s.trunks {
		trunks += len(items)
	}
	for _, items := range s.outbound {
		outbound += len(items)
	}
	for _, items := range s.queues {
		queues += len(items)
	}
	return
}

// QueueDefinitions returns every configured queue.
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

func (s *ConfigSnapshot) ListGateways() []Trunk {
	if s == nil {
		return nil
	}
	return append([]Trunk(nil), s.gateways...)
}

// DomainExists reports whether the domain was present in the loaded snapshot.
func (s *ConfigSnapshot) DomainExists(raw string) bool {
	if s == nil || len(s.domains) == 0 {
		return false
	}
	_, ok := s.domains[normalizeFlowDomain(raw)]
	return ok
}

func (s *ConfigSnapshot) GetDevice(domain, number string) (*Device, error) {
	if s == nil {
		return nil, ErrDeviceNotFound
	}
	domain = normalizeFlowDomain(domain)
	device, ok := s.devices[domain][strings.TrimSpace(number)]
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
	sort.Slice(result, func(i, j int) bool { return result[i].Number < result[j].Number })
	return result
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

func (s *ConfigSnapshot) LookupInbound(domain, destination string) (string, int, bool, error) {
	if s == nil {
		return "", 0, false, nil
	}
	domain = normalizeFlowDomain(domain)
	route, ok := s.inbound[domain][strings.TrimSpace(destination)]
	if !ok || !route.Enabled {
		return "", 0, false, nil
	}
	version := route.FlowVersion
	if version <= 0 {
		if active, ok := s.activeFlowVersion(domain, route.FlowID); ok {
			version = active
		}
	}
	return route.FlowID, version, true, nil
}

// ActiveFlowVersion resolves the active release of flowID for domain. Flow
// releases are domain-local: there is no cross-domain fallback.
func (s *ConfigSnapshot) ActiveFlowVersion(domain, flowID string) (int, bool) {
	if s == nil {
		return 0, false
	}
	return s.activeFlowVersion(domain, flowID)
}

func (s *ConfigSnapshot) activeFlowVersion(domain, flowID string) (int, bool) {
	domain = normalizeFlowDomain(domain)
	if flows := s.flows[domain]; flows != nil {
		if version, ok := flows[flowID]; ok && version > 0 {
			return version, true
		}
	}
	return 0, false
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
