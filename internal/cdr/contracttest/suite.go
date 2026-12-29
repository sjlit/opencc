// Package contracttest contains the shared CDR backend contract suite. It only
// depends on CDR models and query/report interfaces so the same cases can run
// against SQL and ClickHouse adapters.
package contracttest

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/cdr"
	cdrquery "github.com/sjlit/opencc/internal/cdr/query"
	"github.com/sjlit/opencc/internal/reports/facts"
)

// Backend is the shared CDR surface exercised by the contract suite.
type Backend interface {
	AppendFinalCall(ctx context.Context, record cdr.Record) error
	AppendFinalCalls(ctx context.Context, records []cdr.Record) error
	AppendFinalQueueAttempt(ctx context.Context, record cdr.QueueAttemptRecord) error
	AppendFinalQueueAttempts(ctx context.Context, records []cdr.QueueAttemptRecord) error
	InsertFlow(ctx context.Context, record cdr.FlowRecord) error
	InsertFlows(ctx context.Context, records []cdr.FlowRecord) error
	ListCalls(ctx context.Context, filter cdrquery.CDRCallFilter) ([]cdrquery.CDRCall, int64, error)
	GetCall(ctx context.Context, domain, node, callID string) (*cdrquery.CDRCallDetail, error)
	ListQueueAttempts(ctx context.Context, filter cdrquery.CDRQueueAttemptFilter) ([]cdrquery.CDRQueueAttempt, int64, error)
	ForEachCallRow(ctx context.Context, domain string, from, to time.Time, fn func(facts.CallRow) error) error
	ForEachQueueAttemptRow(ctx context.Context, domain string, from, to time.Time, queueName string, fn func(facts.QueueAttemptRow) error) error
	ForEachAgentLegRow(ctx context.Context, domain string, from, to time.Time, userID uint64, fn func(facts.AgentLegRow) error) error
	BootstrapEarliest(ctx context.Context, kind, domain string, now time.Time) (time.Time, bool, error)
	AggregateCallRollup(ctx context.Context, domain string, from, to time.Time) ([]cdrquery.CallRollupAggregate, error)
	AggregateQueueRollup(ctx context.Context, domain string, from, to time.Time) ([]cdrquery.QueueRollupAggregate, error)
	AggregateAgentActivity(ctx context.Context, domain string, from, to time.Time) ([]cdrquery.AgentActivityAggregate, map[uint64]int64, error)
	UpsertCallAnnotation(ctx context.Context, disposition cdrquery.CallDisposition) error
}

// Options configures backend-specific test hooks.
type Options struct {
	// Cleanup removes all contract data for one domain and node list.
	Cleanup func(t *testing.T, domain string, nodes []string)
	// SetDisposition inserts/updates the call disposition through the primary
	// store and (for projecting backends) projects it into the fact backend.
	SetDisposition func(ctx context.Context, disposition cdrquery.CallDisposition) error
}

func fail(t *testing.T, format string, args ...any) {
	t.Helper()
	t.Fatalf(format, args...)
}

