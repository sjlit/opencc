package store

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/reports"
	"github.com/sjlit/opencc/internal/store/model"
)

func phase4TestDomain() string {
	return fmt.Sprintf("p4-%d.example.com", time.Now().UnixNano())
}

func TestRecordingRepositoryLifecycle(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	repo := st.Recordings()
	domain := phase4TestDomain()
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		_ = st.GORM().WithContext(cleanupCtx).Where("domain = ?", domain).Delete(&model.Recording{}).Error
	})

	now := time.Now().Truncate(time.Second)
	rec := Recording{
		RecordingID: "rec-" + domain, Domain: domain, Node: "fs1", CallID: "call-1",
		LegID: "leg-1", UserID: 7, DeviceNumber: "1001", FilePath: "example.com/fs1/20261221/call-1/rec.wav",
		StartedAt: now,
	}
	if err := repo.UpsertRecordingStarted(ctx, rec); err != nil {
		t.Fatal(err)
	}
	// Duplicate start is a no-op.
	if err := repo.UpsertRecordingStarted(ctx, rec); err != nil {
		t.Fatal(err)
	}
	got, err := repo.GetRecording(ctx, domain, rec.RecordingID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != RecordingStatusRecording || got.UserID != 7 || got.FilePath != rec.FilePath {
		t.Fatalf("unexpected recording: %+v", got)
	}
	stoppedAt := now.Add(30 * time.Second)
	ended := rec
	ended.Status = RecordingStatusCompleted
	ended.StoppedAt = &stoppedAt
	ended.SizeBytes = 16000
	if err := repo.UpsertRecordingStopped(ctx, ended); err != nil {
		t.Fatal(err)
	}
	got, err = repo.GetRecording(ctx, domain, rec.RecordingID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != RecordingStatusCompleted || got.SizeBytes != 16000 || got.StoppedAt == nil {
		t.Fatalf("stopped recording not updated: %+v", got)
	}
	if _, err := repo.GetRecording(ctx, "other.example.com", rec.RecordingID); err != ErrRecordingNotFound {
		t.Fatalf("cross-domain get err = %v", err)
	}

	// A second in-progress row is marked interrupted.
	rec2 := rec
	rec2.RecordingID = "rec2-" + domain
	rec2.CallID = "call-2"
	if err := repo.UpsertRecordingStarted(ctx, rec2); err != nil {
		t.Fatal(err)
	}
	interrupted, err := repo.MarkInProgressInterrupted(ctx, now.Add(time.Minute))
	if err != nil || interrupted < 1 {
		t.Fatalf("interrupted=%d err=%v", interrupted, err)
	}
	got2, err := repo.GetRecording(ctx, domain, rec2.RecordingID)
	if err != nil {
		t.Fatal(err)
	}
	if got2.Status != RecordingStatusInterrupted || got2.StoppedAt == nil {
		t.Fatalf("record2 not interrupted: %+v", got2)
	}

	// MarkMissing is skipped for purged/interrupted but applies to completed.
	if err := repo.MarkRecordingMissing(ctx, domain, rec.RecordingID); err != nil {
		t.Fatal(err)
	}
	got, _ = repo.GetRecording(ctx, domain, rec.RecordingID)
	if got.Status != RecordingStatusMissing {
		t.Fatalf("missing status = %q", got.Status)
	}

	candidates, err := repo.ListPurgeableRecordings(ctx, now.Add(2*time.Hour), 10)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, c := range candidates {
		if c.RecordingID == rec.RecordingID {
			found = true
		}
	}
	if !found {
		t.Fatalf("completed recording not in purge candidates: %+v", candidates)
	}
	if err := repo.MarkRecordingPurged(ctx, got.ID, now.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	got, _ = repo.GetRecording(ctx, domain, rec.RecordingID)
	if got.Status != RecordingStatusPurged || got.FilePath != "" || got.PurgedAt == nil {
		t.Fatalf("purged recording = %+v", got)
	}
}

func TestReportRepositoryAndPurge(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	repo := st.Reports()
	domain := phase4TestDomain()
	ensureTestDomain(t, st, domain)
	node := "p4-node-" + domain
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		_ = st.GORM().WithContext(cleanupCtx).Where("domain = ?", domain).Delete(&model.AgentStateInterval{}).Error
		cleanupCDRTest(t, st, node)
	})

	base := time.Unix(1700000000, 0)
	// Intervals: one closed and one open stale row.
	id1, err := repo.CreateInterval(ctx, reports.StateInterval{
		Domain: domain, UserID: 7, DeviceNumber: "1001", State: reports.StateIdle,
		StartedAt: base, LastSeenAt: base,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.CloseInterval(ctx, id1, base.Add(10*time.Second), "transition"); err != nil {
		t.Fatal(err)
	}
	id2, err := repo.CreateInterval(ctx, reports.StateInterval{
		Domain: domain, UserID: 7, DeviceNumber: "1001", State: reports.StateTalking,
		CallID: "call-1", StartedAt: base.Add(10 * time.Second), LastSeenAt: base.Add(15 * time.Second),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.TouchIntervals(ctx, []uint64{id2}, base.Add(30*time.Second)); err != nil {
		t.Fatal(err)
	}
	closed, err := repo.CloseStaleOpen(ctx, "interrupted")
	if err != nil || closed < 1 {
		t.Fatalf("close stale open = %d err=%v", closed, err)
	}
	var intervals []reports.StateInterval
	if err := repo.ForEachAgentInterval(ctx, domain, 7, base, base.Add(100*time.Second), func(row reports.StateInterval) error {
		intervals = append(intervals, row)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(intervals) != 2 {
		t.Fatalf("intervals = %d: %+v", len(intervals), intervals)
	}
	if intervals[0].DurationSeconds != 10 || intervals[1].EndReason != "interrupted" || !intervals[1].EndedAt.Equal(base.Add(30*time.Second)) {
		t.Fatalf("unexpected intervals: %+v", intervals)
	}
	deleted, err := repo.DeleteClosedIntervalsBefore(ctx, base.Add(31*time.Second), 10)
	if err != nil || deleted < 2 {
		t.Fatalf("delete closed = %d err=%v", deleted, err)
	}

	// Agent directory.
	user := model.User{
		Domain: domain, Username: "agent-" + domain, PasswordHash: "x", DisplayName: "Agent",
		Role: "agent", ACDEnabled: true, Enabled: true, Revision: 1,
		CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	if err := st.GORM().WithContext(ctx).Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		_ = st.GORM().WithContext(cleanupCtx).Where("domain = ?", domain).Delete(&model.User{}).Error
		testExec(t, st, cleanupCtx, "DELETE FROM domains WHERE name = ?", domain)
	})
	users, err := repo.ReportAgentUsers(ctx, domain)
	if err != nil || len(users) != 1 || users[0].UserID != user.ID {
		t.Fatalf("report agent users = %+v err=%v", users, err)
	}

	// CDR rows for report and purge.
	call := model.CDRCall{
		Node: node, CallID: "call-1", Domain: domain, Direction: "inbound",
		Caller: "1000", Callee: "2000", State: "ended",
		StartedAt: base, AnsweredAt: timePtr(base.Add(time.Second)), FirstAgentAnsweredAt: timePtr(base.Add(2 * time.Second)),
		HangupAt: timePtr(base.Add(30 * time.Second)), BillSeconds: 29, AgentTalkSeconds: 28,
		CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	if err := st.GORM().WithContext(ctx).Create(&call).Error; err != nil {
		t.Fatal(err)
	}
	leg := model.CDRLeg{
		Node: node, CallID: "call-1", LegID: "leg-1", Domain: domain, DeviceNumber: "1001",
		UserID: user.ID, LegRole: "agent", Direction: "outbound", State: "ended",
		QueueName: "sales", StartedAt: base.Add(2 * time.Second), AnsweredAt: timePtr(base.Add(2 * time.Second)),
		HangupAt: timePtr(base.Add(30 * time.Second)), BillSeconds: 28, CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	attemptID := "attempt-" + domain
	leg.QueueAttemptID = &attemptID
	if err := st.GORM().WithContext(ctx).Create(&leg).Error; err != nil {
		t.Fatal(err)
	}
	attempt := model.CDRQueueAttempt{
		ID: attemptID, Domain: domain, Node: node, CallID: "call-1", QueueName: "sales",
		EnqueuedAt: base, DequeuedAt: timePtr(base.Add(2 * time.Second)), WaitSeconds: 2,
		MaxWaitSeconds: 30, ServiceLevelTargetSeconds: 20, Result: "answered",
		Finished: true, CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	if err := st.GORM().WithContext(ctx).Create(&attempt).Error; err != nil {
		t.Fatal(err)
	}
	flow := model.CDRFlow{
		Domain: domain, Node: node, CallID: "call-1", FlowNodeID: "n1", Title: "t",
		Runnable: "playback", Arguments: "{}", Result: "@success",
		StartedAt: base, EndedAt: timePtr(base.Add(time.Second)), CreatedAt: time.Now(),
	}
	// cdr_flows has a unique nullable exec_id index; leave nil safely.
	if err := st.GORM().WithContext(ctx).Create(&flow).Error; err != nil {
		t.Fatal(err)
	}

	var callRows []reports.CallRow
	if err := repo.ForEachCallRow(ctx, domain, base, base.Add(100*time.Second), func(row reports.CallRow) error {
		callRows = append(callRows, row)
		return nil
	}); err != nil || len(callRows) != 1 || callRows[0].BillSeconds != 29 {
		t.Fatalf("call rows = %+v err=%v", callRows, err)
	}
	var attemptRows []reports.QueueAttemptRow
	if err := repo.ForEachQueueAttemptRow(ctx, domain, base, base.Add(100*time.Second), "sales", func(row reports.QueueAttemptRow) error {
		attemptRows = append(attemptRows, row)
		return nil
	}); err != nil || len(attemptRows) != 1 || attemptRows[0].WaitSeconds != 2 {
		t.Fatalf("attempt rows = %+v err=%v", attemptRows, err)
	}
	var legRows []reports.AgentLegRow
	if err := repo.ForEachAgentLegRow(ctx, domain, base, base.Add(100*time.Second), user.ID, func(row reports.AgentLegRow) error {
		legRows = append(legRows, row)
		return nil
	}); err != nil || len(legRows) != 1 || legRows[0].QueueAttemptID != attemptID {
		t.Fatalf("leg rows = %+v err=%v", legRows, err)
	}
	var intervalRows []reports.StateInterval
	if err := repo.ForEachAgentInterval(ctx, domain, user.ID, base, base.Add(100*time.Second), func(row reports.StateInterval) error {
		intervalRows = append(intervalRows, row)
		return nil
	}); err != nil || len(intervalRows) < 2 {
		t.Fatalf("interval rows = %+v err=%v", intervalRows, err)
	}

	// Purge one batch from CDR tables for this test node only.
	purged, err := st.CDR().PurgeCDRBefore(ctx, base.Add(100*time.Second), 10, node)
	if err != nil || purged < 1 {
		t.Fatalf("purged = %d err=%v", purged, err)
	}
	for _, table := range []string{"cdr_legs", "cdr_queue_attempts", "cdr_flows"} {
		var left int64
		if err := st.GORM().WithContext(ctx).Table(table).Where("node = ?", node).Count(&left).Error; err != nil || left != 0 {
			t.Fatalf("%s rows left = %d err=%v", table, left, err)
		}
	}
	var remaining int64
	if err := st.GORM().WithContext(ctx).Model(&model.CDRCall{}).Where("node = ?", node).Count(&remaining).Error; err != nil || remaining != 0 {
		t.Fatalf("remaining calls = %d err=%v", remaining, err)
	}
}
