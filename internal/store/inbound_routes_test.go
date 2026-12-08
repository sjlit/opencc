package store

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestInboundRouteCRUD(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	domain := fmt.Sprintf("route-%d.example.com", time.Now().UnixNano())
	destination := "9999"
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = st.DB().ExecContext(cleanupCtx, "DELETE FROM inbound_routes WHERE domain = ? AND destination = ?", domain, destination)
	})

	route := InboundRoute{
		Domain: domain, Destination: destination, FlowID: "default",
		FlowVersion: 0, Enabled: true,
	}
	if err := st.InboundRoutes().CreateInboundRoute(ctx, route); err != nil {
		t.Fatal(err)
	}
	if err := st.InboundRoutes().CreateInboundRoute(ctx, route); !errors.Is(err, ErrInboundRouteExists) {
		t.Fatalf("expected ErrInboundRouteExists, got %v", err)
	}

	flowID, version, found, err := st.InboundRoutes().LookupInbound(ctx, domain, destination)
	if err != nil || !found || flowID != "default" || version != 0 {
		t.Fatalf("lookup = %q/%d/%v, err=%v", flowID, version, found, err)
	}
	loaded, err := st.InboundRoutes().GetInboundRoute(ctx, domain, destination)
	if err != nil || loaded.FlowID != "default" || !loaded.Enabled {
		t.Fatalf("get = %+v, err=%v", loaded, err)
	}
	list, err := st.InboundRoutes().ListInboundRoutes(ctx, domain)
	if err != nil || len(list) != 1 {
		t.Fatalf("list = %+v, err=%v", list, err)
	}

	route.FlowID = "support"
	route.FlowVersion = 2
	route.Enabled = false
	if err := st.InboundRoutes().UpdateInboundRoute(ctx, route); err != nil {
		t.Fatal(err)
	}
	if _, _, found, err := st.InboundRoutes().LookupInbound(ctx, domain, destination); err != nil || found {
		t.Fatalf("disabled lookup found=%v err=%v", found, err)
	}
	loaded, err = st.InboundRoutes().GetInboundRoute(ctx, domain, destination)
	if err != nil || loaded.FlowID != "support" || loaded.FlowVersion != 2 || loaded.Enabled {
		t.Fatalf("updated = %+v, err=%v", loaded, err)
	}

	if err := st.InboundRoutes().DeleteInboundRoute(ctx, domain, destination); err != nil {
		t.Fatal(err)
	}
	if _, err := st.InboundRoutes().GetInboundRoute(ctx, domain, destination); !errors.Is(err, ErrInboundRouteNotFound) {
		t.Fatalf("expected not found, got %v", err)
	}
}
