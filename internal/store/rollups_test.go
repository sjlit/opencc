package store

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/cdr"
	"github.com/sjlit/opencc/internal/reports"
	"github.com/sjlit/opencc/internal/store/model"
	"github.com/sjlit/opencc/internal/timebase"
)

func cleanupReportTest(t *testing.T, st *Store, ctx context.Context, domain, node string) {
	t.Helper()
	for _, table := range []string{
		"report_agent_activity_rollups", "report_agent_state_rollups",
		"report_queue_rollups", "report_call_rollups",
		"report_buckets", "report_watermarks", "report_answered_calls",
	} {
		testExec(t, st, ctx, "DELETE FROM "+table+" WHERE domain = ?", domain)
	}
	cleanupCDRTest(t, st, node)
	_ = st.GORM().WithContext(ctx).Where("domain = ?", domain).Delete(&model.AgentStateInterval{}).Error
	testExec(t, st, ctx, "DELETE FROM roles WHERE domain = ?", domain)
	testExec(t, st, ctx, "DELETE FROM domains WHERE name = ?", domain)
}

func TestReportBucketsRebuildAndDirtyLifecycle(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	domain := fmt.Sprintf("rb%d.example.com", time.Now().UnixNano()%1_000_000_000)
	ensureTestDomain(t, st, domain)
	node := "rn-" + domain
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		cleanupReportTest(t, st, cleanupCtx, domain, node)
	})

	now := timebase.Now()
	closed := timebase.StartOfHour(now)
	bucket1 := timebase.StartOfHour(closed.Add(-3 * time.Hour))
	bucket2 := timebase.NextHour(bucket1)
	answerAt := bucket1.Add(2 * time.Second)
	hangupAt := bucket1.Add(2 * time.Minute)

	if err := st.CDR().UpsertCalls(ctx, []cdr.Record{{
		Call: cdr.CallRecord{
			Node: node, CallID: "c1", Domain: domain, Direction: "inbound",
			Caller: "1000", Callee: "2000", State: "ended", EndReason: "normal",
			StartedAt: bucket1.Add(10 * time.Second), AnsweredAt: answerAt,
			FirstAgentAnsweredAt: answerAt, HangupAt: hangupAt,
			BillSeconds: 120, AgentTalkSeconds: 100,
		},
		Legs: []cdr.LegRecord{{
			Node: node, CallID: "c1", LegID: "l1", Domain: domain,
			DeviceNumber: "1001", UserID: 7, LegRole: "agent", Direction: "outbound",
			State: "ended", QueueName: "sales", StartedAt: bucket1.Add(time.Minute),
			AnsweredAt: answerAt, HangupAt: hangupAt, BillSeconds: 60,
		}},
		Final: true,
	}}); err != nil {
		t.Fatal(err)
	}
	if err := st.CDR().UpsertQueueAttempts(ctx, []cdr.QueueAttemptRecord{{
		ID: "a1", Domain: domain, Node: node, CallID: "c1", QueueName: "sales",
		EnqueuedAt: bucket1.Add(time.Minute), DequeuedAt: hangupAt, WaitSeconds: 5,
		MaxWaitSeconds: 30, ServiceLevelTargetSeconds: 10, Result: "answered",
		AnsweredLegID: "l1", AnsweredDeviceNumber: "1001", AnsweredUserID: 7,
		Finished: true,
	}}); err != nil {
		t.Fatal(err)
	}
	stateEnd := bucket1.Add(15 * time.Minute)
	if _, err := st.Reports().CreateInterval(ctx, reports.StateInterval{
		Domain: domain, UserID: 7, DeviceNumber: "1001", State: reports.StateIdle,
		StartedAt: bucket1.Add(5 * time.Minute), EndedAt: stateEnd,
		LastSeenAt: stateEnd, DurationSeconds: 600, EndReason: "transition",
	}); err != nil {
		t.Fatal(err)
	}

	repo := st.Reports()
	if err := repo.EnsureReportBuckets(ctx, []string{domain}, now); err != nil {
		t.Fatal(err)
	}
	worker := "test-worker"
	processed := 0
	for {
		tasks, err := repo.ClaimRollupBuckets(ctx, worker, now, 100)
		if err != nil {
			t.Fatal(err)
		}
		if len(tasks) == 0 {
			break
		}
		for _, task := range tasks {
			if err := repo.RebuildRollupBucket(ctx, task, closed); err != nil {
				t.Fatalf("rebuild %+v: %v", task, err)
			}
			processed++
		}
		if processed > 500 {
			t.Fatal("too many report buckets claimed")
		}
	}

	window, err := repo.ReportWindow(ctx, reports.RollupKindCalls, domain, now)
	if err != nil {
		t.Fatal(err)
	}
	if !window.DataUntil.Equal(closed) {
		t.Fatalf("calls data_until = %s, want %s", timebase.Format(window.DataUntil), timebase.Format(closed))
	}
	if !window.StartAt.Equal(bucket1) {
		t.Fatalf("calls start_at = %s, want backfilled %s", timebase.Format(window.StartAt), timebase.Format(bucket1))
	}
	if pending, err := repo.PendingBuckets(ctx, reports.RollupKindCalls, domain, bucket1, bucket2.Add(time.Hour)); err != nil || len(pending) != 0 {
		t.Fatalf("pending = %v, err=%v", pending, err)
	}

	var callTotal, queueAnswered, answeredCalls int64
	var stateMillis int64
	if err := repo.ForEachCallRollup(ctx, domain, bucket1, bucket2, "", func(row reports.CallRollupRow) error {
		callTotal += row.Total
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := repo.ForEachQueueRollup(ctx, domain, bucket1, bucket2, "", func(row reports.QueueRollupRow) error {
		queueAnswered += row.AnsweredCount
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := repo.ForEachAgentStateRollup(ctx, domain, 7, bucket1, bucket2, func(row reports.AgentStateRollupRow) error {
		stateMillis += row.DurationMillis
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := repo.ForEachAgentActivityRollup(ctx, domain, 7, bucket1, bucket2, func(row reports.AgentActivityRollupRow) error {
		answeredCalls += row.AnsweredCalls
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if callTotal != 1 || queueAnswered != 1 || answeredCalls != 1 || stateMillis != 10*60*1000 {
		t.Fatalf("rollups call=%d queue=%d answeredCalls=%d stateMillis=%d", callTotal, queueAnswered, answeredCalls, stateMillis)
	}

	// A late final snapshot for the same closed bucket must mark it dirty and
	// the pending-bucket query must report it until rebuilt.
	if err := st.CDR().UpsertCalls(ctx, []cdr.Record{{
		Call: cdr.CallRecord{
			Node: node, CallID: "c2", Domain: domain, Direction: "outbound",
			Caller: "2000", Callee: "3000", State: "ended",
			StartedAt: bucket1.Add(30 * time.Second), HangupAt: bucket1.Add(time.Minute),
		},
		Final: true,
	}}); err != nil {
		t.Fatal(err)
	}
	pending, err := repo.PendingBuckets(ctx, reports.RollupKindCalls, domain, bucket1, bucket2)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 || !pending[0].Equal(bucket1) {
		t.Fatalf("pending after late final = %v, want [%s]", pending, timebase.Format(bucket1))
	}
	tasks, err := repo.ClaimRollupBuckets(ctx, worker, timebase.Now(), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) == 0 {
		t.Fatal("dirty bucket was not claimed")
	}
	for _, task := range tasks {
		if err := repo.RebuildRollupBucket(ctx, task, closed); err != nil {
			t.Fatal(err)
		}
	}
	pending, _ = repo.PendingBuckets(ctx, reports.RollupKindCalls, domain, bucket1, bucket2)
	if len(pending) != 0 {
		t.Fatalf("pending after rebuild = %v", pending)
	}
}

func TestReportDirtyMarkerStartsDirtyRevision(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	domain := fmt.Sprintf("rd%d.example.com", time.Now().UnixNano()%1_000_000_000)
	ensureTestDomain(t, st, domain)
	node := "rd-" + domain
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		cleanupReportTest(t, st, cleanupCtx, domain, node)
	})

	bucket := timebase.StartOfHour(timebase.Now())
	upsert := func(callID string) {
		t.Helper()
		if err := st.CDR().UpsertCalls(ctx, []cdr.Record{{
			Call: cdr.CallRecord{
				Node: node, CallID: callID, Domain: domain, Direction: "inbound",
				State: "ended", StartedAt: bucket.Add(time.Minute),
				HangupAt: bucket.Add(2 * time.Minute),
			},
			Final: true,
		}}); err != nil {
			t.Fatal(err)
		}
	}
	load := func() model.ReportBucket {
		t.Helper()
		var row model.ReportBucket
		if err := st.GORM().WithContext(ctx).
			Where("kind = ? AND domain = ? AND bucket_start = ?", model.ReportKindCalls, domain, bucket).
			First(&row).Error; err != nil {
			t.Fatal(err)
		}
		return row
	}

	upsert("rd-1")
	row := load()
	if row.Status != reportBucketDirty || row.Revision != 1 || row.BuiltRevision != 0 {
		t.Fatalf("first fact marker = status:%s revision:%d built:%d, want dirty/1/0",
			row.Status, row.Revision, row.BuiltRevision)
	}
	upsert("rd-2")
	row = load()
	if row.Status != reportBucketDirty || row.Revision != 2 || row.BuiltRevision != 0 {
		t.Fatalf("second fact marker = status:%s revision:%d built:%d, want dirty/2/0",
			row.Status, row.Revision, row.BuiltRevision)
	}
}

func TestReportBucketClaimLeaseAndOwnerGuard(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	domain := fmt.Sprintf("rl%d.example.com", time.Now().UnixNano()%1_000_000_000)
	ensureTestDomain(t, st, domain)
	node := "rl-" + domain
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		cleanupReportTest(t, st, cleanupCtx, domain, node)
	})

	now := timebase.Now()
	closed := timebase.StartOfHour(now)
	bucket := closed.Add(-time.Hour)
	if err := st.CDR().UpsertCalls(ctx, []cdr.Record{{
		Call: cdr.CallRecord{
			Node: node, CallID: "lease-1", Domain: domain, Direction: "inbound",
			State: "ended", StartedAt: bucket.Add(time.Minute),
			HangupAt: bucket.Add(2 * time.Minute),
		},
		Final: true,
	}}); err != nil {
		t.Fatal(err)
	}
	repo := st.Reports()
	first, err := repo.ClaimRollupBuckets(ctx, "worker-1", now, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != 1 || first[0].Kind != reports.RollupKindCalls ||
		!first[0].BucketStart.Equal(bucket) || first[0].ClaimedBy != "worker-1" {
		t.Fatalf("first claim = %+v", first)
	}
	second, err := repo.ClaimRollupBuckets(ctx, "worker-2", now, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(second) != 0 {
		t.Fatalf("active lease was claimed twice: %+v", second)
	}

	leaseNow := now.Add(3 * time.Minute)
	third, err := repo.ClaimRollupBuckets(ctx, "worker-2", leaseNow, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(third) != 1 || third[0].ClaimedBy != "worker-2" {
		t.Fatalf("expired lease was not reclaimed: %+v", third)
	}
	if err := repo.RebuildRollupBucket(ctx, first[0], closed); err == nil ||
		!strings.Contains(err.Error(), "claim lost") {
		t.Fatalf("stale worker rebuild error = %v, want claim lost", err)
	}
	if err := repo.RebuildRollupBucket(ctx, third[0], closed); err != nil {
		t.Fatal(err)
	}
	var row model.ReportBucket
	if err := st.GORM().WithContext(ctx).
		Where("kind = ? AND domain = ? AND bucket_start = ?", model.ReportKindCalls, domain, bucket).
		First(&row).Error; err != nil {
		t.Fatal(err)
	}
	if row.Status != reportBucketReady || row.BuiltRevision != row.Revision || row.ClaimedBy != "" {
		t.Fatalf("bucket after rebuild = status:%s revision:%d built:%d claimed_by:%q",
			row.Status, row.Revision, row.BuiltRevision, row.ClaimedBy)
	}
}

func TestReportAnsweredCallsCrossBucketDeduplication(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	domain := fmt.Sprintf("ra%d.example.com", time.Now().UnixNano()%1_000_000_000)
	ensureTestDomain(t, st, domain)
	node := "ra-" + domain
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		cleanupReportTest(t, st, cleanupCtx, domain, node)
	})

	now := timebase.Now()
	closed := timebase.StartOfHour(now)
	bucket1 := closed.Add(-3 * time.Hour)
	bucket2 := timebase.NextHour(bucket1)
	call := cdr.CallRecord{
		Node: node, CallID: "ra-call", Domain: domain, Direction: "inbound",
		Caller: "1000", Callee: "2000", State: "ended", EndReason: "normal",
		StartedAt: bucket1.Add(30 * time.Second), AnsweredAt: bucket1.Add(time.Minute),
		FirstAgentAnsweredAt: bucket1.Add(time.Minute), HangupAt: bucket2.Add(time.Minute),
	}
	legB := cdr.LegRecord{
		Node: node, CallID: call.CallID, LegID: "leg-b", Domain: domain,
		DeviceNumber: "1001", UserID: 7, LegRole: "agent", Direction: "outbound",
		State: "ended", QueueName: "sales", StartedAt: bucket2.Add(time.Minute),
		AnsweredAt: bucket2.Add(time.Minute + time.Second),
		HangupAt:   bucket2.Add(2 * time.Minute), BillSeconds: 30,
	}
	if err := st.CDR().UpsertCalls(ctx, []cdr.Record{{Call: call, Legs: []cdr.LegRecord{legB}, Final: true}}); err != nil {
		t.Fatal(err)
	}
	loadAttribution := func() model.ReportAnsweredCall {
		t.Helper()
		var row model.ReportAnsweredCall
		if err := st.GORM().WithContext(ctx).
			Where("domain = ? AND user_id = ? AND call_id = ?", domain, 7, call.CallID).
			First(&row).Error; err != nil {
			t.Fatal(err)
		}
		return row
	}
	if row := loadAttribution(); !row.BucketStart.Equal(bucket2) {
		t.Fatalf("initial attribution bucket = %s, want %s",
			timebase.Format(row.BucketStart), timebase.Format(bucket2))
	}

	legA := cdr.LegRecord{
		Node: node, CallID: call.CallID, LegID: "leg-a", Domain: domain,
		DeviceNumber: "1002", UserID: 7, LegRole: "agent", Direction: "outbound",
		State: "ended", QueueName: "sales", StartedAt: bucket1.Add(2 * time.Minute),
		AnsweredAt: bucket1.Add(2*time.Minute + time.Second),
		HangupAt:   bucket1.Add(3 * time.Minute), BillSeconds: 20,
	}
	if err := st.CDR().UpsertCalls(ctx, []cdr.Record{{Call: call, Legs: []cdr.LegRecord{legA}, Final: true}}); err != nil {
		t.Fatal(err)
	}
	if row := loadAttribution(); !row.BucketStart.Equal(bucket1) {
		t.Fatalf("moved attribution bucket = %s, want %s",
			timebase.Format(row.BucketStart), timebase.Format(bucket1))
	}

	repo := st.Reports()
	if err := repo.EnsureReportBuckets(ctx, []string{domain}, now); err != nil {
		t.Fatal(err)
	}
	for {
		tasks, err := repo.ClaimRollupBuckets(ctx, "worker", now, 100)
		if err != nil {
			t.Fatal(err)
		}
		if len(tasks) == 0 {
			break
		}
		for _, task := range tasks {
			if err := repo.RebuildRollupBucket(ctx, task, closed); err != nil {
				t.Fatal(err)
			}
		}
	}
	answeredByBucket := make(map[time.Time]int64)
	if err := repo.ForEachAgentActivityRollup(ctx, domain, 7, bucket1, timebase.NextHour(bucket2), func(row reports.AgentActivityRollupRow) error {
		answeredByBucket[timebase.StartOfHour(row.BucketStart)] += row.AnsweredCalls
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if answeredByBucket[bucket1] != 1 {
		t.Fatalf("earlier bucket answered calls = %d, want 1 (%v)", answeredByBucket[bucket1], answeredByBucket)
	}
	if answeredByBucket[bucket2] != 0 {
		t.Fatalf("later bucket answered calls = %d, want 0 (%v)", answeredByBucket[bucket2], answeredByBucket)
	}
}

func TestReportBucketRollupExcludesOpenFacts(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	domain := fmt.Sprintf("ro%d.example.com", time.Now().UnixNano()%1_000_000_000)
	ensureTestDomain(t, st, domain)
	node := "ro-" + domain
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		cleanupReportTest(t, st, cleanupCtx, domain, node)
	})

	now := timebase.Now()
	closed := timebase.StartOfHour(now)
	bucket := timebase.StartOfHour(closed.Add(-2 * time.Hour))
	// Non-final CDR snapshot should not be counted by report rollups and must
	// not mark a bucket dirty.
	if err := st.CDR().UpsertCalls(ctx, []cdr.Record{{
		Call: cdr.CallRecord{
			Node: node, CallID: "open", Domain: domain, Direction: "inbound",
			State: "answered", StartedAt: bucket.Add(time.Minute),
		},
	}}); err != nil {
		t.Fatal(err)
	}
	repo := st.Reports()
	if err := repo.EnsureReportBuckets(ctx, []string{domain}, now); err != nil {
		t.Fatal(err)
	}
	for {
		tasks, err := repo.ClaimRollupBuckets(ctx, "w", now, 100)
		if err != nil {
			t.Fatal(err)
		}
		if len(tasks) == 0 {
			break
		}
		for _, task := range tasks {
			if err := repo.RebuildRollupBucket(ctx, task, closed); err != nil {
				t.Fatal(err)
			}
		}
	}
	var total int64
	if err := repo.ForEachCallRollup(ctx, domain, bucket, timebase.NextHour(bucket), "", func(row reports.CallRollupRow) error {
		total += row.Total
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if total != 0 {
		t.Fatalf("non-final CDR counted in rollup: %d", total)
	}
}

func TestReportRetentionPurgesOldBucketsAndKeepsWatermarksConsistent(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	domain := fmt.Sprintf("rr%d.example.com", time.Now().UnixNano()%1_000_000_000)
	ensureTestDomain(t, st, domain)
	node := "rr-" + domain
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		cleanupReportTest(t, st, cleanupCtx, domain, node)
	})
	now := timebase.Now()
	closed := timebase.StartOfHour(now)
	oldBucket := timebase.StartOfHour(closed.Add(-6 * time.Hour))
	cutoff := oldBucket.Add(90 * time.Minute)
	cutoffBucket := timebase.StartOfHour(cutoff)

	if err := st.CDR().UpsertCalls(ctx, []cdr.Record{{
		Call: cdr.CallRecord{
			Node: node, CallID: "old-1", Domain: domain, Direction: "inbound",
			State: "ended", StartedAt: oldBucket.Add(70 * time.Minute),
			HangupAt: oldBucket.Add(80 * time.Minute), FirstAgentAnsweredAt: oldBucket.Add(71 * time.Minute),
			AnsweredAt: oldBucket.Add(71 * time.Minute),
		},
		Legs: []cdr.LegRecord{{
			Node: node, CallID: "old-1", LegID: "old-leg", Domain: domain,
			UserID: 7, LegRole: "agent", QueueName: "sales",
			StartedAt: oldBucket.Add(70 * time.Minute), AnsweredAt: oldBucket.Add(71 * time.Minute),
			BillSeconds: 10, State: "ended",
		}},
		Final: true,
	}}); err != nil {
		t.Fatal(err)
	}
	if err := st.CDR().UpsertQueueAttempts(ctx, []cdr.QueueAttemptRecord{{
		ID: "old-attempt", Domain: domain, Node: node, CallID: "old-1", QueueName: "sales",
		EnqueuedAt: oldBucket.Add(70 * time.Minute), DequeuedAt: oldBucket.Add(71 * time.Minute),
		WaitSeconds: 1, Result: "answered", Finished: true,
	}}); err != nil {
		t.Fatal(err)
	}
	repo := st.Reports()
	if err := repo.EnsureReportBuckets(ctx, []string{domain}, now); err != nil {
		t.Fatal(err)
	}
	for {
		tasks, err := repo.ClaimRollupBuckets(ctx, "w", now, 100)
		if err != nil {
			t.Fatal(err)
		}
		if len(tasks) == 0 {
			break
		}
		for _, task := range tasks {
			if err := repo.RebuildRollupBucket(ctx, task, closed); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := st.CDR().PurgeCDRBefore(ctx, cutoff, 10, node); err != nil {
		t.Fatal(err)
	}
	calls, err := repo.ReportWindow(ctx, reports.RollupKindCalls, domain, now)
	if err != nil {
		t.Fatal(err)
	}
	if calls.StartAt.Before(cutoffBucket) {
		t.Fatalf("calls start_at = %s, want >= %s", timebase.Format(calls.StartAt), timebase.Format(cutoffBucket))
	}
	// The cutoff hour crossing bucket must be dirty, not silently left ready
	// with deleted facts.
	pending, err := repo.PendingBuckets(ctx, reports.RollupKindCalls, domain, cutoffBucket, timebase.NextHour(cutoffBucket))
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 || !pending[0].Equal(cutoffBucket) {
		t.Fatalf("crossing bucket pending = %v, want [%s]", pending, timebase.Format(cutoffBucket))
	}
	var attributions int64
	if err := st.GORM().WithContext(ctx).Model(&model.ReportAnsweredCall{}).
		Where("domain = ? AND call_id = ?", domain, "old-1").Count(&attributions).Error; err != nil {
		t.Fatal(err)
	}
	if attributions != 0 {
		t.Fatalf("answered call attribution left = %d", attributions)
	}
}
