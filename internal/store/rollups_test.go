package store

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/reports"
	"github.com/sjlit/opencc/internal/store/model"
)

func TestRollupRebuildFallbackAndAnsweredTarget(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	domain := fmt.Sprintf("r%d.example.com", time.Now().UnixNano()%1_000_000_000)
	ensureTestDomain(t, st, domain)
	node := "rn-" + domain
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		for _, table := range []string{"report_agent_activity_rollups", "report_agent_state_rollups", "report_queue_rollups", "report_call_rollups"} {
			testExec(t, st, cleanupCtx, "DELETE FROM "+table+" WHERE domain = ?", domain)
		}
		cleanupCDRTest(t, st, node)
		_ = st.GORM().WithContext(cleanupCtx).Where("domain = ?", domain).Delete(&model.AgentStateInterval{}).Error
		testExec(t, st, cleanupCtx, "DELETE FROM domains WHERE name = ?", domain)
	})

	loc := time.Local
	bucket1 := time.Date(2026, 12, 21, 10, 0, 0, 0, loc)
	bucket2 := bucket1.Add(time.Hour)
	insertCall := func(callID string, started time.Time, answered bool) {
		row := model.CDRCall{
			Node: node, CallID: callID, Domain: domain, Direction: "inbound",
			Caller: "1000", Callee: "2000", State: "ended",
			StartedAt: started, CreatedAt: started, UpdatedAt: started,
		}
		if answered {
			at := started.Add(time.Second)
			row.AnsweredAt = &at
			row.FirstAgentAnsweredAt = &at
		}
		if err := st.GORM().WithContext(ctx).Create(&row).Error; err != nil {
			t.Fatal(err)
		}
	}
	insertCall("c1", bucket1.Add(10*time.Minute), true)
	insertCall("c2", bucket2.Add(20*time.Minute), false)

	finishedAt := bucket1.Add(2 * time.Minute)
	attempts := []model.CDRQueueAttempt{
		{
			ID: "a1", Domain: domain, Node: node, CallID: "c1", QueueName: "sales",
			EnqueuedAt: bucket1.Add(time.Minute), DequeuedAt: &finishedAt, WaitSeconds: 5,
			MaxWaitSeconds: 30, ServiceLevelTargetSeconds: 0, Result: "answered", Finished: true,
			CreatedAt: bucket1, UpdatedAt: bucket1,
		},
		{
			ID: "a2", Domain: domain, Node: node, CallID: "c2", QueueName: "sales",
			EnqueuedAt: bucket1.Add(2 * time.Minute), DequeuedAt: &finishedAt, WaitSeconds: 5,
			MaxWaitSeconds: 30, ServiceLevelTargetSeconds: 10, Result: "answered", Finished: true,
			CreatedAt: bucket1, UpdatedAt: bucket1,
		},
	}
	if err := st.GORM().WithContext(ctx).Create(&attempts).Error; err != nil {
		t.Fatal(err)
	}
	stateEnd := bucket1.Add(15 * time.Minute)
	interval := model.AgentStateInterval{
		Domain: domain, UserID: 7, DeviceNumber: "1001", State: "idle",
		StartedAt: bucket1.Add(5 * time.Minute), EndedAt: &stateEnd, LastSeenAt: &stateEnd,
		DurationSeconds: 600, EndReason: "transition", UpdatedAt: bucket1,
	}
	if err := st.GORM().WithContext(ctx).Create(&interval).Error; err != nil {
		t.Fatal(err)
	}
	legAnswered := bucket1.Add(2 * time.Second)
	leg := model.CDRLeg{
		Node: node, CallID: "c1", LegID: "l1", Domain: domain, DeviceNumber: "1001",
		UserID: 7, LegRole: "agent", Direction: "outbound", State: "ended",
		QueueName: "sales", StartedAt: bucket1.Add(time.Minute), AnsweredAt: &legAnswered,
		BillSeconds: 60, HangupCause: "NORMAL_CLEARING", CreatedAt: bucket1, UpdatedAt: bucket1,
	}
	if err := st.GORM().WithContext(ctx).Create(&leg).Error; err != nil {
		t.Fatal(err)
	}

	repo := st.Reports()
	if err := repo.RebuildRollupBucket(ctx, domain, bucket1); err != nil {
		t.Fatal(err)
	}
	var queueRows []model.ReportQueueRollup
	if err := st.GORM().WithContext(ctx).Where("domain = ?", domain).Find(&queueRows).Error; err != nil {
		t.Fatal(err)
	}
	if len(queueRows) != 1 || queueRows[0].AnsweredCount != 2 || queueRows[0].AnsweredWithinTarget != 1 {
		t.Fatalf("unexpected queue rollup: %+v", queueRows)
	}

	// bucket2 has raw calls but no rollup row. The range [bucket1, bucket3)
	// must combine bucket1's rollup with a raw fallback for bucket2.
	var callTotal int64
	if err := repo.ForEachCallRollup(ctx, domain, bucket1, bucket2.Add(time.Hour), "", func(row reports.CallRollupRow) error {
		callTotal += row.Total
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if callTotal != 2 {
		t.Fatalf("call total = %d, want 2 (rollup + missing bucket fallback)", callTotal)
	}
	var stateMillis int64
	if err := repo.ForEachAgentStateRollup(ctx, domain, 7, bucket1, bucket2, func(row reports.AgentStateRollupRow) error {
		stateMillis += row.DurationMillis
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if stateMillis != 10*60*1000 {
		t.Fatalf("agent state millis = %d, want 600000", stateMillis)
	}
	var activity reports.AgentActivityRollupRow
	if err := repo.ForEachAgentActivityRollup(ctx, domain, 7, bucket1, bucket2, func(row reports.AgentActivityRollupRow) error {
		activity = row
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if activity.Offered != 1 || activity.Answered != 1 || activity.AnsweredCalls != 1 || activity.TalkSeconds != 60 {
		t.Fatalf("unexpected activity rollup: %+v", activity)
	}

	// A non-hour-aligned range must bypass rollups entirely and read raw facts.
	var rawTotal int64
	if err := repo.ForEachCallRollup(ctx, domain, bucket1.Add(5*time.Minute), bucket2.Add(30*time.Minute), "", func(row reports.CallRollupRow) error {
		rawTotal += row.Total
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if rawTotal != 2 {
		t.Fatalf("raw fallback total = %d, want 2", rawTotal)
	}
}
