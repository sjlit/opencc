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
	} {
		if _, err := st.DB().ExecContext(ctx, statement, domain); err != nil {
			t.Logf("cleanup %q: %v", statement, err)
		}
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

	peer := Trunk{
		Domain:    domain,
		Name:      "peer-a",
		Mode:      TrunkModePeer,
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
	if loaded.Version != 1 || loaded.GatewayName != "cc_trunk-test.example.com_peer-a" {
		t.Fatalf("unexpected trunk: %+v", loaded)
	}

	loaded.Proxy = "192.0.2.11:5060"
	loaded.Version = 1
	if err := trunks.UpdateTrunk(ctx, *loaded); err != nil {
		t.Fatal(err)
	}
	updated, err := trunks.GetTrunk(ctx, domain, "peer-a")
	if err != nil {
		t.Fatal(err)
	}
	if updated.Proxy != "192.0.2.11:5060" || updated.Version != 2 {
		t.Fatalf("unexpected updated trunk: %+v", updated)
	}
	updated.Version = 1
	if err := trunks.UpdateTrunk(ctx, *updated); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("expected version conflict, got %v", err)
	}

	register := Trunk{
		Domain:        domain,
		Name:          "register-a",
		Mode:          TrunkModeRegister,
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
	if registerLoaded.Mode != TrunkModeRegister || registerLoaded.GatewayName == "" {
		t.Fatalf("unexpected register trunk: %+v", registerLoaded)
	}

	remote := Trunk{
		Domain:           domain,
		Name:             "remote-a",
		Mode:             TrunkModeRemoteRegister,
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
	if err := st.Devices().CreateDevice(ctx, Device{
		Domain:      domain,
		Extension:   "gw100",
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
	if loadedRoute.Version != 1 {
		t.Fatalf("route version = %d, want 1", loadedRoute.Version)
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
		Version:      999,
	}); !errors.Is(err, ErrVersionConflict) {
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
