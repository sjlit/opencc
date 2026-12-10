package store

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/cdr"
)

func cdrTestNode(t *testing.T) string {
	t.Helper()
	return fmt.Sprintf("cdr-test-%d", time.Now().UnixNano())
}

func cleanupCDRTest(t *testing.T, st *Store, node string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, statement := range []string{
		"DELETE FROM cdr_queue_attempts WHERE node = ?",
		"DELETE FROM cdr_flows WHERE fs_node = ?",
		"DELETE FROM cdr_legs WHERE node = ?",
		"DELETE FROM cdr_calls WHERE node = ?",
	} {
		testExec(t, st, ctx, statement, node)
	}
}

func TestCDRCallUpsertAndQuery(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	repo := st.CDR()
	node := cdrTestNode(t)
	domain := "cdr-test.example.com"
	t.Cleanup(func() { cleanupCDRTest(t, st, node) })

	call := cdr.CallRecord{
		Node:        node,
		CallUUID:    "call-1",
		Domain:      domain,
		Direction:   "inbound",
		Caller:      "1000",
		Callee:      "9999",
		Device:      "2000",
		Status:      "in_progress",
		StartEpoch:  1700000000,
		AnswerEpoch: 1700000005,
		HangupCause: "",
	}
	legs := []cdr.LegRecord{{
		Node:        node,
		CallUUID:    "call-1",
		LegUUID:     "leg-1",
		Domain:      domain,
		Device:      "2000",
		Direction:   "outbound",
		Status:      "answered",
		StartEpoch:  1700000001,
		AnswerEpoch: 1700000005,
	}}
	if err := repo.UpsertCall(ctx, call, legs); err != nil {
		t.Fatal(err)
	}

	// Upserting the same call must not duplicate it.
	call.Status = "completed"
	call.HangupEpoch = 1700000030
	call.BillSeconds = 25
	call.HangupCause = "NORMAL_CLEARING"
	legs[0].Status = "ended"
	legs[0].HangupEpoch = 1700000030
	if err := repo.UpsertCall(ctx, call, legs); err != nil {
		t.Fatal(err)
	}

	calls, total, err := repo.ListCalls(ctx, CDRCallFilter{Domain: domain})
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(calls) != 1 {
		t.Fatalf("calls = %d total = %d, want 1", len(calls), total)
	}
	if calls[0].Status != "completed" || calls[0].BillSeconds != 25 || calls[0].Device != "2000" {
		t.Fatalf("unexpected call: %+v", calls[0])
	}

	filtered, total, err := repo.ListCalls(ctx, CDRCallFilter{
		Domain: domain,
		Status: "completed",
		From:   1699999999,
		To:     1700000001,
	})
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(filtered) != 1 {
		t.Fatalf("filtered calls = %d total = %d", len(filtered), total)
	}

	detail, err := repo.GetCall(ctx, domain, node, "call-1")
	if err != nil {
		t.Fatal(err)
	}
	if detail.Call.CallUUID != "call-1" || len(detail.Legs) != 1 {
		t.Fatalf("unexpected detail: %+v", detail)
	}
	if detail.Legs[0].Device != "2000" || detail.Legs[0].Status != "ended" {
		t.Fatalf("unexpected leg: %+v", detail.Legs[0])
	}
	if _, err = repo.GetCall(ctx, domain, node, "missing"); !errors.Is(err, ErrCDRNotFound) {
		t.Fatalf("expected not found, got %v", err)
	}
}

