package store

import (
	"context"
	"errors"
	"fmt"
	"sync"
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
		"DELETE FROM cdr_legs WHERE node = ?",
		"DELETE FROM cdr_calls WHERE node = ?",
		"DELETE FROM flow_run_steps WHERE node = ?",
		"DELETE FROM cdr_call_checkpoints WHERE node = ?",
		"DELETE FROM cdr_queue_attempt_checkpoints WHERE node = ?",
	} {
		testExec(t, st, ctx, statement, node)
	}
}

func finalCallRecord(node, callID, domain string, started time.Time) cdr.Record {
	answered := started.Add(5 * time.Second)
	hangup := started.Add(30 * time.Second)
	return cdr.Record{
		Call: cdr.CallRecord{
			Node:                  node,
			CallID:                callID,
			Domain:                domain,
			Direction:             "inbound",
			Caller:                "1000",
			Callee:                "9999",
			CallerDeviceNumber:    "2000",
			LastAgentUserID:       7,
			LastAgentUsername:     "agent",
			LastAgentDeviceNumber: "1001",
			State:                 "ended",
			EndReason:             "normal",
			StartedAt:             started,
			AnsweredAt:            answered,
			FirstAgentAnsweredAt:  answered,
			HangupAt:              hangup,
			BillSeconds:           25,
			AgentTalkSeconds:      20,
			HangupCause:           "NORMAL_CLEARING",
		},
		Legs: []cdr.LegRecord{{
			Node:         node,
			CallID:       callID,
			LegID:        callID + "-leg-agent",
			Domain:       domain,
			DeviceNumber: "1001",
			UserID:       7,
			LegRole:      "agent",
			Direction:    "outbound",
			State:        "ended",
			QueueName:    "support",
			RecordingID:  "rec-1",
			StartedAt:    started.Add(time.Second),
			AnsweredAt:   answered,
			BridgedAt:    answered,
			HangupAt:     hangup,
			BillSeconds:  25,
			HangupCause:  "NORMAL_CLEARING",
		}},
		Final:       true,
		FinalizedAt: hangup,
	}
}

func TestCDRFinalCallAppendAndQuery(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	repo := st.CDR()
	node := cdrTestNode(t)
	domain := "cdr-test.example.com"
	t.Cleanup(func() { cleanupCDRTest(t, st, node) })

	record := finalCallRecord(node, "call-1", domain, time.Unix(1700000000, 0))
	if err := repo.AppendFinalCall(ctx, record); err != nil {
		t.Fatal(err)
	}

	// Archive rows are immutable: a conflicting second final fact for the
	// same call must be ignored instead of overwriting the first one.
	conflict := record
	conflict.Call.BillSeconds = 999
	conflict.Call.EndReason = "changed"
	if err := repo.AppendFinalCall(ctx, conflict); err != nil {
		t.Fatal(err)
	}

	calls, total, err := repo.ListCalls(ctx, CDRCallFilter{Domain: domain})
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(calls) != 1 {
		t.Fatalf("calls = %d total = %d, want 1", len(calls), total)
	}
	if calls[0].State != "ended" || calls[0].BillSeconds != 25 || calls[0].CallerDeviceNumber != "2000" {
		t.Fatalf("unexpected call: %+v", calls[0])
	}

	filtered, total, err := repo.ListCalls(ctx, CDRCallFilter{
		Domain: domain,
		State:  "ended",
		From:   time.Unix(1699999999, 0),
		To:     time.Unix(1700000001, 0),
	})
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(filtered) != 1 {
		t.Fatalf("filtered calls = %d total = %d", len(filtered), total)
	}
	excluded, total, err := repo.ListCalls(ctx, CDRCallFilter{
		Domain: domain,
		From:   time.Unix(1699999999, 0),
		To:     time.Unix(1700000000, 0),
	})
	if err != nil {
		t.Fatal(err)
	}
	if total != 0 || len(excluded) != 0 {
		t.Fatalf("half-open upper bound included row: total=%d rows=%d", total, len(excluded))
	}

	detail, err := repo.GetCall(ctx, domain, node, "call-1")
	if err != nil {
		t.Fatal(err)
	}
	if detail.Call.CallID != "call-1" || len(detail.Legs) != 1 {
		t.Fatalf("unexpected detail: %+v", detail)
	}
	if detail.Legs[0].DeviceNumber != "1001" || detail.Legs[0].State != "ended" {
		t.Fatalf("unexpected leg: %+v", detail.Legs[0])
	}
	if detail.Legs[0].RecordingID != "rec-1" {
		t.Fatalf("final leg recording id lost: %+v", detail.Legs[0])
	}
	if _, err = repo.GetCall(ctx, domain, node, "missing"); !errors.Is(err, ErrCDRNotFound) {
		t.Fatalf("expected not found, got %v", err)
	}
}

