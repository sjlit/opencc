package store

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/sjlit/opencc/internal/cdr"
	"github.com/sjlit/opencc/internal/ivr"
)

func TestFlowRunRepository(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	now := time.Now().Truncate(time.Second)
	run := &ivr.FlowRun{
		ID:          uuid.NewString(),
		Domain:      "run-test.example.com",
		Node:        "fs1",
		CallID:      "call-" + uuid.NewString(),
		LegID:       "leg-" + uuid.NewString(),
		FlowID:      "support",
		FlowVersion: 2,
		Status:      ivr.RunRunning,
		CurrentNode: "menu",
		StartedAt:   now,
		UpdatedAt:   now,
	}
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		testExec(t, st, cleanupCtx, "DELETE FROM flow_run_steps WHERE run_id = ?", run.ID)
		testExec(t, st, cleanupCtx, "DELETE FROM flow_runs WHERE id = ?", run.ID)
	})
	repo := st.FlowRuns()
	if err := repo.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	loaded, err := repo.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Status != ivr.RunRunning || loaded.CurrentNode != "menu" || loaded.FlowVersion != 2 {
		t.Fatalf("loaded run = %+v", loaded)
	}
	stepID := uuid.NewString()
	if err := st.CDR().InsertFlow(ctx, cdr.FlowRecord{
		Domain:      run.Domain,
		Node:        run.Node,
		CallID:      run.CallID,
		RunID:       run.ID,
		ExecID:      stepID,
		Seq:         1,
		FlowID:      run.FlowID,
		FlowVersion: run.FlowVersion,
		FlowNodeID:  "menu",
		Title:       "menu",
		Runnable:    "input",
		Arguments:   `{"sound":"spec/menu.wav"}`,
		Result:      "1",
		StartedAt:   now,
		EndedAt:     now.Add(time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	steps, err := repo.ListSteps(ctx, run.ID)
	if err != nil || len(steps) != 1 || steps[0].NodeID != "menu" || steps[0].Result != "1" {
		t.Fatalf("steps = %+v, err=%v", steps, err)
	}
	runs, err := repo.ListRuns(ctx, ivr.FlowRunFilter{Domain: run.Domain, CallID: run.CallID})
	if err != nil || len(runs) != 1 || runs[0].ID != run.ID {
		t.Fatalf("runs = %+v, err=%v", runs, err)
	}
	ended := now.Add(2 * time.Second)
	run.Status = ivr.RunHandedOff
	run.EndReason = "handoff"
	run.DurationMs = 2000
	run.EndedAt = &ended
	run.UpdatedAt = ended
	if err := repo.UpdateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	loaded, err = repo.GetRun(ctx, run.ID)
	if err != nil || loaded.Status != ivr.RunHandedOff || loaded.EndReason != "handoff" {
		t.Fatalf("updated run = %+v, err=%v", loaded, err)
	}
	if err := repo.MarkInterrupted(ctx); err != nil {
		t.Fatal(err)
	}
	stats, err := repo.Stats(ctx, ivr.FlowRunStatFilter{Domain: run.Domain, FlowID: run.FlowID})
	if err != nil || len(stats) != 1 || stats[0].Count != 1 || stats[0].MaxDurationMs <= 0 {
		t.Fatalf("stats = %+v, err=%v", stats, err)
	}
	purgeDomain := "purge-" + uuid.NewString()
	purgeRun := *run
	purgeRun.ID = uuid.NewString()
	purgeRun.Domain = purgeDomain
	purgeRun.CallID = "purge-call"
	purgeRun.EndedAt = &ended
	purgeRun.EndReason = "completed"
	if err := repo.CreateRun(ctx, &purgeRun); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		testExec(t, st, cleanupCtx, "DELETE FROM flow_run_steps WHERE run_id = ?", purgeRun.ID)
		testExec(t, st, cleanupCtx, "DELETE FROM flow_runs WHERE id = ?", purgeRun.ID)
	})
	deleted, err := repo.PurgeBefore(ctx, ended.Add(time.Hour))
	if err != nil || deleted < 1 {
		t.Fatalf("purged = %d, err=%v", deleted, err)
	}
	if _, err := repo.GetRun(ctx, purgeRun.ID); err == nil {
		t.Fatal("purged run still exists")
	}
}