func TestCDRQueueAttemptUpsertKeepsFinalState(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	repo := st.CDR()
	node := cdrTestNode(t)
	domain := "cdr-test.example.com"
	t.Cleanup(func() { cleanupCDRTest(t, st, node) })

	call := cdr.CallRecord{
		Node:       node,
		CallUUID:   "queue-call",
		Domain:     domain,
		Status:     "completed",
		StartEpoch: 1700000000,
	}
	if err := repo.UpsertCall(ctx, call, nil); err != nil {
		t.Fatal(err)
	}
	attempt := cdr.QueueAttemptRecord{
		ID:                  "attempt-1",
		Domain:              domain,
		Node:                node,
		CallUUID:            "queue-call",
		Queue:               "support",
		EnqueueEpoch:        1700000001,
		MaxWaitSeconds:      120,
		ServiceLevelSeconds: 20,
		Result:              "in_progress",
	}
	if err := repo.UpsertQueueAttempt(ctx, attempt); err != nil {
		t.Fatal(err)
	}
	attempt.DequeueEpoch = 1700000013
	attempt.WaitSeconds = 12
	attempt.Result = "answered"
	attempt.AnsweredLegUUID = "leg-agent"
	attempt.Final = true
	if err := repo.UpsertQueueAttempt(ctx, attempt); err != nil {
		t.Fatal(err)
	}

	// A delayed in-progress update must not overwrite the final result.
	attempt.Result = "in_progress"
	attempt.Final = false
	attempt.WaitSeconds = 0
	if err := repo.UpsertQueueAttempt(ctx, attempt); err != nil {
		t.Fatal(err)
	}

	detail, err := repo.GetCall(ctx, domain, node, "queue-call")
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.QueueAttempts) != 1 {
		t.Fatalf("queue attempts = %d, want 1", len(detail.QueueAttempts))
	}
	got := detail.QueueAttempts[0]
	if got.Result != "answered" || !got.Final || got.AnsweredLegUUID != "leg-agent" {
		t.Fatalf("unexpected queue attempt: %+v", got)
	}
	if detail.Call.QueueWaitSeconds != 12 {
		t.Fatalf("call queue wait = %d, want 12", detail.Call.QueueWaitSeconds)
	}
	attempts, total, err := repo.ListQueueAttempts(ctx, CDRQueueAttemptFilter{
		Domain: domain,
		Node:   node,
		Queue:  "support",
		Result: "answered",
	})
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(attempts) != 1 || attempts[0].WaitSeconds != 12 {
		t.Fatalf("unexpected queue attempt list: total=%d attempts=%+v", total, attempts)
	}
	calls, _, err := repo.ListCalls(ctx, CDRCallFilter{Domain: domain, Node: node})
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 || calls[0].QueueWaitSeconds != 12 {
		t.Fatalf("unexpected call queue summary: %+v", calls)
	}
}

func TestCDRLegRecordingIDIsNotOverwrittenBySnapshots(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	repo := st.CDR()
	node := cdrTestNode(t)
	domain := "cdr-test.example.com"
	t.Cleanup(func() { cleanupCDRTest(t, st, node) })

	call := cdr.CallRecord{
		Node:       node,
		CallUUID:   "record-call",
		Domain:     domain,
		Status:     "in_progress",
		StartEpoch: 1700000000,
	}
	legs := []cdr.LegRecord{{
		Node:        node,
		CallUUID:    "record-call",
		LegUUID:     "record-leg",
		Domain:      domain,
		Role:        "agent",
		RecordingID: "rec-1",
		Status:      "bridged",
	}}
	if err := repo.UpsertCall(ctx, call, legs); err != nil {
		t.Fatal(err)
	}
	if err := repo.UpdateLegRecording(ctx, node, "record-leg", "rec-2"); err != nil {
		t.Fatal(err)
	}
	legs[0].RecordingID = ""
	legs[0].Status = "ended"
	if err := repo.UpsertCall(ctx, call, legs); err != nil {
		t.Fatal(err)
	}
	detail, err := repo.GetCall(ctx, domain, node, "record-call")
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Legs) != 1 || detail.Legs[0].RecordingID != "rec-2" {
		t.Fatalf("recording id regressed: %+v", detail.Legs)
	}
}

