package store

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/ivr"
)

func TestInboundRouteCRUD(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	domain := fmt.Sprintf("route-%d.example.com", time.Now().UnixNano())
	destination := "9999"
	flowID := "support"
	ensureTestDomain(t, st, domain)
	if _, err := st.Flows().CreateFlow(ctx, domain, ivr.FlowDef{
		ID: flowID, Name: "support", Start: "hangup",
		Nodes: []ivr.NodeDef{{ID: "hangup", Runnable: "hangup"}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Flows().CreateFlowVersion(ctx, domain, flowID, ivr.FlowDef{
		Name: "support v2", Start: "hangup",
		Nodes: []ivr.NodeDef{{ID: "hangup", Runnable: "hangup"}},
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		testExec(t, st, cleanupCtx, "DELETE FROM inbound_routes WHERE domain = ? AND destination = ?", domain, destination)
		testExec(t, st, cleanupCtx, "DELETE FROM inbound_routes WHERE domain = ? AND destination = ?", domain, "bad")
		testExec(t, st, cleanupCtx, "DELETE FROM flow_releases WHERE domain = ?", domain)
		testExec(t, st, cleanupCtx, "DELETE FROM flows WHERE domain = ?", domain)
		testExec(t, st, cleanupCtx, "DELETE FROM roles WHERE domain = ?", domain)
		testExec(t, st, cleanupCtx, "DELETE FROM domains WHERE name = ?", domain)
	})

	route := InboundRoute{
		Domain: domain, Destination: destination, FlowID: flowID,
		FlowVersion: 0, Enabled: true,
	}
	if err := st.InboundRoutes().CreateInboundRoute(ctx, route); err != nil {
		t.Fatal(err)
	}
	if err := st.InboundRoutes().CreateInboundRoute(ctx, route); !errors.Is(err, ErrInboundRouteExists) {
		t.Fatalf("expected ErrInboundRouteExists, got %v", err)
	}
	// A route cannot reference a flow that does not exist in its domain.
	if err := st.InboundRoutes().CreateInboundRoute(ctx, InboundRoute{
		Domain: domain, Destination: "bad", FlowID: "missing", Enabled: true,
	}); err == nil {
		t.Fatal("route with missing flow must be rejected")
	}

	gotFlowID, version, found, err := st.InboundRoutes().LookupInbound(ctx, domain, destination)
	if err != nil || !found || gotFlowID != flowID || version != 0 {
		t.Fatalf("lookup = %q/%d/%v, err=%v", gotFlowID, version, found, err)
	}
	loaded, err := st.InboundRoutes().GetInboundRoute(ctx, domain, destination)
	if err != nil || loaded.FlowID != flowID || !loaded.Enabled {
		t.Fatalf("get = %+v, err=%v", loaded, err)
	}
	list, err := st.InboundRoutes().ListInboundRoutes(ctx, domain)
	if err != nil || len(list) != 1 {
		t.Fatalf("list = %+v, err=%v", list, err)
	}

	route.FlowID = flowID
	route.FlowVersion = 2
	route.Enabled = false
	if err := st.InboundRoutes().UpdateInboundRoute(ctx, route); err != nil {
		t.Fatal(err)
	}
	if _, _, found, err := st.InboundRoutes().LookupInbound(ctx, domain, destination); err != nil || found {
		t.Fatalf("disabled lookup found=%v err=%v", found, err)
	}
	loaded, err = st.InboundRoutes().GetInboundRoute(ctx, domain, destination)
	if err != nil || loaded.FlowID != flowID || loaded.FlowVersion != 2 || loaded.Enabled {
		t.Fatalf("updated = %+v, err=%v", loaded, err)
	}

	if err := st.InboundRoutes().DeleteInboundRoute(ctx, domain, destination); err != nil {
		t.Fatal(err)
	}
	if _, err := st.InboundRoutes().GetInboundRoute(ctx, domain, destination); !errors.Is(err, ErrInboundRouteNotFound) {
		t.Fatalf("expected not found, got %v", err)
	}
}