func TestCDRQueueAttemptAppendFinalOnly(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	repo := st.CDR()
	node := cdrTestNode(t)
	domain := "cdr-test.example.com"
	t.Cleanup(func() { cleanupCDRTest(t, st, node) })

	call := finalCallRecord(node, "queue-call", domain, time.Unix(1700000000, 0))
	if err := repo.AppendFinalCall(ctx, call); err != nil {
		t.Fatal(err)
	}
	started := call.Call.StartedAt
	attempt := cdr.QueueAttemptRecord{
		ID:                        "attempt-1",
		Domain:                    domain,
		Node:                      node,
		CallID:                    "queue-call",
		QueueName:                 "support",
		CallStartedAt:             started,
		EnqueuedAt:                started.Add(time.Second),
		DequeuedAt:                started.Add(13 * time.Second),
		WaitSeconds:               12,
		MaxWaitSeconds:            120,
		ServiceLevelTargetSeconds: 20,
		Result:                    "answered",
		AnsweredLegID:             "leg-agent",
		Finished:                  true,
		FinalizedAt:               started.Add(13 * time.Second),
	}
	// Non-final progress facts are ignored by the archive.
	inProgress := attempt
	inProgress.Finished = false
	inProgress.Result = "in_progress"
	if err := repo.AppendFinalQueueAttempt(ctx, inProgress); err != nil {
		t.Fatal(err)
	}
	detail, err := repo.GetCall(ctx, domain, node, "queue-call")
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.QueueAttempts) != 0 {
		t.Fatalf("non-final attempt reached archive: %+v", detail.QueueAttempts)
	}

	if err := repo.AppendFinalQueueAttempt(ctx, attempt); err != nil {
		t.Fatal(err)
	}
	// Duplicate terminal delivery is idempotent and never overwrites.
	conflict := attempt
	conflict.WaitSeconds = 999
	conflict.Result = "abandoned"
	if err := repo.AppendFinalQueueAttempt(ctx, conflict); err != nil {
		t.Fatal(err)
	}

	detail, err = repo.GetCall(ctx, domain, node, "queue-call")
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.QueueAttempts) != 1 {
		t.Fatalf("queue attempts = %d, want 1", len(detail.QueueAttempts))
	}
	got := detail.QueueAttempts[0]
	if got.Result != "answered" || !got.Finished || got.AnsweredLegID != "leg-agent" || got.WaitSeconds != 12 {
		t.Fatalf("unexpected queue attempt: %+v", got)
	}
	if detail.Call.QueueWaitSeconds != 12 || detail.Call.LastQueueName != "support" {
		t.Fatalf("call queue summary not derived: %+v", detail.Call)
	}
	attempts, total, err := repo.ListQueueAttempts(ctx, CDRQueueAttemptFilter{
		Domain:    domain,
		Node:      node,
		QueueName: "support",
		Result:    "answered",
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

func TestCDRCallBatchAppend(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	repo := st.CDR()
	node := cdrTestNode(t)
	domain := "cdr-test.example.com"
	t.Cleanup(func() { cleanupCDRTest(t, st, node) })

	started := time.Unix(1700000000, 0)
	record := finalCallRecord(node, "batch-1", domain, started)
	second := finalCallRecord(node, "batch-2", domain, started.Add(time.Second))
	duplicate := record
	duplicate.Call.BillSeconds = 777
	records := []cdr.Record{record, second, duplicate}
	if err := repo.AppendFinalCalls(ctx, records); err != nil {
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
		if call.CallID == "batch-1" && call.BillSeconds != 25 {
			t.Fatalf("batch-1 overwritten by duplicate: %+v", call)
		}
	}
}

func TestCDRCallQueryAmbiguousAcrossNodes(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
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
		record := finalCallRecord(node, "same-call", domain, time.Unix(1700000000, 0))
		if err := repo.AppendFinalCall(ctx, record); err != nil {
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
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	repo := st.CDR()
	node := cdrTestNode(t)
	domain := "cdr-test.example.com"
	t.Cleanup(func() { cleanupCDRTest(t, st, node) })

	started := time.Unix(1700000000, 0)
	record := finalCallRecord(node, "call-1", domain, started)
	if err := repo.AppendFinalCall(ctx, record); err != nil {
		t.Fatal(err)
	}

	flow := cdr.FlowRecord{
		Domain:        domain,
		CallStartedAt: started,
		Node:          node,
		CallID:        "call-1",
		ExecID:        "exec-1",
		FlowID:        "support",
		FlowVersion:   3,
		FlowNodeID:    "menu",
		Title:         "menu",
		Runnable:      "menu",
		Arguments:     `{"prompt":"welcome"}`,
		Result:        "1",
		StartedAt:     started,
		EndedAt:       started.Add(time.Second),
	}
	if err := repo.InsertFlow(ctx, flow); err != nil {
		t.Fatal(err)
	}
	// A duplicate execution delivery is ignored (append-only).
	duplicate := flow
	duplicate.Result = "2"
	duplicate.EndedAt = started.Add(2 * time.Second)
	if err := repo.InsertFlow(ctx, duplicate); err != nil {
		t.Fatal(err)
	}

	detail, err := repo.GetCall(ctx, domain, node, "call-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Flows) != 1 {
		t.Fatalf("flows = %d, want 1", len(detail.Flows))
	}
	if detail.Flows[0].Result != "1" {
		t.Fatalf("duplicate flow overwrote original: %+v", detail.Flows[0])
	}
	if detail.Flows[0].FlowID != "support" || detail.Flows[0].FlowVersion != 3 {
		t.Fatalf("unexpected flow metadata: %+v", detail.Flows[0])
	}

	flow.ExecID = "exec-2"
	flow.Result = "done"
	flow.EndedAt = started.Add(3 * time.Second)
	if err := repo.InsertFlow(ctx, flow); err != nil {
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

func TestCDRFlowRequiresExecID(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	repo := st.CDR()
	err := repo.InsertFlow(ctx, cdr.FlowRecord{
		Domain: "cdr-test.example.com", Node: cdrTestNode(t), CallID: "call-missing-id",
		FlowNodeID: "n1", StartedAt: time.Unix(1700000000, 0), EndedAt: time.Unix(1700000001, 0),
	})
	if err == nil {
		t.Fatal("InsertFlow accepted a record without exec_id")
	}
}

func TestCDRCheckpointStoreLifecycle(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	node := cdrTestNode(t)
	domain := "cdr-test.example.com"
	t.Cleanup(func() { cleanupCDRTest(t, st, node) })

	started := time.Unix(1700000000, 0)
	record := finalCallRecord(node, "checkpoint-call", domain, started)
	record.Final = false
	record.Call.State = "answered"
	record.FinalizedAt = time.Time{}
	if err := st.SaveCallCheckpoint(ctx, record); err != nil {
		t.Fatal(err)
	}
	// Saving again updates the same checkpoint instead of duplicating it.
	record.Call.State = "bridged"
	if err := st.SaveCallCheckpoint(ctx, record); err != nil {
		t.Fatal(err)
	}
	rows, err := st.ListCallCheckpoints(ctx, []string{node})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Call.State != "bridged" || rows[0].Call.CallID != "checkpoint-call" {
		t.Fatalf("unexpected checkpoints: %+v", rows)
	}
	stale, err := st.StaleCallCheckpoints(ctx, time.Now().Add(time.Minute), 10)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, row := range stale {
		if row.Call.Node == node && row.Call.CallID == "checkpoint-call" {
			found = true
		}
	}
	if !found {
		t.Fatalf("stale call checkpoint not listed: %+v", stale)
	}
	if err := st.DeleteCallCheckpoint(ctx, node, "checkpoint-call"); err != nil {
		t.Fatal(err)
	}
	rows, err = st.ListCallCheckpoints(ctx, []string{node})
	if err != nil || len(rows) != 0 {
		t.Fatalf("checkpoint not deleted: rows=%d err=%v", len(rows), err)
	}

	attempt := cdr.QueueAttemptRecord{
		ID: "attempt-checkpoint", Domain: domain, Node: node, CallID: "checkpoint-call",
		QueueName: "support", EnqueuedAt: started, Result: "in_progress",
	}
	if err := st.SaveQueueAttemptCheckpoint(ctx, attempt); err != nil {
		t.Fatal(err)
	}
	attempt.Result = "offered"
	if err := st.SaveQueueAttemptCheckpoint(ctx, attempt); err != nil {
		t.Fatal(err)
	}
	attempts, err := st.ListQueueAttemptCheckpoints(ctx, []string{node})
	if err != nil || len(attempts) != 1 || attempts[0].Result != "offered" {
		t.Fatalf("unexpected queue checkpoints: %+v err=%v", attempts, err)
	}
	if err := st.DeleteQueueAttemptCheckpoint(ctx, attempt.ID); err != nil {
		t.Fatal(err)
	}
	attempts, err = st.ListQueueAttemptCheckpoints(ctx, []string{node})
	if err != nil || len(attempts) != 0 {
		t.Fatalf("queue checkpoint not deleted: %+v err=%v", attempts, err)
	}
}

func TestCDRConcurrentFinalAppends(t *testing.T) {
	if testDriver() != "mysql" {
		t.Skip("MariaDB/MySQL concurrency regression test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	repo := st.CDR()
	node := cdrTestNode(t)
	domain := "cdr-test.example.com"
	t.Cleanup(func() { cleanupCDRTest(t, st, node) })

	started := time.Now()
	base := finalCallRecord(node, "call-concurrent", domain, started)
	if err := repo.AppendFinalCall(ctx, base); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 100)
	for i := 0; i < 50; i++ {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			errs <- repo.AppendFinalCall(ctx, base)
		}(i)
		go func(i int) {
			defer wg.Done()
			record := cdr.QueueAttemptRecord{
				ID:            fmt.Sprintf("attempt-%d", i),
				Domain:        domain,
				Node:          node,
				CallID:        "call-concurrent",
				CallStartedAt: started,
				QueueName:     "support",
				EnqueuedAt:    started.Add(time.Duration(i) * time.Second),
				DequeuedAt:    started.Add(time.Duration(i+1) * time.Second),
				WaitSeconds:   int64(i + 1),
				Result:        "answered",
				Finished:      true,
				FinalizedAt:   started.Add(time.Duration(i+1) * time.Second),
			}
			errs <- repo.AppendFinalQueueAttempt(ctx, record)
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	detail, err := repo.GetCall(ctx, domain, node, "call-concurrent")
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.QueueAttempts) != 50 {
		t.Fatalf("queue attempts = %d, want 50", len(detail.QueueAttempts))
	}
}

func TestCDRFlowBatchInsertAndDedup(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	repo := st.CDR()
	node := cdrTestNode(t)
	domain := "cdr-test.example.com"
	t.Cleanup(func() { cleanupCDRTest(t, st, node) })

	started := time.Unix(1700000000, 0)
	if err := repo.AppendFinalCall(ctx, finalCallRecord(node, "call-batch", domain, started)); err != nil {
		t.Fatal(err)
	}
	records := []cdr.FlowRecord{
		{
			Domain: domain, CallStartedAt: started, Node: node, CallID: "call-batch", ExecID: "exec-batch-1",
			FlowID: "support", FlowVersion: 1, FlowNodeID: "menu", Title: "menu",
			Runnable: "menu", Result: "old", StartedAt: started, EndedAt: started.Add(time.Second),
		},
		{
			Domain: domain, CallStartedAt: started, Node: node, CallID: "call-batch", ExecID: "exec-batch-2",
			FlowID: "support", FlowVersion: 1, FlowNodeID: "queue", Title: "queue",
			Runnable: "queue", Result: "done", StartedAt: started.Add(time.Second), EndedAt: started.Add(2 * time.Second),
		},
		{
			Domain: domain, CallStartedAt: started, Node: node, CallID: "call-batch", ExecID: "exec-batch-1",
			FlowID: "support", FlowVersion: 1, FlowNodeID: "menu", Title: "menu",
			Runnable: "menu", Result: "new", StartedAt: started, EndedAt: started.Add(3 * time.Second),
		},
	}
	if err := repo.InsertFlows(ctx, records); err != nil {
		t.Fatal(err)
	}
	detail, err := repo.GetCall(ctx, domain, node, "call-batch")
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Flows) != 2 {
		t.Fatalf("flows = %d, want 2 (duplicate exec_id must be deduplicated)", len(detail.Flows))
	}
	byNode := make(map[string]CDRFlow, len(detail.Flows))
	for _, flow := range detail.Flows {
		byNode[flow.FlowNodeID] = flow
	}
	if got := byNode["menu"]; got.Result != "old" {
		t.Fatalf("duplicate exec_id result = %+v, want first immutable record", got)
	}
	if got := byNode["queue"]; got.Result != "done" {
		t.Fatalf("second exec_id = %+v, want done", got)
	}
}

func TestCDRCrossMonthChildFactsUseCallMonth(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	repo := st.CDR()
	node := cdrTestNode(t)
	domain := "cdr-cross-month.example.com"
	t.Cleanup(func() { cleanupCDRTest(t, st, node) })

	started := time.Date(2026, 1, 31, 23, 59, 30, 0, time.Local)
	rec := finalCallRecord(node, "cross-month", domain, started)
	rec.FinalizedAt = started.Add(2 * time.Minute)
	if err := repo.AppendFinalCall(ctx, rec); err != nil {
		t.Fatal(err)
	}
	// Queue enqueue and flow step happen after midnight in February; the
	// partition key must stay with the call's January call_month.
	enqueued := time.Date(2026, 2, 1, 0, 0, 10, 0, time.Local)
	attempt := cdr.QueueAttemptRecord{
		ID: "cross-month-attempt", Domain: domain, Node: node, CallID: "cross-month",
		QueueName: "support", CallStartedAt: started, EnqueuedAt: enqueued,
		DequeuedAt: enqueued.Add(5 * time.Second), WaitSeconds: 5,
		Result: "answered", Finished: true, FinalizedAt: enqueued.Add(5 * time.Second),
	}
	if err := repo.AppendFinalQueueAttempt(ctx, attempt); err != nil {
		t.Fatal(err)
	}
	if err := repo.InsertFlow(ctx, cdr.FlowRecord{
		Domain: domain, CallStartedAt: started, Node: node, CallID: "cross-month",
		ExecID: "cross-month-exec", RunID: "run", Seq: 1, FlowID: "f", FlowVersion: 1,
		FlowNodeID: "menu", Title: "menu", Runnable: "menu", Result: "ok",
		StartedAt: enqueued, EndedAt: enqueued.Add(time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	detail, err := repo.GetCall(ctx, domain, node, "cross-month")
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.QueueAttempts) != 1 || detail.QueueAttempts[0].ID != "cross-month-attempt" {
		t.Fatalf("cross-month queue attempt missing from detail: %+v", detail.QueueAttempts)
	}
	if len(detail.Flows) != 1 || detail.Flows[0].RunID != "run" {
		t.Fatalf("cross-month flow missing from detail: %+v", detail.Flows)
	}
}
