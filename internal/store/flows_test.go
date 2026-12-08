package store

import (
	"context"
	"testing"
	"time"
)

func TestFlowLoad(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	flow, err := st.Flows().LoadFlow(ctx, "default", "default", 1)
	if err != nil {
		t.Fatal(err)
	}
	if flow.ID != "default" || flow.StartNode() == nil {
		t.Fatalf("unexpected flow: %+v", flow)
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
