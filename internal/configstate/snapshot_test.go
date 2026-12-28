package configstate

import (
	"errors"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/calendar"
	"github.com/sjlit/opencc/internal/callerlist"
	"github.com/sjlit/opencc/internal/flow"
	"github.com/sjlit/opencc/internal/queue"
	"github.com/sjlit/opencc/internal/routing"
)

func TestConfigSnapshotEmpty(t *testing.T) {
	snapshot := BuildSnapshot(SnapshotInput{})
	if snapshot == nil {
		t.Fatal("snapshot is nil")
	}
	if snapshot.DomainExists("example.com") {
		t.Fatal("empty snapshot reported a domain")
	}
	if snapshot.ListDevices("example.com") == nil || len(snapshot.ListDevices("example.com")) != 0 {
		t.Fatal("expected non-nil empty device list")
	}
	if snapshot.ListGateways() != nil {
		t.Fatal("expected nil gateways")
	}
	if snapshot.QueueDefinitions() == nil || len(snapshot.QueueDefinitions()) != 0 {
		t.Fatal("expected non-nil empty queue list")
	}
	if open, found, err := snapshot.CalendarOpen("example.com", "work", time.Now()); err != nil || found || open {
		t.Fatalf("calendar = open %v found %v err %v", open, found, err)
	}
	if member, found, err := snapshot.InCallerList("example.com", "vip", "1"); err != nil || found || member {
		t.Fatalf("caller list = member %v found %v err %v", member, found, err)
	}
	if _, err := snapshot.GetDevice("example.com", "1001"); !errors.Is(err, routing.ErrDeviceNotFound) {
		t.Fatalf("GetDevice error = %v", err)
	}
	if _, err := snapshot.GetRemoteRegister("example.com", "gw"); !errors.Is(err, routing.ErrTrunkNotFound) {
		t.Fatalf("GetRemoteRegister error = %v", err)
	}
	if _, _, err := snapshot.LookupOutbound("example.com", "90123"); !errors.Is(err, routing.ErrOutboundRouteNotFound) {
		t.Fatalf("LookupOutbound error = %v", err)
	}
}

func TestConfigSnapshotBuildLookupsAndDomainIsolation(t *testing.T) {
	now := time.Unix(1700000000, 0)
	snapshot := BuildSnapshot(SnapshotInput{
		Domains: []string{" Example.COM "},
		Devices: []routing.Device{
			{Domain: "example.com", Number: "1002", Enabled: true},
			{Domain: "example.com", Number: "1001", Enabled: true},
			{Domain: "other.com", Number: "1001", Enabled: true},
		},
		Trunks: []routing.Trunk{
			{Domain: "example.com", Name: "peer", TrunkMode: routing.TrunkModePeer, GatewayName: "b", Enabled: true},
			{Domain: "example.com", Name: "reg", TrunkMode: routing.TrunkModeRegister, GatewayName: "a", Enabled: true},
			{Domain: "example.com", Name: "remote", TrunkMode: routing.TrunkModeRemoteRegister, RegisterUser: "gw1", Enabled: true},
			{Domain: "example.com", Name: "off", TrunkMode: routing.TrunkModePeer, Enabled: false},
		},
		InboundRoutes: []routing.InboundRoute{
			{Domain: "example.com", Destination: "9999", FlowID: "support", FlowVersion: 0, Enabled: true},
			{Domain: "example.com", Destination: "8888", FlowID: "disabled", FlowVersion: 1, Enabled: false},
		},
		OutboundRoutes: []routing.OutboundRoute{
			{Domain: "example.com", Name: "short", Priority: 1, MatchPrefix: "9", TrunkName: "peer", Enabled: true},
			{Domain: "example.com", Name: "long", Priority: 10, MatchPrefix: "901", TrunkName: "peer", Enabled: true},
			{Domain: "example.com", Name: "disabled", Priority: 0, MatchPrefix: "8", TrunkName: "off", Enabled: false},
		},
		Queues: []queue.QueueDefinition{
			{Domain: "example.com", Name: "support"},
			{Domain: "example.com", Name: "sales"},
			{Domain: "other.com", Name: "support"},
		},
		FlowReleases: []flow.FlowRelease{
			{Domain: "example.com", FlowID: "support", ActiveVersion: 2},
		},
	})
	if !snapshot.DomainExists("EXAMPLE.COM") || snapshot.DomainExists("other.com") {
		t.Fatal("unexpected domain membership")
	}
	devices := snapshot.ListDevices("example.com")
	if len(devices) != 2 || devices[0].Number != "1001" || devices[1].Number != "1002" {
		t.Fatalf("devices = %+v", devices)
	}
	if device, err := snapshot.GetDevice(" Example.com ", " 1001 "); err != nil || device.Number != "1001" {
		t.Fatalf("GetDevice = %+v err = %v", device, err)
	}
	if _, err := snapshot.GetDevice("other.com", "1002"); !errors.Is(err, routing.ErrDeviceNotFound) {
		t.Fatalf("cross-domain device error = %v", err)
	}
	remote, err := snapshot.GetRemoteRegister("example.com", "gw1")
	if err != nil || remote.Name != "remote" {
		t.Fatalf("remote trunk = %+v err = %v", remote, err)
	}
	if _, err := snapshot.GetRemoteRegister("other.com", "gw1"); !errors.Is(err, routing.ErrTrunkNotFound) {
		t.Fatalf("cross-domain remote error = %v", err)
	}
	if remotes := snapshot.ListRemoteRegisters("example.com"); len(remotes) != 1 || remotes[0].RegisterUser != "gw1" {
		t.Fatalf("remote registers = %+v", remotes)
	}
	gateways := snapshot.ListGateways()
	if len(gateways) != 2 || gateways[0].GatewayName != "a" || gateways[1].GatewayName != "b" {
		t.Fatalf("gateways = %+v", gateways)
	}
	gateways[0].Name = "changed"
	if snapshot.ListGateways()[0].Name != "reg" {
		t.Fatal("ListGateways exposed internal slice")
	}
	flowID, version, found, err := snapshot.LookupInbound("example.com", "9999")
	if err != nil || !found || flowID != "support" || version != 2 {
		t.Fatalf("LookupInbound = %q %d %v %v", flowID, version, found, err)
	}
	if _, _, found, _ := snapshot.LookupInbound("example.com", "8888"); found {
		t.Fatal("disabled inbound route resolved")
	}
	if _, _, found, _ := snapshot.LookupInbound("other.com", "9999"); found {
		t.Fatal("cross-domain inbound route resolved")
	}
	if version, ok := snapshot.ActiveFlowVersion("example.com", "support"); !ok || version != 2 {
		t.Fatalf("ActiveFlowVersion = %d %v", version, ok)
	}
	if _, ok := snapshot.ActiveFlowVersion("other.com", "support"); ok {
		t.Fatal("cross-domain flow release resolved")
	}
	route, trunk, err := snapshot.LookupOutbound("example.com", "90123")
	if err != nil || route.Name != "long" || trunk.Name != "peer" {
		t.Fatalf("LookupOutbound = %+v %+v %v", route, trunk, err)
	}
	queues := snapshot.QueueDefinitions()
	if len(queues) != 3 {
		t.Fatalf("QueueDefinitions = %+v", queues)
	}
	if queues[0].Domain != "example.com" || queues[0].Name != "sales" ||
		queues[1].Name != "support" || queues[2].Domain != "other.com" {
		t.Fatalf("queue order = %+v", queues)
	}
	devicesCount, inboundCount, trunksCount, outboundCount, queuesCount := snapshot.Counts()
	if devicesCount != 3 || inboundCount != 2 || trunksCount != 4 || outboundCount != 3 || queuesCount != 3 {
		t.Fatalf("counts = %d %d %d %d %d", devicesCount, inboundCount, trunksCount, outboundCount, queuesCount)
	}
	snapshot.Generation = 7
	snapshot.LoadedAt = now
	if snapshot.Generation != 7 || !snapshot.LoadedAt.Equal(now) {
		t.Fatal("snapshot metadata was not mutable")
	}
}

