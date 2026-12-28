package store

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/acd"
	"github.com/sjlit/opencc/internal/cdr"
)

// TestDispositions covers outcome code CRUD and the dispositions agents file
// for calls, including their appearance in CDR queries.
func TestDispositions(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	const domain = "example.com"
	ensureTestDomain(t, st, domain)
	repo := st.Dispositions()

	suffix := time.Now().UnixNano()
	queue := fmt.Sprintf("disp-queue-%d", suffix)
	if err := st.Queues().CreateQueue(ctx, acd.QueueDefinition{Domain: domain, Name: queue, Enabled: true}); err != nil {
		t.Fatalf("create queue: %v", err)
	}
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		testExec(t, st, cleanupCtx, "DELETE FROM call_dispositions WHERE domain = ?", domain)
		testExec(t, st, cleanupCtx, "DELETE FROM disposition_codes WHERE domain = ?", domain)
		testExec(t, st, cleanupCtx, "DELETE FROM queue_members WHERE domain = ?", domain)
		testExec(t, st, cleanupCtx, "DELETE FROM queues WHERE domain = ? AND name = ?", domain, queue)
	})

	global, err := repo.CreateDispositionCode(ctx, DispositionCode{Domain: domain, Code: "sold", Label: "已成交", Enabled: true, Sort: 1})
	if err != nil {
		t.Fatalf("create global code: %v", err)
	}
	scoped, err := repo.CreateDispositionCode(ctx, DispositionCode{
		Domain: domain, QueueName: queue, Code: "callback", Label: "待回访", RequireNote: true, Enabled: true, Sort: 2,
	})
	if err != nil {
		t.Fatalf("create queue code: %v", err)
	}
	if _, err := repo.CreateDispositionCode(ctx, DispositionCode{Domain: domain, Code: "sold", Label: "重复"}); !errors.Is(err, ErrDispositionCodeExists) {
		t.Fatalf("duplicate code error = %v, want ErrDispositionCodeExists", err)
	}
	if _, err := repo.CreateDispositionCode(ctx, DispositionCode{
		Domain: domain, QueueName: "disp-missing-queue", Code: "x", Label: "x",
	}); !errors.Is(err, acd.ErrQueueNotFound) {
		t.Fatalf("unknown queue error = %v, want acd.ErrQueueNotFound", err)
	}
	if _, err := repo.CreateDispositionCode(ctx, DispositionCode{Domain: domain, Code: "Bad Code", Label: "x"}); !errors.Is(err, ErrDispositionCodeInvalid) {
		t.Fatalf("invalid code error = %v, want ErrDispositionCodeInvalid", err)
	}

	// A queue sees its own codes plus the domain-wide ones; a disabled code is
	// hidden from the agent-facing lookup.
	codes, err := repo.ListDispositionCodes(ctx, DispositionCodeFilter{Domain: domain, QueueName: queue, EnabledOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(codes) != 2 || codes[0].Code != "sold" || codes[1].Code != "callback" {
		t.Fatalf("queue codes = %+v, want sold then callback", codes)
	}
	stale := *scoped
	scoped.Label = "需要回访"
	scoped.Enabled = false
	if err := repo.UpdateDispositionCode(ctx, *scoped); err != nil {
		t.Fatalf("update code: %v", err)
	}
	if err := repo.UpdateDispositionCode(ctx, stale); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("stale update error = %v, want ErrRevisionConflict", err)
	}
	codes, err = repo.ListDispositionCodes(ctx, DispositionCodeFilter{Domain: domain, QueueName: queue, EnabledOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(codes) != 1 || codes[0].Code != "sold" {
		t.Fatalf("enabled queue codes = %+v, want only sold", codes)
	}

	callID := fmt.Sprintf("disp-call-%d", suffix)
	first, err := repo.UpsertCallDisposition(ctx, CallDisposition{
		Domain: domain, Node: "fs-test", CallID: callID, UserID: 7, QueueName: queue, Code: "callback", Label: "需要回访", Note: "first",
	})
	if err != nil {
		t.Fatalf("file disposition: %v", err)
	}
	second, err := repo.UpsertCallDisposition(ctx, CallDisposition{
		Domain: domain, Node: "fs-test", CallID: callID, UserID: 7, QueueName: queue, Code: "callback", Label: "需要回访", Note: "second",
	})
	if err != nil {
		t.Fatalf("refile disposition: %v", err)
	}
	if second.ID != first.ID || second.Note != "second" {
		t.Fatalf("refile = %+v, want same row %d with updated note", second, first.ID)
	}
	if _, err := repo.GetCallDisposition(ctx, domain, "fs-test", "disp-call-missing"); !errors.Is(err, ErrDispositionNotFound) {
		t.Fatalf("missing disposition error = %v, want ErrDispositionNotFound", err)
	}
	if _, err := repo.UpsertCallDisposition(ctx, CallDisposition{Domain: domain, Node: "fs-test"}); !errors.Is(err, ErrDispositionInvalid) {
		t.Fatalf("incomplete disposition error = %v, want ErrDispositionInvalid", err)
	}

	now := time.Now()
	if err := st.CDR().AppendFinalCall(ctx, cdr.Record{
		Call: cdr.CallRecord{
			Node: "fs-test", CallID: callID, Domain: domain, Direction: "inbound",
			Caller: "1000", Callee: "2000", State: "ended", StartedAt: now, HangupAt: now.Add(time.Minute),
		},
		Legs: []cdr.LegRecord{{
			Node: "fs-test", CallID: callID, LegID: callID + "-leg", Direction: "inbound",
			State: "ended", StartedAt: now, HangupAt: now.Add(time.Minute),
		}},
		Final: true, FinalizedAt: now.Add(time.Minute),
	}); err != nil {
		t.Fatalf("write cdr: %v", err)
	}
	// Same call_id on another node without a disposition must not match the
	// disposition filter of the fs-test call.
	if err := st.CDR().AppendFinalCall(ctx, cdr.Record{
		Call: cdr.CallRecord{
			Node: "fs-other", CallID: callID, Domain: domain, Direction: "inbound",
			Caller: "1000", Callee: "2000", State: "ended", StartedAt: now, HangupAt: now.Add(time.Minute),
		},
		Legs: []cdr.LegRecord{{
			Node: "fs-other", CallID: callID, LegID: callID + "-leg-other", Direction: "inbound",
			State: "ended", StartedAt: now, HangupAt: now.Add(time.Minute),
		}},
		Final: true, FinalizedAt: now.Add(time.Minute),
	}); err != nil {
		t.Fatalf("write other-node cdr: %v", err)
	}
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		testExec(t, st, cleanupCtx, "DELETE FROM cdr_legs WHERE node = ? AND call_id = ?", "fs-test", callID)
		testExec(t, st, cleanupCtx, "DELETE FROM cdr_calls WHERE node = ? AND call_id = ?", "fs-test", callID)
		testExec(t, st, cleanupCtx, "DELETE FROM cdr_legs WHERE node = ? AND call_id = ?", "fs-other", callID)
		testExec(t, st, cleanupCtx, "DELETE FROM cdr_calls WHERE node = ? AND call_id = ?", "fs-other", callID)
	})

	window := CDRCallFilter{
		Domain: domain, DispositionCode: "callback",
		From: now.Add(-time.Hour), To: now.Add(time.Hour), Limit: 500,
	}
	matching, total, err := st.CDR().ListCalls(ctx, window)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, call := range matching {
		if call.CallID == callID && call.Node == "fs-other" {
			t.Fatalf("other node call %s matched fs-test disposition filter", callID)
		}
		if call.CallID == callID {
			found = true
			if call.Disposition == nil || call.Disposition.Code != "callback" || call.Disposition.Note != "second" {
				t.Fatalf("list disposition = %+v", call.Disposition)
			}
		}
	}
	if !found || total == 0 {
		t.Fatalf("call %s missing from disposition filter results (total=%d)", callID, total)
	}
	window.DispositionCode = "sold"
	excluded, _, err := st.CDR().ListCalls(ctx, window)
	if err != nil {
		t.Fatal(err)
	}
	for _, call := range excluded {
		if call.CallID == callID {
			t.Fatalf("call %s matched disposition sold", callID)
		}
	}
	detail, err := st.CDR().GetCall(ctx, domain, "fs-test", callID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.Call.Disposition == nil || detail.Call.Disposition.Label != "需要回访" {
		t.Fatalf("detail disposition = %+v", detail.Call.Disposition)
	}

	if err := repo.DeleteDispositionCode(ctx, domain, global.ID); err != nil {
		t.Fatalf("delete code: %v", err)
	}
	if err := repo.DeleteDispositionCode(ctx, domain, global.ID); !errors.Is(err, ErrDispositionCodeNotFound) {
		t.Fatalf("second delete error = %v, want ErrDispositionCodeNotFound", err)
	}
	// The filed disposition outlives its code.
	kept, err := repo.GetCallDisposition(ctx, domain, "fs-test", callID)
	if err != nil || kept.Code != "callback" {
		t.Fatalf("disposition after code delete = %+v, %v", kept, err)
	}
}
