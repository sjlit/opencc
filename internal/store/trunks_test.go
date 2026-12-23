package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func cleanupTrunkTest(t *testing.T, st *Store, domain string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, statement := range []string{
		"DELETE FROM outbound_routes WHERE domain = ?",
		"DELETE FROM trunks WHERE domain = ?",
		"DELETE FROM devices WHERE domain = ?",
		"DELETE FROM domains WHERE name = ?",
	} {
		testExec(t, st, ctx, statement, domain)
	}
}

func TestTrunkAndOutboundRouteRepository(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	trunks := st.Trunks()
	routes := st.OutboundRoutes()
	domain := "trunk-test.example.com"
	cleanupTrunkTest(t, st, domain)
	t.Cleanup(func() { cleanupTrunkTest(t, st, domain) })
	ensureTestDomain(t, st, domain)

	peer := Trunk{
		Domain:    domain,
		Name:      "peer-a",
		TrunkMode: TrunkModePeer,
		Proxy:     "192.0.2.10:5060",
		Transport: "udp",
		Enabled:   true,
	}
	if err := trunks.CreateTrunk(ctx, peer); err != nil {
		t.Fatal(err)
	}
	loaded, err := trunks.GetTrunk(ctx, domain, "peer-a")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Revision != 1 || loaded.GatewayName != "cc_trunk-test.example.com_peer-a" {
		t.Fatalf("unexpected trunk: %+v", loaded)
	}

	loaded.Proxy = "192.0.2.11:5060"
	loaded.Revision = 1
	if err := trunks.UpdateTrunk(ctx, *loaded); err != nil {
		t.Fatal(err)
	}
	updated, err := trunks.GetTrunk(ctx, domain, "peer-a")
	if err != nil {
		t.Fatal(err)
	}
	if updated.Proxy != "192.0.2.11:5060" || updated.Revision != 2 {
		t.Fatalf("unexpected updated trunk: %+v", updated)
	}
	updated.Revision = 1
	if err := trunks.UpdateTrunk(ctx, *updated); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("expected version conflict, got %v", err)
	}

	register := Trunk{
		Domain:        domain,
		Name:          "register-a",
		TrunkMode:     TrunkModeRegister,
		Proxy:         "sip.example.com:5060",
		Username:      "user",
		Password:      "pass",
		FromDomain:    "example.com",
		ExpireSeconds: 600,
		RetrySeconds:  30,
		Enabled:       true,
	}
	if err := trunks.CreateTrunk(ctx, register); err != nil {
		t.Fatal(err)
	}
	registerLoaded, err := trunks.GetTrunk(ctx, domain, "register-a")
	if err != nil {
		t.Fatal(err)
	}
	if registerLoaded.TrunkMode != TrunkModeRegister || registerLoaded.GatewayName == "" {
		t.Fatalf("unexpected register trunk: %+v", registerLoaded)
	}

	remote := Trunk{
		Domain:           domain,
		Name:             "remote-a",
		TrunkMode:        TrunkModeRemoteRegister,
		RegisterUser:     "gw100",
		RegisterPassword: "pwd100",
		Enabled:          true,
	}
	if err := trunks.CreateTrunk(ctx, remote); err != nil {
		t.Fatal(err)
	}
	remoteLoaded, err := trunks.GetRemoteRegister(ctx, domain, "gw100")
	if err != nil {
		t.Fatal(err)
	}
	if remoteLoaded.Name != "remote-a" {
		t.Fatalf("unexpected remote trunk: %+v", remoteLoaded)
	}
	gateways, err := trunks.ListGateways(ctx)
	if err != nil {
		t.Fatal(err)
	}
	gotGateways := map[string]bool{}
	for _, gateway := range gateways {
		if gateway.Domain == domain {
			gotGateways[gateway.Name] = true
		}
	}
	if !gotGateways["peer-a"] || !gotGateways["register-a"] || gotGateways["remote-a"] {
		t.Fatalf("unexpected gateways for %s: %+v", domain, gotGateways)
	}
	if err := st.Devices().CreateDevice(ctx, Device{
		Domain:      domain,
		Number:      "gw100",
		Password:    "pwd",
		CallTimeout: 30,
		UserContext: "default",
		Enabled:     true,
	}); !errors.Is(err, ErrDirectoryUserExists) {
		t.Fatalf("expected directory conflict, got %v", err)
	}

	route := OutboundRoute{
		Domain:       domain,
		Name:         "nine",
		Priority:     10,
		MatchPrefix:  "9",
		StripDigits:  1,
		Prepend:      "0",
		TrunkName:    "peer-a",
		CallerIDMode: "trunk",
		Enabled:      true,
	}
	if err := routes.CreateOutboundRoute(ctx, route); err != nil {
		t.Fatal(err)
	}
	loadedRoute, loadedTrunk, err := routes.LookupOutbound(ctx, domain, "90123")
	if err != nil {
		t.Fatal(err)
	}
	if loadedRoute.Name != "nine" || loadedTrunk.Name != "peer-a" {
		t.Fatalf("unexpected lookup: %+v %+v", loadedRoute, loadedTrunk)
	}
	if loadedRoute.Revision != 1 {
		t.Fatalf("route version = %d, want 1", loadedRoute.Revision)
	}
	if err := routes.UpdateOutboundRoute(ctx, OutboundRoute{
		Domain:       domain,
		Name:         "nine",
		Priority:     5,
		MatchPrefix:  "9",
		StripDigits:  1,
		TrunkName:    "peer-a",
		CallerIDMode: "trunk",
		Enabled:      true,
		Revision:     999,
	}); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("expected route version conflict, got %v", err)
	}

	if err := trunks.DeleteTrunk(ctx, domain, "peer-a"); !errors.Is(err, ErrTrunkInUse) {
		t.Fatalf("expected trunk in use, got %v", err)
	}
	if err := routes.DeleteOutboundRoute(ctx, domain, "nine"); err != nil {
		t.Fatal(err)
	}
	if err := trunks.DeleteTrunk(ctx, domain, "peer-a"); err != nil {
		t.Fatal(err)
	}
}
