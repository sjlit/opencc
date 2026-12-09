package store

import (
	"context"
	"testing"
	"time"
)

func TestConfigSnapshotManager(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	domain := "snapshot-test.example.com"
	cleanupTrunkTest(t, st, domain)
	t.Cleanup(func() { cleanupTrunkTest(t, st, domain) })

	if err := st.Devices().CreateDevice(ctx, Device{
		Domain: domain, Extension: "1001", Password: "pwd",
		CallTimeout: 30, UserContext: "default", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.Trunks().CreateTrunk(ctx, Trunk{
		Domain: domain, Name: "peer", Mode: TrunkModePeer,
		Proxy: "192.0.2.10:5060", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.Trunks().CreateTrunk(ctx, Trunk{
		Domain: domain, Name: "remote", Mode: TrunkModeRemoteRegister,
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

	manager := st.SnapshotManager()
	if err := manager.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	snapshot := manager.Current()
	if snapshot == nil {
		t.Fatal("snapshot is nil")
	}
	if got := snapshot.ListDevices(domain); len(got) != 1 || got[0].Extension != "1001" {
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
	status := manager.Status()
	if status.Generation != 1 || status.Devices == 0 || status.Trunks == 0 || status.OutboundRoutes == 0 {
		t.Fatalf("unexpected status: %+v", status)
	}
}