// Run executes the shared CDR backend contract against backend.
func Run(t *testing.T, backend Backend, opts Options) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	now := time.Now()
	suffix := now.UnixNano()
	monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.Local)
	started := monthStart.Add(-30 * time.Second) // previous month
	enqueued := monthStart.Add(10 * time.Second)
	answered := monthStart.Add(15 * time.Second)
	finalized := monthStart.Add(2 * time.Minute)

	node := fmt.Sprintf("contract-node-%d", suffix)
	otherNode := fmt.Sprintf("contract-node-b-%d", suffix)
	domain := fmt.Sprintf("contract-%d.example.com", suffix)
	if opts.Cleanup != nil {
		t.Cleanup(func() { opts.Cleanup(t, domain, []string{node, otherNode}) })
	}
	callID := "contract-call"
	legID := callID + "-agent"
	attemptID := "contract-attempt"
	runID := "contract-run"
	execID := "contract-exec"

	record := cdr.Record{
		Call: cdr.CallRecord{
			Node: node, CallID: callID, Domain: domain,
			Direction: "inbound", Caller: "1000", Callee: "9999",
			CallerDeviceNumber: "2000", LastAgentUserID: 77,
			LastAgentUsername: "agent", LastAgentDeviceNumber: "1001",
			State: "ended", EndReason: "normal", StartedAt: started,
			AnsweredAt: answered, FirstAgentAnsweredAt: answered, HangupAt: finalized,
			BillSeconds: 25, AgentTalkSeconds: 20, HangupCause: "NORMAL_CLEARING",
		},
		Legs: []cdr.LegRecord{{
			Node: node, CallID: callID, LegID: legID, Domain: domain,
			DeviceNumber: "1001", UserID: 77, LegRole: "agent",
			Direction: "outbound", State: "ended", QueueAttemptID: attemptID,
			QueueName: "support", RecordingID: "rec-1", Primary: true,
			StartedAt: answered, AnsweredAt: answered, BridgedAt: answered,
			HangupAt: finalized, BillSeconds: 25, HangupCause: "NORMAL_CLEARING",
		}},
		Final: true, FinalizedAt: finalized,
	}

	// Empty batches are no-ops.
	if err := backend.AppendFinalCalls(ctx, nil); err != nil {
		fail(t, "empty call batch: %v", err)
	}
	if err := backend.AppendFinalQueueAttempts(ctx, nil); err != nil {
		fail(t, "empty queue batch: %v", err)
	}
	if err := backend.InsertFlows(ctx, nil); err != nil {
		fail(t, "empty flow batch: %v", err)
	}

	// Final call and identical duplicate are idempotent.
	if err := backend.AppendFinalCall(ctx, record); err != nil {
		fail(t, "append final call: %v", err)
	}
	if err := backend.AppendFinalCall(ctx, record); err != nil {
		fail(t, "duplicate final call: %v", err)
	}

	// A conflicting delivery with the same timestamp must not overwrite the
	// first terminal fact (first-write-wins), including its legs.
	conflict := record
	conflict.Call.Caller = "1000-conflict"
	conflict.Call.BillSeconds = 99
	conflict.Legs = append([]cdr.LegRecord(nil), record.Legs...)
	conflict.Legs[0].DeviceNumber = "9999"
	if err := backend.AppendFinalCall(ctx, conflict); err != nil {
		fail(t, "conflicting final call: %v", err)
	}

	// Interrupted recovery record must not supersede a real terminal fact.
	progress := record
	progress.Final = false
	progress.Call.State = "active"
	interrupted := cdr.InterruptedRecord(progress, finalized.Add(time.Hour), cdr.CauseProcessRestart)
	if err := backend.AppendFinalCall(ctx, interrupted); err != nil {
		fail(t, "append interrupted call: %v", err)
	}

	// Queue attempt and flow step occur after midnight in the next month but
	// stay attached to the call's previous-month partition.
	attempt := cdr.QueueAttemptRecord{
		ID: attemptID, Domain: domain, Node: node, CallID: callID,
		QueueName: "support", CallStartedAt: started, EnqueuedAt: enqueued,
		DequeuedAt: enqueued.Add(10 * time.Second), WaitSeconds: 10,
		MaxWaitSeconds: 60, ServiceLevelTargetSeconds: 20,
		Result: "answered", AnsweredLegID: legID,
		AnsweredDeviceNumber: "1001", AnsweredUserID: 77,
		Finished: true, FinalizedAt: enqueued.Add(10 * time.Second),
	}
	if err := backend.AppendFinalQueueAttempt(ctx, attempt); err != nil {
		fail(t, "append queue attempt: %v", err)
	}
	if err := backend.AppendFinalQueueAttempt(ctx, attempt); err != nil {
		fail(t, "duplicate queue attempt: %v", err)
	}
	attemptConflict := attempt
	attemptConflict.Result = "abandoned"
	attemptConflict.WaitSeconds = 99
	if err := backend.AppendFinalQueueAttempt(ctx, attemptConflict); err != nil {
		fail(t, "conflicting queue attempt: %v", err)
	}
	flowRecord := cdr.FlowRecord{
		Domain: domain, CallStartedAt: started, Node: node, CallID: callID,
		ExecID: execID, RunID: runID, Seq: 1, FlowID: "default", FlowVersion: 1,
		FlowNodeID: "menu", Title: "menu", Runnable: "menu",
		Arguments: `{"k":"v"}`, Result: "ok", StartedAt: enqueued, EndedAt: enqueued.Add(time.Second),
	}
	if err := backend.InsertFlow(ctx, flowRecord); err != nil {
		fail(t, "insert flow: %v", err)
	}
	if err := backend.InsertFlow(ctx, flowRecord); err != nil {
		fail(t, "duplicate flow: %v", err)
	}
	flowConflict := flowRecord
	flowConflict.Result = "failed"
	if err := backend.InsertFlow(ctx, flowConflict); err != nil {
		fail(t, "conflicting flow: %v", err)
	}

	detail, err := backend.GetCall(ctx, domain, node, callID)
	if err != nil {
		fail(t, "get call: %v", err)
	}
	if detail.Call.EndReason != "normal" || detail.Call.BillSeconds != 25 || detail.Call.Caller != "1000" {
		fail(t, "final fact was overwritten: %+v", detail.Call)
	}
	if len(detail.Legs) != 1 || detail.Legs[0].LegID != legID || detail.Legs[0].RecordingID != "rec-1" || detail.Legs[0].DeviceNumber != "1001" {
		fail(t, "legs = %+v", detail.Legs)
	}
	if len(detail.QueueAttempts) != 1 || detail.QueueAttempts[0].ID != attemptID ||
		detail.QueueAttempts[0].WaitSeconds != 10 || detail.QueueAttempts[0].Result != "answered" {
		fail(t, "cross-month queue attempts = %+v", detail.QueueAttempts)
	}
	if len(detail.Flows) != 1 || detail.Flows[0].RunID != runID || detail.Flows[0].Result != "ok" {
		fail(t, "cross-month flows = %+v", detail.Flows)
	}

	calls, total, err := backend.ListCalls(ctx, cdrquery.CDRCallFilter{
		Domain: domain, Node: node, Caller: "1000", Direction: "inbound", State: "ended", Limit: 10,
	})
	if err != nil {
		fail(t, "list calls: %v", err)
	}
	if total != 1 || len(calls) != 1 || calls[0].CallID != callID {
		fail(t, "list calls total=%d calls=%+v", total, calls)
	}
	if calls[0].QueueWaitSeconds != 10 || calls[0].LastQueueName != "support" {
		fail(t, "list call queue summary: %+v", calls[0])
	}
	if got, gotTotal, err := backend.ListCalls(ctx, cdrquery.CDRCallFilter{Domain: domain, Caller: "missing"}); err != nil || gotTotal != 0 || len(got) != 0 {
		fail(t, "missing filter calls=%+v total=%d err=%v", got, gotTotal, err)
	}
	if got, gotTotal, err := backend.ListCalls(ctx, cdrquery.CDRCallFilter{Domain: domain, Limit: 1, Offset: 5}); err != nil || gotTotal != 1 || len(got) != 0 {
		fail(t, "pagination calls=%+v total=%d err=%v", got, gotTotal, err)
	}

	attempts, attemptTotal, err := backend.ListQueueAttempts(ctx, cdrquery.CDRQueueAttemptFilter{
		Domain: domain, Node: node, QueueName: "support", Result: "answered", Limit: 10,
	})
	if err != nil {
		fail(t, "list queue attempts: %v", err)
	}
	if attemptTotal != 1 || len(attempts) != 1 || attempts[0].ID != attemptID {
		fail(t, "queue attempts total=%d attempts=%+v", attemptTotal, attempts)
	}

	if _, err := backend.GetCall(ctx, domain, node, "missing"); !errors.Is(err, cdrquery.ErrCDRNotFound) {
		fail(t, "missing call err=%v, want ErrCDRNotFound", err)
	}

	// Ambiguous call across nodes.
	ambigDomain := fmt.Sprintf("contract-ambig-%d.example.com", suffix)
	if opts.Cleanup != nil {
		t.Cleanup(func() { opts.Cleanup(t, ambigDomain, []string{node, otherNode}) })
	}
	for _, n := range []string{node, otherNode} {
		rec := record
		rec.Call.Node = n
		rec.Call.CallID = "ambig-call"
		rec.Call.Domain = ambigDomain
		rec.Legs = nil
		if err := backend.AppendFinalCall(ctx, rec); err != nil {
			fail(t, "append ambiguous call %s: %v", n, err)
		}
	}
	if _, err := backend.GetCall(ctx, ambigDomain, "", "ambig-call"); !errors.Is(err, cdrquery.ErrCDRAmbiguous) {
		fail(t, "ambiguous call err=%v, want ErrCDRAmbiguous", err)
	}
	if got, err := backend.GetCall(ctx, ambigDomain, node, "ambig-call"); err != nil || got.Call.Node != node {
		fail(t, "node-specific call got=%+v err=%v", got, err)
	}

	// Optional annotation coverage: primary disposition + projected annotation.
	if opts.SetDisposition != nil {
		disposition := cdrquery.CallDisposition{
			Domain: domain, Node: node, CallID: callID, UserID: 77,
			QueueName: "support", Code: "resolved", Label: "Resolved",
			Note: "done", UpdatedAt: time.Now(),
		}
		if err := opts.SetDisposition(ctx, disposition); err != nil {
			fail(t, "set disposition: %v", err)
		}
		detail, err := backend.GetCall(ctx, domain, node, callID)
		if err != nil {
			fail(t, "get annotated call: %v", err)
		}
		if detail.Call.Disposition == nil || detail.Call.Disposition.Code != "resolved" {
			fail(t, "annotation missing from detail: %+v", detail.Call.Disposition)
		}
		filtered, filteredTotal, err := backend.ListCalls(ctx, cdrquery.CDRCallFilter{
			Domain: domain, DispositionCode: "resolved", Limit: 10,
		})
		if err != nil {
			fail(t, "list calls by disposition: %v", err)
		}
		if filteredTotal != 1 || len(filtered) != 1 || filtered[0].CallID != callID {
			fail(t, "disposition filter total=%d calls=%+v", filteredTotal, filtered)
		}
	}

	// Report source rows and aggregates.
	from := started.Add(-time.Minute)
	to := monthStart.Add(time.Hour)
	callRows := 0
	if err := backend.ForEachCallRow(ctx, domain, from, to, func(row facts.CallRow) error {
		callRows++
		if row.Direction != "inbound" || row.BillSeconds != 25 {
			return fmt.Errorf("unexpected call row: %+v", row)
		}
		return nil
	}); err != nil {
		fail(t, "for each call row: %v", err)
	}
	if callRows != 1 {
		fail(t, "call rows=%d, want 1", callRows)
	}
	queueRows := 0
	if err := backend.ForEachQueueAttemptRow(ctx, domain, from, to, "support", func(row facts.QueueAttemptRow) error {
		queueRows++
		if row.Result != "answered" || row.WaitSeconds != 10 {
			return fmt.Errorf("unexpected queue row: %+v", row)
		}
		return nil
	}); err != nil {
		fail(t, "for each queue row: %v", err)
	}
	if queueRows != 1 {
		fail(t, "queue rows=%d, want 1", queueRows)
	}
	agentRows := 0
	if err := backend.ForEachAgentLegRow(ctx, domain, from, to, 77, func(row facts.AgentLegRow) error {
		agentRows++
		if row.CallID != callID || row.DeviceNumber != "1001" {
			return fmt.Errorf("unexpected agent row: %+v", row)
		}
		return nil
	}); err != nil {
		fail(t, "for each agent row: %v", err)
	}
	if agentRows != 1 {
		fail(t, "agent rows=%d, want 1", agentRows)
	}

	for _, kind := range []string{facts.RollupKindCalls, facts.RollupKindQueues, facts.RollupKindAgentActivity} {
		earliest, ok, err := backend.BootstrapEarliest(ctx, kind, domain, now)
		if err != nil {
			fail(t, "bootstrap earliest %s: %v", kind, err)
		}
		if !ok || earliest.IsZero() {
			fail(t, "bootstrap earliest %s missing", kind)
		}
	}

	callAgg, err := backend.AggregateCallRollup(ctx, domain, from, to)
	if err != nil {
		fail(t, "aggregate calls: %v", err)
	}
	if len(callAgg) != 1 || callAgg[0].Direction != "inbound" || callAgg[0].Total != 1 || callAgg[0].Answered != 1 || callAgg[0].BillSeconds != 25 {
		fail(t, "call rollup = %+v", callAgg)
	}
	queueAgg, err := backend.AggregateQueueRollup(ctx, domain, from, to)
	if err != nil {
		fail(t, "aggregate queues: %v", err)
	}
	if len(queueAgg) != 1 || queueAgg[0].QueueName != "support" || queueAgg[0].Result != "answered" ||
		queueAgg[0].Count != 1 || queueAgg[0].WaitSumSeconds != 10 || queueAgg[0].AnsweredWithinTarget != 1 || queueAgg[0].MaxWaitSeconds != 10 {
		fail(t, "queue rollup = %+v", queueAgg)
	}
	agentAgg, _, err := backend.AggregateAgentActivity(ctx, domain, from, to)
	if err != nil {
		fail(t, "aggregate agent activity: %v", err)
	}
	if len(agentAgg) != 1 || agentAgg[0].UserID != 77 || agentAgg[0].Answered != 1 || agentAgg[0].TalkSeconds != 25 {
		fail(t, "agent activity = %+v", agentAgg)
	}

	// Batch write in an isolated domain/node.
	batchDomain := fmt.Sprintf("contract-batch-%d.example.com", suffix)
	if opts.Cleanup != nil {
		t.Cleanup(func() { opts.Cleanup(t, batchDomain, []string{node}) })
	}
	batchNode := fmt.Sprintf("contract-batch-node-%d", suffix)
	if opts.Cleanup != nil {
		t.Cleanup(func() { opts.Cleanup(t, batchDomain, []string{batchNode}) })
	}
	batch := make([]cdr.Record, 0, 2)
	for i := 0; i < 2; i++ {
		rec := record
		rec.Call.Node = batchNode
		rec.Call.Domain = batchDomain
		rec.Call.CallID = fmt.Sprintf("batch-%d", i)
		rec.Call.StartedAt = now.Add(-time.Duration(i+1) * time.Hour)
		rec.Legs = nil
		rec.FinalizedAt = now
		batch = append(batch, rec)
	}
	if err := backend.AppendFinalCalls(ctx, batch); err != nil {
		fail(t, "append call batch: %v", err)
	}
	_, batchTotal, err := backend.ListCalls(ctx, cdrquery.CDRCallFilter{Domain: batchDomain, Node: batchNode, Limit: 10})
	if err != nil || batchTotal != 2 {
		fail(t, "batch list total=%d err=%v", batchTotal, err)
	}
}