func TestConfigSnapshotCalendarsAndCallerLists(t *testing.T) {
	snapshot := BuildSnapshot(SnapshotInput{
		Calendars: []calendar.Calendar{
			{Domain: "example.com", Name: "work", Enabled: true, Rules: `{"weekly":[{"weekday":1,"start":"09:00","end":"18:00"}]}`},
			{Domain: "example.com", Name: "off", Enabled: false, Rules: `{"weekly":[{"weekday":1,"start":"00:00","end":"23:59"}]}`},
		},
		CallerLists: []callerlist.CallerList{
			{ID: 7, Domain: "example.com", Name: "vip", Enabled: true},
			{ID: 8, Domain: "example.com", Name: "off", Enabled: false},
		},
		CallerEntries: []callerlist.CallerEntryRecord{
			{ListID: 7, Number: " 13800138000 "},
			{ListID: 8, Number: "13900139000"},
		},
	})
	monday := time.Date(2026, 12, 21, 10, 0, 0, 0, time.Local)
	if open, found, err := snapshot.CalendarOpen("example.com", "work", monday); err != nil || !found || !open {
		t.Fatalf("work calendar = open %v found %v err %v", open, found, err)
	}
	if open, found, err := snapshot.CalendarOpen("example.com", "off", monday); err != nil || !found || open {
		t.Fatalf("disabled calendar = open %v found %v err %v", open, found, err)
	}
	if open, found, err := snapshot.CalendarOpen("example.com", "missing", monday); err != nil || found || open {
		t.Fatalf("missing calendar = open %v found %v err %v", open, found, err)
	}
	if member, found, err := snapshot.InCallerList("example.com", "vip", " 13800138000 "); err != nil || !found || !member {
		t.Fatalf("vip member = %v found %v err %v", member, found, err)
	}
	if member, found, err := snapshot.InCallerList("example.com", "off", "13900139000"); err != nil || !found || member {
		t.Fatalf("disabled list = %v found %v err %v", member, found, err)
	}
	if member, found, err := snapshot.InCallerList("example.com", "vip", "10086"); err != nil || !found || member {
		t.Fatalf("non-member = %v found %v err %v", member, found, err)
	}
	if member, found, err := snapshot.InCallerList("other.com", "vip", "13800138000"); err != nil || found || member {
		t.Fatalf("cross-domain list = %v found %v err %v", member, found, err)
	}
}
