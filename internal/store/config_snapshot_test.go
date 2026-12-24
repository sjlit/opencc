package store

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/acd"
	"github.com/sjlit/opencc/internal/ivr"
)

func TestLoadConfigSnapshot(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	domain := "snapshot-test.example.com"
	cleanupTrunkTest(t, st, domain)
	t.Cleanup(func() { cleanupTrunkTest(t, st, domain) })
	ensureTestDomain(t, st, domain)

	if err := st.Devices().CreateDevice(ctx, Device{
		Domain: domain, Number: "1001", Password: "pwd",
		CallTimeout: 30, UserContext: "default", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.Trunks().CreateTrunk(ctx, Trunk{
		Domain: domain, Name: "peer", TrunkMode: TrunkModePeer,
		Proxy: "192.0.2.10:5060", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.Trunks().CreateTrunk(ctx, Trunk{
		Domain: domain, Name: "remote", TrunkMode: TrunkModeRemoteRegister,
		RegisterUser: "gw1", RegisterPassword: "pwd", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.OutboundRoutes().CreateOutboundRoute(ctx, OutboundRoute{
		Domain: domain, Name: "nine", Priority: 10, MatchPrefix: "9",
		StripDigits: 1, TrunkName: "peer", CallerIDMode: "trunk", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}

	snapshot, err := st.LoadConfigSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot == nil {
		t.Fatal("snapshot is nil")
	}
	if got := snapshot.ListDevices(domain); len(got) != 1 || got[0].Number != "1001" {
		t.Fatalf("devices = %+v", got)
	}
	if got, err := snapshot.GetRemoteRegister(domain, "gw1"); err != nil || got.Name != "remote" {
		t.Fatalf("remote trunk = %+v err = %v", got, err)
	}
	route, trunk, err := snapshot.LookupOutbound(domain, "90123")
	if err != nil {
		t.Fatal(err)
	}
	if route.Name != "nine" || trunk.Name != "peer" {
		t.Fatalf("lookup = %+v %+v", route, trunk)
	}
	devices, inbound, trunks, outbound, queues := snapshot.Counts()
	if devices == 0 || inbound != 0 || trunks == 0 || outbound == 0 || queues != 0 {
		t.Fatalf("counts = %d %d %d %d %d", devices, inbound, trunks, outbound, queues)
	}
	if gateways := snapshot.ListGateways(); len(gateways) != 1 || gateways[0].Name != "peer" {
		t.Fatalf("gateways = %+v", gateways)
	}
}

func TestConfigSnapshotDerivedLists(t *testing.T) {
	snapshot := &ConfigSnapshot{
		gateways: []Trunk{
			{Name: "b", Profile: "edge"},
			{Name: "a", Profile: "default"},
		},
		queues: map[string]map[string]acd.QueueDefinition{
			"b.example.com": {"support": {Domain: "b.example.com", Name: "support"}},
			"a.example.com": {"sales": {Domain: "a.example.com", Name: "sales"}},
		},
	}
	if gateways := snapshot.ListGateways(); len(gateways) != 2 || gateways[0].Name != "b" {
		t.Fatalf("gateways = %+v", gateways)
	}
	queues := snapshot.QueueDefinitions()
	if len(queues) != 2 || queues[0].Name != "sales" || queues[1].Name != "support" {
		t.Fatalf("queues = %+v", queues)
	}
}

func TestConfigSnapshotResolvesFlowActiveVersion(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	domain := fmt.Sprintf("flow-snapshot-%d.example.com", time.Now().UnixNano())
	flowID := "support"
	ensureTestDomain(t, st, domain)
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		testExec(t, st, cleanupCtx, "DELETE FROM flow_releases WHERE domain = ? AND flow_id = ?", domain, flowID)
		testExec(t, st, cleanupCtx, "DELETE FROM flows WHERE domain = ? AND flow_id = ?", domain, flowID)
		testExec(t, st, cleanupCtx, "DELETE FROM roles WHERE domain = ?", domain)
		testExec(t, st, cleanupCtx, "DELETE FROM domains WHERE name = ?", domain)
	})

	flow := ivr.FlowDef{ID: flowID, Name: "support", Start: "hangup",
		Nodes: []ivr.NodeDef{{ID: "hangup", Runnable: "hangup"}}}
	if _, err := st.Flows().CreateFlow(ctx, domain, flow); err != nil {
		t.Fatal(err)
	}
	second, err := st.Flows().CreateFlowVersion(ctx, domain, flowID, flow)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Flows().PublishFlowVersion(ctx, domain, flowID, second.Version); err != nil {
		t.Fatal(err)
	}
	snapshot, err := st.LoadConfigSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if version, ok := snapshot.ActiveFlowVersion(domain, flowID); !ok || version != 2 {
		t.Fatalf("active version = %d, ok=%v, want 2", version, ok)
	}
	if version, ok := snapshot.ActiveFlowVersion("default", "default"); !ok || version != 1 {
		t.Fatalf("default active version = %d, ok=%v, want 1", version, ok)
	}
}