func TestCDRCallUpsertBatch(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	repo := st.CDR()
	node := cdrTestNode(t)
	domain := "cdr-test.example.com"
	t.Cleanup(func() { cleanupCDRTest(t, st, node) })

	records := []cdr.Record{
		{
			Call: cdr.CallRecord{Node: node, CallUUID: "batch-1", Domain: domain, Status: "ringing", StartEpoch: 1700000000},
			Legs: []cdr.LegRecord{{Node: node, CallUUID: "batch-1", LegUUID: "batch-leg-1", Domain: domain, Status: "ringing", StartEpoch: 1700000000}},
		},
		{
			Call: cdr.CallRecord{Node: node, CallUUID: "batch-2", Domain: domain, Status: "ringing", StartEpoch: 1700000001},
			Legs: []cdr.LegRecord{{Node: node, CallUUID: "batch-2", LegUUID: "batch-leg-2", Domain: domain, Status: "ringing", StartEpoch: 1700000001}},
		},
		// Duplicate conflict key: the last snapshot wins and must not make
		// PostgreSQL reject the statement.
		{
			Call: cdr.CallRecord{Node: node, CallUUID: "batch-1", Domain: domain, Status: "completed", StartEpoch: 1700000000},
			Legs: []cdr.LegRecord{{Node: node, CallUUID: "batch-1", LegUUID: "batch-leg-1", Domain: domain, Status: "ended", StartEpoch: 1700000000}},
		},
	}
	if err := repo.UpsertCalls(ctx, records); err != nil {
		t.Fatal(err)
	}
	calls, total, err := repo.ListCalls(ctx, CDRCallFilter{Domain: domain, Node: node})
	if err != nil {
		t.Fatal(err)
	}
	if total != 2 || len(calls) != 2 {
		t.Fatalf("calls = %d total = %d, want 2", len(calls), total)
	}
	for _, call := range calls {
		if call.CallUUID == "batch-1" && call.Status != "completed" {
			t.Fatalf("batch-1 status = %q, want completed", call.Status)
		}
	}
}

func TestCDRCallQueryAmbiguousAcrossNodes(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	repo := st.CDR()
	domain := "cdr-test.example.com"
	nodeA := cdrTestNode(t)
	nodeB := cdrTestNode(t)
	t.Cleanup(func() {
		cleanupCDRTest(t, st, nodeA)
		cleanupCDRTest(t, st, nodeB)
	})

	for _, node := range []string{nodeA, nodeB} {
		err := repo.UpsertCall(ctx, cdr.CallRecord{
			Node:       node,
			CallUUID:   "same-call",
			Domain:     domain,
			Status:     "completed",
			StartEpoch: 1700000000,
		}, nil)
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := repo.GetCall(ctx, domain, "", "same-call"); !errors.Is(err, ErrCDRAmbiguous) {
		t.Fatalf("expected ambiguous, got %v", err)
	}
	detail, err := repo.GetCall(ctx, domain, nodeA, "same-call")
	if err != nil {
		t.Fatal(err)
	}
	if detail.Call.Node != nodeA {
		t.Fatalf("node = %s, want %s", detail.Call.Node, nodeA)
	}
}

func TestCDRFlowInsertIsIdempotent(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	repo := st.CDR()
	node := cdrTestNode(t)
	domain := "cdr-test.example.com"
	t.Cleanup(func() { cleanupCDRTest(t, st, node) })

	if err := repo.UpsertCall(ctx, cdr.CallRecord{
		Node:       node,
		CallUUID:   "call-1",
		Domain:     domain,
		Status:     "completed",
		StartEpoch: 1700000000,
	}, nil); err != nil {
		t.Fatal(err)
	}

	record := cdr.FlowRecord{
		Domain:     domain,
		FSNode:     node,
		CallUUID:   "call-1",
		ExecID:     "exec-1",
		NodeID:     "menu",
		Name:       "menu",
		Type:       "menu",
		Arguments:  `{"prompt":"welcome"}`,
		Result:     "1",
		StartEpoch: 1700000000,
		EndEpoch:   1700000001,
	}
	if err := repo.InsertFlow(ctx, record); err != nil {
		t.Fatal(err)
	}
	record.Result = "2"
	record.EndEpoch = 1700000002
	if err := repo.InsertFlow(ctx, record); err != nil {
		t.Fatal(err)
	}

	detail, err := repo.GetCall(ctx, domain, node, "call-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Flows) != 1 {
		t.Fatalf("flows = %d, want 1", len(detail.Flows))
	}
	if detail.Flows[0].Result != "2" || detail.Flows[0].EndEpoch != 1700000002 {
		t.Fatalf("unexpected flow: %+v", detail.Flows[0])
	}

	// The same node can legitimately run again with a new execution id.
	record.ExecID = "exec-2"
	if err := repo.InsertFlow(ctx, record); err != nil {
		t.Fatal(err)
	}
	detail, err = repo.GetCall(ctx, domain, node, "call-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Flows) != 2 {
		t.Fatalf("flows = %d, want 2", len(detail.Flows))
	}
}

func TestCDRFlowEmptyExecIDIsNullable(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	repo := st.CDR()
	node := cdrTestNode(t)
	domain := "cdr-test.example.com"
	t.Cleanup(func() { cleanupCDRTest(t, st, node) })

	if err := repo.UpsertCall(ctx, cdr.CallRecord{
		Node:       node,
		CallUUID:   "call-legacy",
		Domain:     domain,
		Status:     "completed",
		StartEpoch: 1700000000,
	}, nil); err != nil {
		t.Fatal(err)
	}
	// Older writers do not know exec_id. They must not collide with each
	// other through the unique key during a rolling upgrade.
	for _, nodeID := range []string{"legacy-1", "legacy-2"} {
		if err := repo.InsertFlow(ctx, cdr.FlowRecord{
			Domain:     domain,
			FSNode:     node,
			CallUUID:   "call-legacy",
			NodeID:     nodeID,
			StartEpoch: 1700000000,
		}); err != nil {
			t.Fatal(err)
		}
	}
	detail, err := repo.GetCall(ctx, domain, node, "call-legacy")
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Flows) != 2 {
		t.Fatalf("flows = %d, want 2", len(detail.Flows))
	}
}

