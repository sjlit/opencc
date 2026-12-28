package configstate

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/sjlit/opencc/internal/calendar"
	"github.com/sjlit/opencc/internal/callerlist"
	tenantdomain "github.com/sjlit/opencc/internal/domain"
	"github.com/sjlit/opencc/internal/flow"
	"github.com/sjlit/opencc/internal/queue"
	"github.com/sjlit/opencc/internal/routing"
)

// ConfigSnapshot is an immutable view of all configuration read by /fs/xml
// and the active-flow resolver. A single ConfigController swaps it atomically
// after loading all tables in one read-only transaction.
type ConfigSnapshot struct {
	Generation uint64
	LoadedAt   time.Time

	devices       map[string]map[string]routing.Device
	inbound       map[string]map[string]routing.InboundRoute
	trunks        map[string]map[string]routing.Trunk
	remote        map[string]map[string]routing.Trunk
	gateways      []routing.Trunk
	outbound      map[string][]routing.OutboundRoute
	queues        map[string]map[string]queue.QueueDefinition
	calendars     map[string]map[string]calendar.Calendar
	callerLists   map[string]map[string]callerlist.CallerList
	callerEntries map[string]map[string]map[string]struct{}
	flows         map[string]map[string]int
	domains       map[string]struct{}
}

// SnapshotInput holds the rows loaded in one repeatable-read transaction.
type SnapshotInput struct {
	Domains        []string
	Devices        []routing.Device
	Trunks         []routing.Trunk
	InboundRoutes  []routing.InboundRoute
	OutboundRoutes []routing.OutboundRoute
	Queues         []queue.QueueDefinition
	Calendars      []calendar.Calendar
	CallerLists    []callerlist.CallerList
	CallerEntries  []callerlist.CallerEntryRecord
	FlowReleases   []flow.FlowRelease
}

