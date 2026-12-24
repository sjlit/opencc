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

	active, err := st.Flows().LoadFlow(ctx, "default", "default", 0)
	if err != nil || active.Version != 1 {
		t.Fatalf("active default flow = %+v, err=%v", active, err)
	}

	if _, err := st.Flows().LoadFlow(ctx, "test.local", "default", 1); !errors.Is(err, ivr.ErrFlowNotFound) {
		t.Fatalf("cross-domain default flow must not fall back: %v", err)
	}

	if _, err := st.Flows().LoadFlow(ctx, "default", "missing-flow", 1); err == nil {
		t.Fatal("expected missing flow error")
	}
	if _, err := st.Flows().LoadFlow(ctx, "test.local", "missing-flow", 1); err == nil {
		t.Fatal("non-default flow must not fall back across domains")
	}
}

func TestFlowCRUD(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	domain := fmt.Sprintf("test-%d.example.com", time.Now().UnixNano())
	flowID := "crud"
	ensureTestDomain(t, st, domain)
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		testExec(t, st, cleanupCtx, "DELETE FROM flow_releases WHERE domain = ? AND flow_id = ?", domain, flowID)
		testExec(t, st, cleanupCtx, "DELETE FROM flows WHERE domain = ? AND flow_id = ?", domain, flowID)
		testExec(t, st, cleanupCtx, "DELETE FROM roles WHERE domain = ?", domain)
		testExec(t, st, cleanupCtx, "DELETE FROM domains WHERE name = ?", domain)
	})

	flow := ivr.FlowDef{
		ID: flowID, Name: "crud v1", Start: "hangup",
		Nodes: []ivr.NodeDef{{ID: "hangup", Runnable: "hangup"}},
	}
	first, err := st.Flows().CreateFlow(ctx, domain, flow)
	if err != nil {
		t.Fatal(err)
	}
	if first.Version != 1 || !first.Active {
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
	if second.Version != 2 || second.Active {
		t.Fatalf("second version = %+v", second)
	}
	active, err := st.Flows().LoadFlowVersion(ctx, domain, flowID, 0)
	if err != nil || active.Version != 1 || !active.Active {
		t.Fatalf("active before publish = %+v, err=%v", active, err)
	}
	if err := st.Flows().PublishFlowVersion(ctx, domain, flowID, 2); err != nil {
		t.Fatal(err)
	}
	active, err = st.Flows().LoadFlowVersion(ctx, domain, flowID, 0)
	if err != nil || active.Version != 2 || !active.Active {
		t.Fatalf("active after publish = %+v, err=%v", active, err)
	}
	old, err := st.Flows().LoadFlowVersion(ctx, domain, flowID, 1)
	if err != nil || old.Active {
		t.Fatalf("old version = %+v, err=%v", old, err)
	}
	if err := st.Flows().PublishFlowVersion(ctx, domain, flowID, 1); err != nil {
		t.Fatal(err)
	}
	active, err = st.Flows().LoadFlowVersion(ctx, domain, flowID, 0)
	if err != nil || active.Version != 1 || !active.Active {
		t.Fatalf("active after rollback = %+v, err=%v", active, err)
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