func TestCDRStaleListAndMark(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	repo := st.CDR()
	node := cdrTestNode(t)
	domain := "cdr-test.example.com"
	t.Cleanup(func() { cleanupCDRTest(t, st, node) })

	now := time.Now().Unix()
	err := repo.UpsertCall(ctx, cdr.CallRecord{
		Node:       node,
		CallUUID:   "stale-1",
		Domain:     domain,
		Status:     "answered",
		StartEpoch: now - 7200,
	}, []cdr.LegRecord{{
		Node:       node,
		CallUUID:   "stale-1",
		LegUUID:    "stale-leg-1",
		Domain:     domain,
		Status:     "answered",
		StartEpoch: now - 7199,
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.UpsertCall(ctx, cdr.CallRecord{
		Node:       node,
		CallUUID:   "stale-completed",
		Domain:     domain,
		Status:     "completed",
		StartEpoch: now - 7200,
	}, nil); err != nil {
		t.Fatal(err)
	}

	stale, err := repo.ListStaleCalls(ctx, now-3600, 10)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, call := range stale {
		if call.CallUUID == "stale-completed" {
			t.Fatalf("completed call must not be listed as stale: %+v", call)
		}
		if call.CallUUID == "stale-1" && call.Node == node {
			found = true
		}
	}
	if !found {
		t.Fatalf("stale call not listed: %+v", stale)
	}

	marked, err := repo.MarkCallInterrupted(ctx, node, "stale-1", now, "stale_cleanup")
	if err != nil {
		t.Fatal(err)
	}
	if !marked {
		t.Fatal("expected stale call to be marked")
	}
	marked, err = repo.MarkCallInterrupted(ctx, node, "stale-1", now, "stale_cleanup")
	if err != nil {
		t.Fatal(err)
	}
	if marked {
		t.Fatal("second mark should be a no-op")
	}

	detail, err := repo.GetCall(ctx, domain, node, "stale-1")
	if err != nil {
		t.Fatal(err)
	}
	if detail.Call.Status != "interrupted" || !detail.Call.Interrupted {
		t.Fatalf("unexpected call: %+v", detail.Call)
	}
	if detail.Call.HangupCause != "stale_cleanup" {
		t.Fatalf("unexpected cause %q", detail.Call.HangupCause)
	}
	if len(detail.Legs) != 1 || detail.Legs[0].Status != "ended" || detail.Legs[0].HangupCause != "stale_cleanup" {
		t.Fatalf("unexpected legs: %+v", detail.Legs)
	}
}