// BuildSnapshot converts the rows read in one transaction into the immutable
// lookup structure served by /fs/xml.
func BuildSnapshot(input SnapshotInput) *ConfigSnapshot {
	snapshot := &ConfigSnapshot{
		domains:       make(map[string]struct{}, len(input.Domains)),
		devices:       make(map[string]map[string]routing.Device),
		inbound:       make(map[string]map[string]routing.InboundRoute),
		trunks:        make(map[string]map[string]routing.Trunk),
		remote:        make(map[string]map[string]routing.Trunk),
		outbound:      make(map[string][]routing.OutboundRoute),
		queues:        make(map[string]map[string]queue.QueueDefinition),
		calendars:     make(map[string]map[string]calendar.Calendar),
		callerLists:   make(map[string]map[string]callerlist.CallerList),
		callerEntries: make(map[string]map[string]map[string]struct{}),
		flows:         make(map[string]map[string]int),
	}
	for _, domain := range input.Domains {
		domain = normalizeDomain(domain)
		if domain != "" {
			snapshot.domains[domain] = struct{}{}
		}
	}
	for _, device := range input.Devices {
		domain := normalizeDomain(device.Domain)
		if snapshot.devices[domain] == nil {
			snapshot.devices[domain] = make(map[string]routing.Device)
		}
		snapshot.devices[domain][device.Number] = device
	}
	for _, trunk := range input.Trunks {
		domain := normalizeDomain(trunk.Domain)
		if snapshot.trunks[domain] == nil {
			snapshot.trunks[domain] = make(map[string]routing.Trunk)
		}
		snapshot.trunks[domain][trunk.Name] = trunk
		if trunk.Enabled && trunk.TrunkMode == routing.TrunkModeRemoteRegister && trunk.RegisterUser != "" {
			if snapshot.remote[domain] == nil {
				snapshot.remote[domain] = make(map[string]routing.Trunk)
			}
			snapshot.remote[domain][trunk.RegisterUser] = trunk
		}
		if trunk.Enabled && (trunk.TrunkMode == routing.TrunkModePeer || trunk.TrunkMode == routing.TrunkModeRegister) {
			snapshot.gateways = append(snapshot.gateways, trunk)
		}
	}
	for _, route := range input.InboundRoutes {
		domain := normalizeDomain(route.Domain)
		if snapshot.inbound[domain] == nil {
			snapshot.inbound[domain] = make(map[string]routing.InboundRoute)
		}
		snapshot.inbound[domain][route.Destination] = route
	}
	for _, route := range input.OutboundRoutes {
		domain := normalizeDomain(route.Domain)
		snapshot.outbound[domain] = append(snapshot.outbound[domain], route)
	}
	for _, item := range input.Queues {
		domain := normalizeDomain(item.Domain)
		if snapshot.queues[domain] == nil {
			snapshot.queues[domain] = make(map[string]queue.QueueDefinition)
		}
		snapshot.queues[domain][item.Name] = item
	}
	for _, item := range input.Calendars {
		domain := normalizeDomain(item.Domain)
		if snapshot.calendars[domain] == nil {
			snapshot.calendars[domain] = make(map[string]calendar.Calendar)
		}
		snapshot.calendars[domain][item.Name] = item
	}
	type callerListKey struct {
		domain string
		name   string
	}
	listKeys := make(map[uint64]callerListKey, len(input.CallerLists))
	for _, list := range input.CallerLists {
		domain := normalizeDomain(list.Domain)
		if snapshot.callerLists[domain] == nil {
			snapshot.callerLists[domain] = make(map[string]callerlist.CallerList)
		}
		snapshot.callerLists[domain][list.Name] = list
		if snapshot.callerEntries[domain] == nil {
			snapshot.callerEntries[domain] = make(map[string]map[string]struct{})
		}
		snapshot.callerEntries[domain][list.Name] = make(map[string]struct{})
		listKeys[list.ID] = callerListKey{domain: domain, name: list.Name}
	}
	for _, entry := range input.CallerEntries {
		key, ok := listKeys[entry.ListID]
		if !ok {
			continue
		}
		snapshot.callerEntries[key.domain][key.name][strings.TrimSpace(entry.Number)] = struct{}{}
	}
	for _, release := range input.FlowReleases {
		domain := normalizeDomain(release.Domain)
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

func normalizeDomain(raw string) string {
	return tenantdomain.Normalize(raw)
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
func (s *ConfigSnapshot) QueueDefinitions() []queue.QueueDefinition {
	if s == nil {
		return nil
	}
	result := make([]queue.QueueDefinition, 0)
	for _, byName := range s.queues {
		for _, item := range byName {
			result = append(result, item)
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

func (s *ConfigSnapshot) ListGateways() []routing.Trunk {
	if s == nil {
		return nil
	}
	return append([]routing.Trunk(nil), s.gateways...)
}

// DomainExists reports whether the domain was present in the loaded snapshot.
func (s *ConfigSnapshot) DomainExists(raw string) bool {
	if s == nil || len(s.domains) == 0 {
		return false
	}
	_, ok := s.domains[normalizeDomain(raw)]
	return ok
}

func (s *ConfigSnapshot) GetDevice(domain, number string) (*routing.Device, error) {
	if s == nil {
		return nil, routing.ErrDeviceNotFound
	}
	domain = normalizeDomain(domain)
	device, ok := s.devices[domain][strings.TrimSpace(number)]
	if !ok {
		return nil, routing.ErrDeviceNotFound
	}
	return &device, nil
}

func (s *ConfigSnapshot) ListDevices(domain string) []routing.Device {
	if s == nil {
		return nil
	}
	domain = normalizeDomain(domain)
	items := s.devices[domain]
	result := make([]routing.Device, 0, len(items))
	for _, device := range items {
		result = append(result, device)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Number < result[j].Number })
	return result
}

func (s *ConfigSnapshot) GetRemoteRegister(domain, user string) (*routing.Trunk, error) {
	if s == nil {
		return nil, routing.ErrTrunkNotFound
	}
	domain = normalizeDomain(domain)
	trunk, ok := s.remote[domain][strings.TrimSpace(user)]
	if !ok {
		return nil, routing.ErrTrunkNotFound
	}
	return &trunk, nil
}

func (s *ConfigSnapshot) ListRemoteRegisters(domain string) []routing.Trunk {
	if s == nil {
		return nil
	}
	domain = normalizeDomain(domain)
	result := make([]routing.Trunk, 0, len(s.remote[domain]))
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
	domain = normalizeDomain(domain)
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
	domain = normalizeDomain(domain)
	if flows := s.flows[domain]; flows != nil {
		if version, ok := flows[flowID]; ok && version > 0 {
			return version, true
		}
	}
	return 0, false
}

func (s *ConfigSnapshot) LookupOutbound(domain, destination string) (*routing.OutboundRoute, *routing.Trunk, error) {
	if s == nil {
		return nil, nil, routing.ErrOutboundRouteNotFound
	}
	domain = normalizeDomain(domain)
	destination = strings.TrimSpace(destination)
	for i := range s.outbound[domain] {
		route := &s.outbound[domain][i]
		if !route.Enabled || !strings.HasPrefix(destination, route.MatchPrefix) {
			continue
		}
		trunk, ok := s.trunks[domain][route.TrunkName]
		if !ok || !trunk.Enabled {
			return nil, nil, fmt.Errorf("%w: trunk %q", routing.ErrTrunkNotFound, route.TrunkName)
		}
		return route, &trunk, nil
	}
	return nil, nil, routing.ErrOutboundRouteNotFound
}

// CalendarOpen evaluates a named calendar from this snapshot. found is false
// when the domain has no calendar with that name; a disabled calendar is
// reported as closed.
func (s *ConfigSnapshot) CalendarOpen(domain, name string, at time.Time) (open bool, found bool, err error) {
	if s == nil {
		return false, false, nil
	}
	domain = normalizeDomain(domain)
	item, ok := s.calendars[domain][strings.TrimSpace(name)]
	if !ok {
		return false, false, nil
	}
	if !item.Enabled {
		return false, true, nil
	}
	open, err = calendar.Evaluate(item.Rules, at)
	return open, true, err
}

// InCallerList reports whether number belongs to the named caller list. found
// is false when the domain has no such list; a disabled list is reported as
// found but empty.
func (s *ConfigSnapshot) InCallerList(domain, name, number string) (member bool, found bool, err error) {
	if s == nil {
		return false, false, nil
	}
	domain = normalizeDomain(domain)
	name = strings.TrimSpace(name)
	list, ok := s.callerLists[domain][name]
	if !ok {
		return false, false, nil
	}
	if !list.Enabled {
		return false, true, nil
	}
	entries := s.callerEntries[domain][name]
	_, member = entries[strings.TrimSpace(number)]
	return member, true, nil
}
