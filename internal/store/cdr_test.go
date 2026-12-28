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
		Node:               node,
		CallID:             "call-1",
		Domain:             domain,
		Direction:          "inbound",
		Caller:             "1000",
		Callee:             "9999",
		CallerDeviceNumber: "2000",
		State:              "in_progress",
		StartedAt:          time.Unix(1700000000, 0),
		AnsweredAt:         time.Unix(1700000005, 0),
		HangupCause:        "",
	}
	legs := []cdr.LegRecord{{
		Node:         node,
		CallID:       "call-1",
		LegID:        "leg-1",
		Domain:       domain,
		DeviceNumber: "2000",
		Direction:    "outbound",
		State:        "answered",
		StartedAt:    time.Unix(1700000001, 0),
		AnsweredAt:   time.Unix(1700000005, 0),
	}}
	if err := repo.UpsertCall(ctx, call, legs); err != nil {
		t.Fatal(err)
	}

	// Upserting the same call must not duplicate it.
	call.State = "ended"
	call.EndReason = "normal"
	call.HangupAt = time.Unix(1700000030, 0)
	call.BillSeconds = 25
	call.HangupCause = "NORMAL_CLEARING"
	legs[0].State = "ended"
	legs[0].HangupAt = time.Unix(1700000030, 0)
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
	// To is exclusive: a range ending exactly at started_epoch excludes it.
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
	if detail.Legs[0].DeviceNumber != "2000" || detail.Legs[0].State != "ended" {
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
		Node:      node,
		CallID:    "queue-call",
		Domain:    domain,
		State:     "ended",
		StartedAt: time.Unix(1700000000, 0),
	}
	if err := repo.UpsertCall(ctx, call, nil); err != nil {
		t.Fatal(err)
	}
	attempt := cdr.QueueAttemptRecord{
		ID:                        "attempt-1",
		Domain:                    domain,
		Node:                      node,
		CallID:                    "queue-call",
		QueueName:                 "support",
		EnqueuedAt:                time.Unix(1700000001, 0),
		MaxWaitSeconds:            120,
		ServiceLevelTargetSeconds: 20,
		Result:                    "in_progress",
	}
	if err := repo.UpsertQueueAttempt(ctx, attempt); err != nil {
		t.Fatal(err)
	}
	attempt.DequeuedAt = time.Unix(1700000013, 0)
	attempt.WaitSeconds = 12
	attempt.Result = "answered"
	attempt.AnsweredLegID = "leg-agent"
	attempt.Finished = true
	if err := repo.UpsertQueueAttempt(ctx, attempt); err != nil {
		t.Fatal(err)
	}

	// A delayed in-progress update must not overwrite the final result.
	attempt.Result = "in_progress"
	attempt.Finished = false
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
	if got.Result != "answered" || !got.Finished || got.AnsweredLegID != "leg-agent" {
		t.Fatalf("unexpected queue attempt: %+v", got)
	}
	if detail.Call.QueueWaitSeconds != 12 {
		t.Fatalf("call queue wait = %d, want 12", detail.Call.QueueWaitSeconds)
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

func TestCDRLegRecordingIDIsNotOverwrittenBySnapshots(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	repo := st.CDR()
	node := cdrTestNode(t)
	domain := "cdr-test.example.com"
	t.Cleanup(func() { cleanupCDRTest(t, st, node) })

	call := cdr.CallRecord{
		Node:      node,
		CallID:    "record-call",
		Domain:    domain,
		State:     "in_progress",
		StartedAt: time.Unix(1700000000, 0),
	}
	legs := []cdr.LegRecord{{
		Node:        node,
		CallID:      "record-call",
		LegID:       "record-leg",
		Domain:      domain,
		LegRole:     "agent",
		RecordingID: "rec-1",
		State:       "bridged",
	}}
	if err := repo.UpsertCall(ctx, call, legs); err != nil {
		t.Fatal(err)
	}
	if err := repo.UpdateLegRecording(ctx, node, "record-leg", "rec-2"); err != nil {
		t.Fatal(err)
	}
	legs[0].RecordingID = ""
	legs[0].State = "ended"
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
			Call: cdr.CallRecord{Node: node, CallID: "batch-1", Domain: domain, State: "ringing", StartedAt: time.Unix(1700000000, 0)},
			Legs: []cdr.LegRecord{{Node: node, CallID: "batch-1", LegID: "batch-leg-1", Domain: domain, State: "ringing", StartedAt: time.Unix(1700000000, 0)}},
		},
		{
			Call: cdr.CallRecord{Node: node, CallID: "batch-2", Domain: domain, State: "ringing", StartedAt: time.Unix(1700000001, 0)},
			Legs: []cdr.LegRecord{{Node: node, CallID: "batch-2", LegID: "batch-leg-2", Domain: domain, State: "ringing", StartedAt: time.Unix(1700000001, 0)}},
		},
		// Duplicate conflict key: the last snapshot wins and must not make
		// PostgreSQL reject the statement.
		{
			Call: cdr.CallRecord{Node: node, CallID: "batch-1", Domain: domain, State: "ended", StartedAt: time.Unix(1700000000, 0)},
			Legs: []cdr.LegRecord{{Node: node, CallID: "batch-1", LegID: "batch-leg-1", Domain: domain, State: "ended", StartedAt: time.Unix(1700000000, 0)}},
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
		if call.CallID == "batch-1" && call.State != "ended" {
			t.Fatalf("batch-1 state = %q, want ended", call.State)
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
			Node:      node,
			CallID:    "same-call",
			Domain:    domain,
			State:     "ended",
			StartedAt: time.Unix(1700000000, 0),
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
		Node:      node,
		CallID:    "call-1",
		Domain:    domain,
		State:     "ended",
		StartedAt: time.Unix(1700000000, 0),
	}, nil); err != nil {
		t.Fatal(err)
	}

	record := cdr.FlowRecord{
		Domain:      domain,
		Node:        node,
		CallID:      "call-1",
		ExecID:      "exec-1",
		FlowID:      "support",
		FlowVersion: 3,
		FlowNodeID:  "menu",
		Title:       "menu",
		Runnable:    "menu",
		Arguments:   `{"prompt":"welcome"}`,
		Result:      "1",
		StartedAt:   time.Unix(1700000000, 0),
		EndedAt:     time.Unix(1700000001, 0),
	}
	if err := repo.InsertFlow(ctx, record); err != nil {
		t.Fatal(err)
	}
	record.Result = "2"
	record.EndedAt = time.Unix(1700000002, 0)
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
	if detail.Flows[0].Result != "2" || !detail.Flows[0].EndedAt.Equal(time.Unix(1700000002, 0)) {
		t.Fatalf("unexpected flow: %+v", detail.Flows[0])
	}
	if detail.Flows[0].FlowID != "support" || detail.Flows[0].FlowVersion != 3 {
		t.Fatalf("unexpected flow metadata: %+v", detail.Flows[0])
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

func TestCDRFlowRequiresExecID(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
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

func TestCDRStaleListAndMark(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	repo := st.CDR()
	node := cdrTestNode(t)
	domain := "cdr-test.example.com"
	t.Cleanup(func() { cleanupCDRTest(t, st, node) })

	now := time.Now()
	err := repo.UpsertCall(ctx, cdr.CallRecord{
		Node:      node,
		CallID:    "stale-1",
		Domain:    domain,
		State:     "answered",
		StartedAt: now.Add(-2 * time.Hour),
	}, []cdr.LegRecord{{
		Node:      node,
		CallID:    "stale-1",
		LegID:     "stale-leg-1",
		Domain:    domain,
		State:     "answered",
		StartedAt: now.Add(-2*time.Hour + time.Second),
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.UpsertCall(ctx, cdr.CallRecord{
		Node:      node,
		CallID:    "stale-completed",
		Domain:    domain,
		State:     "ended",
		StartedAt: now.Add(-2 * time.Hour),
	}, nil); err != nil {
		t.Fatal(err)
	}

	stale, err := repo.ListStaleCalls(ctx, now.Add(-time.Hour), 10)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, call := range stale {
		if call.CallID == "stale-completed" {
			t.Fatalf("completed call must not be listed as stale: %+v", call)
		}
		if call.CallID == "stale-1" && call.Node == node {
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
	if detail.Call.State != "ended" || detail.Call.EndReason != "interrupted" {
		t.Fatalf("unexpected call: %+v", detail.Call)
	}
	if detail.Call.HangupCause != "stale_cleanup" {
		t.Fatalf("unexpected cause %q", detail.Call.HangupCause)
	}
	if len(detail.Legs) != 1 || detail.Legs[0].State != "ended" || detail.Legs[0].HangupCause != "stale_cleanup" {
		t.Fatalf("unexpected legs: %+v", detail.Legs)
	}
}

func TestCDRConcurrentCallAndQueueAttemptWrites(t *testing.T) {
	if testDriver() != "mysql" {
		t.Skip("MariaDB/MySQL concurrency regression test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	repo := st.CDR()
	node := cdrTestNode(t)
	callID := "call-concurrent"
	domain := "cdr-test.example.com"
	t.Cleanup(func() { cleanupCDRTest(t, st, node) })

	base := cdr.CallRecord{
		Node:      node,
		CallID:    callID,
		Domain:    domain,
		Direction: "inbound",
		Caller:    "1000",
		Callee:    "9999",
		State:     "in_progress",
		StartedAt: time.Now(),
	}
	if err := repo.UpsertCall(ctx, base, nil); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	errs := make(chan error, 100)
	for i := 0; i < 50; i++ {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			call := base
			call.State = "bridged"
			call.AnsweredAt = call.StartedAt.Add(time.Duration(i) * time.Second)
			errs <- repo.UpsertCall(ctx, call, nil)
		}(i)
		go func(i int) {
			defer wg.Done()
			record := cdr.QueueAttemptRecord{
				ID:          fmt.Sprintf("attempt-%d", i),
				Domain:      domain,
				Node:        node,
				CallID:      callID,
				QueueName:   "support",
				EnqueuedAt:  base.StartedAt.Add(-time.Duration(i) * time.Second),
				DequeuedAt:  base.StartedAt,
				WaitSeconds: int64(i),
				Result:      "answered",
				Finished:    true,
			}
			errs <- repo.UpsertQueueAttempt(ctx, record)
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestCDRCallUpsertKeepsQueueWaitSummary(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	repo := st.CDR()
	node := cdrTestNode(t)
	domain := "cdr-test.example.com"
	callID := "queue-wait-call"
	t.Cleanup(func() { cleanupCDRTest(t, st, node) })

	now := time.Now()
	call := cdr.CallRecord{
		Node:      node,
		CallID:    callID,
		Domain:    domain,
		Direction: "inbound",
		Caller:    "1000",
		Callee:    "9999",
		State:     "in_progress",
		StartedAt: now,
	}
	if err := repo.UpsertCall(ctx, call, nil); err != nil {
		t.Fatal(err)
	}
	attempt := cdr.QueueAttemptRecord{
		ID:          "attempt-queue-wait",
		Domain:      domain,
		Node:        node,
		CallID:      callID,
		QueueName:   "support",
		EnqueuedAt:  now.Add(-12 * time.Second),
		DequeuedAt:  now,
		WaitSeconds: 12,
		Result:      "answered",
		Finished:    true,
	}
	if err := repo.UpsertQueueAttempt(ctx, attempt); err != nil {
		t.Fatal(err)
	}
	call.State = "ended"
	call.AnsweredAt = now
	call.HangupAt = now.Add(30 * time.Second)
	call.BillSeconds = 30
	call.AgentTalkSeconds = 30
	if err := repo.UpsertCall(ctx, call, nil); err != nil {
		t.Fatal(err)
	}
	detail, err := repo.GetCall(ctx, domain, node, callID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.Call.QueueWaitSeconds != 12 || detail.Call.LastQueueName != "support" {
		t.Fatalf("unexpected derived queue summary: %+v", detail.Call)
	}
}

func TestCDRFlowBatchInsertAndDedup(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	repo := st.CDR()
	node := cdrTestNode(t)
	domain := "cdr-test.example.com"
	t.Cleanup(func() {
		cleanupCDRTest(t, st, node)
		testExec(t, st, ctx, "DELETE FROM flow_run_steps WHERE node = ?", node)
	})

	if err := repo.UpsertCall(ctx, cdr.CallRecord{
		Node:      node,
		CallID:    "call-batch",
		Domain:    domain,
		State:     "ended",
		StartedAt: time.Unix(1700000000, 0),
	}, nil); err != nil {
		t.Fatal(err)
	}
	records := []cdr.FlowRecord{
		{
			Domain: domain, Node: node, CallID: "call-batch", ExecID: "exec-batch-1",
			FlowID: "support", FlowVersion: 1, FlowNodeID: "menu", Title: "menu",
			Runnable: "menu", Result: "old", StartedAt: time.Unix(1700000000, 0),
			EndedAt: time.Unix(1700000001, 0),
		},
		{
			Domain: domain, Node: node, CallID: "call-batch", ExecID: "exec-batch-2",
			FlowID: "support", FlowVersion: 1, FlowNodeID: "queue", Title: "queue",
			Runnable: "queue", Result: "done", StartedAt: time.Unix(1700000001, 0),
			EndedAt: time.Unix(1700000002, 0),
		},
		{
			Domain: domain, Node: node, CallID: "call-batch", ExecID: "exec-batch-1",
			FlowID: "support", FlowVersion: 1, FlowNodeID: "menu", Title: "menu",
			Runnable: "menu", Result: "new", StartedAt: time.Unix(1700000000, 0),
			EndedAt: time.Unix(1700000003, 0),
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
	if got := byNode["menu"]; got.Result != "new" {
		t.Fatalf("duplicate exec_id result = %+v, want latest record", got)
	}
	if got := byNode["queue"]; got.Result != "done" {
		t.Fatalf("second exec_id = %+v, want done", got)
	}
}
