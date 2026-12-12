package store

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/ivr"
)

func TestFlowLoad(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	flow, err := st.Flows().LoadFlow(ctx, "default", "default", 1)
	if err != nil {
		t.Fatal(err)
	}
	compiled, lint := ivr.Compile(flow)
	if compiled == nil || !lint.Valid() || compiled.Start() == nil {
		t.Fatalf("seeded default flow does not compile: %+v, errors=%v", flow, lint.Errors)
	}
	if flow.Version != 1 {
		t.Fatalf("flow version = %d, want 1", flow.Version)
	}

	fallback, err := st.Flows().LoadFlow(ctx, "ssa.dialme.cn", "default", 1)
	if err != nil {
		t.Fatalf("default domain fallback: %v", err)
	}
	if fallback.Domain != "default" || fallback.Version != 1 {
		t.Fatalf("unexpected fallback flow: %+v", fallback)
	}

	if _, err := st.Flows().LoadFlow(ctx, "default", "missing-flow", 1); err == nil {
		t.Fatal("expected missing flow error")
	}
	if _, err := st.Flows().LoadFlow(ctx, "ssa.dialme.cn", "missing-flow", 1); err == nil {
		t.Fatal("non-default flow must not fall back across domains")
	}
}

func TestFlowCRUD(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	domain := fmt.Sprintf("test-%d.example.com", time.Now().UnixNano())
	flowID := "crud"
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		testExec(t, st, cleanupCtx, "DELETE FROM flows WHERE domain = ? AND flow_id = ?", domain, flowID)
	})

	flow := ivr.FlowDef{
		ID: flowID, Name: "crud v1", Start: "hangup",
		Nodes: []ivr.NodeDef{{ID: "hangup", Runnable: "hangup"}},
	}
	first, err := st.Flows().CreateFlow(ctx, domain, flow)
	if err != nil {
		t.Fatal(err)
	}
	if first.Version != 1 || !first.Enabled {
		t.Fatalf("first version = %+v", first)
	}
	if _, err := st.Flows().CreateFlow(ctx, domain, flow); !errors.Is(err, ErrFlowExists) {
		t.Fatalf("expected ErrFlowExists, got %v", err)
	}

	second, err := st.Flows().CreateFlowVersion(ctx, domain, flowID, ivr.FlowDef{
		Name: "crud v2", Start: "hangup",
		Nodes: []ivr.NodeDef{{ID: "hangup", Runnable: "hangup"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if second.Version != 2 {
		t.Fatalf("second version = %d, want 2", second.Version)
	}
	latest, err := st.Flows().LoadFlowVersion(ctx, domain, flowID, 0)
	if err != nil || latest.Version != 2 {
		t.Fatalf("latest = %+v, err=%v", latest, err)
	}
	if err := st.Flows().SetFlowVersionEnabled(ctx, domain, flowID, 2, false); err != nil {
		t.Fatal(err)
	}
	latest, err = st.Flows().LoadFlowVersion(ctx, domain, flowID, 0)
	if err != nil || latest.Version != 1 {
		t.Fatalf("after disable latest = %+v, err=%v", latest, err)
	}
	disabled, err := st.Flows().LoadFlowVersion(ctx, domain, flowID, 2)
	if err != nil || disabled.Enabled {
		t.Fatalf("disabled version = %+v, err=%v", disabled, err)
	}

	versions, err := st.Flows().ListFlowVersions(ctx, domain, flowID)
	if err != nil || len(versions) != 2 || versions[0].Version != 2 {
		t.Fatalf("versions = %+v, err=%v", versions, err)
	}
	summaries, err := st.Flows().ListFlows(ctx, domain)
	if err != nil || len(summaries) != 1 {
		t.Fatalf("summaries = %+v, err=%v", summaries, err)
	}
	if summaries[0].LatestVersion != 2 || summaries[0].ActiveVersion != 1 {
		t.Fatalf("summary = %+v", summaries[0])
	}
}
