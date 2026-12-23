package reports

import (
	"context"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/timebase"
)

type fakeRollupBuilder struct {
	ensured    []string
	tasks      []BucketTask
	claimed    bool
	rebuilt    []string
	failed     []string
	rebuildErr error
}

func (f *fakeRollupBuilder) EnsureReportBuckets(_ context.Context, domains []string, _ time.Time) error {
	f.ensured = append([]string(nil), domains...)
	return nil
}

func (f *fakeRollupBuilder) ClaimRollupBuckets(_ context.Context, _ string, _ time.Time, _ int) ([]BucketTask, error) {
	if f.claimed {
		return nil, nil
	}
	f.claimed = true
	return append([]BucketTask(nil), f.tasks...), nil
}

func (f *fakeRollupBuilder) RebuildRollupBucket(_ context.Context, task BucketTask, _ time.Time) error {
	if f.rebuildErr != nil {
		return f.rebuildErr
	}
	f.rebuilt = append(f.rebuilt, task.Kind+"|"+task.Domain+"@"+timebase.Format(task.BucketStart))
	return nil
}

func (f *fakeRollupBuilder) FailRollupBucket(_ context.Context, task BucketTask, failure string, _ time.Time) error {
	f.failed = append(f.failed, task.Kind+"|"+task.Domain+"@"+timebase.Format(task.BucketStart)+":"+failure)
	return nil
}

func TestRollupWorkerOnlyRebuildsClaimedClosedBuckets(t *testing.T) {
	orig := time.Local
	loc := time.FixedZone("CST", 8*3600)
	time.Local = loc
	t.Cleanup(func() { time.Local = orig })

	bucket := timebase.StartOfHour(timebase.Now()).Add(-48 * time.Hour)
	builder := &fakeRollupBuilder{tasks: []BucketTask{{Kind: RollupKindCalls, Domain: "a.example.com", BucketStart: bucket}}}
	worker := NewRollupWorker(RollupWorkerOptions{
		Builder: builder,
		Domains: []string{"a.example.com"},
	})
	worker.Warmup(context.Background())
	want := "calls|a.example.com@" + timebase.Format(bucket)
	if len(builder.rebuilt) != 1 || builder.rebuilt[0] != want {
		t.Fatalf("rebuilt = %v, want [%s]", builder.rebuilt, want)
	}
	if len(builder.ensured) != 1 || builder.ensured[0] != "a.example.com" {
		t.Fatalf("ensured = %v", builder.ensured)
	}
}

func TestRollupWorkerRecordsRebuildFailure(t *testing.T) {
	orig := time.Local
	loc := time.FixedZone("CST", 8*3600)
	time.Local = loc
	t.Cleanup(func() { time.Local = orig })

	bucket := timebase.StartOfHour(timebase.Now()).Add(-2 * time.Hour)
	builder := &fakeRollupBuilder{
		tasks:      []BucketTask{{Kind: RollupKindQueues, Domain: "a.example.com", BucketStart: bucket}},
		rebuildErr: context.DeadlineExceeded,
	}
	worker := NewRollupWorker(RollupWorkerOptions{Builder: builder, Domains: []string{"a.example.com"}})
	worker.Warmup(context.Background())
	if len(builder.failed) != 1 || len(builder.rebuilt) != 0 {
		t.Fatalf("failed=%v rebuilt=%v", builder.failed, builder.rebuilt)
	}
}

type fakeRollupStore struct {
	fakeQueryStore
	calls    []CallRollupRow
	attempts []QueueRollupRow
	states   []AgentStateRollupRow
	activity []AgentActivityRollupRow
}

func (f *fakeRollupStore) ForEachCallRollup(_ context.Context, _ string, _, _ time.Time, direction string, fn func(CallRollupRow) error) error {
	for _, row := range f.calls {
		if direction != "" && row.Direction != direction {
			continue
		}
		if err := fn(row); err != nil {
			return err
		}
	}
	return nil
}

func (f *fakeRollupStore) ForEachQueueRollup(_ context.Context, _ string, _, _ time.Time, queueName string, fn func(QueueRollupRow) error) error {
	for _, row := range f.attempts {
		if queueName != "" && row.QueueName != queueName {
			continue
		}
		if err := fn(row); err != nil {
			return err
		}
	}
	return nil
}

func (f *fakeRollupStore) ForEachAgentStateRollup(_ context.Context, _ string, userID uint64, _, _ time.Time, fn func(AgentStateRollupRow) error) error {
	for _, row := range f.states {
		if userID > 0 && row.UserID != userID {
			continue
		}
		if err := fn(row); err != nil {
			return err
		}
	}
	return nil
}

func (f *fakeRollupStore) ForEachAgentActivityRollup(_ context.Context, _ string, userID uint64, _, _ time.Time, fn func(AgentActivityRollupRow) error) error {
	for _, row := range f.activity {
		if userID > 0 && row.UserID != userID {
			continue
		}
		if err := fn(row); err != nil {
			return err
		}
	}
	return nil
}

func TestReportsReadRollupRows(t *testing.T) {
	orig := time.Local
	loc := time.FixedZone("CST", 8*3600)
	time.Local = loc
	t.Cleanup(func() { time.Local = orig })

	from := time.Date(2026, 12, 20, 0, 0, 0, 0, loc)
	bucket := from.Add(time.Hour)
	store := &fakeRollupStore{
		calls: []CallRollupRow{{
			BucketStart: bucket, Direction: "inbound", Total: 3, SystemAnswered: 2,
			Answered: 2, BillSeconds: 30, AgentTalkSeconds: 20,
			AnsweredBillSeconds: 25, AnsweredAgentTalkSeconds: 15,
		}},
		attempts: []QueueRollupRow{{
			BucketStart: bucket, QueueName: "sales", Result: "answered",
			Count: 2, Finished: 2, WaitSumSeconds: 10, WaitCount: 2,
			AnsweredWaitSumSeconds: 10, AnsweredCount: 2, AnsweredWithinTarget: 1, MaxWaitSeconds: 8,
		}},
		states: []AgentStateRollupRow{{
			BucketStart: bucket, UserID: 7, State: StateIdle, DurationMillis: 90_000,
		}},
		activity: []AgentActivityRollupRow{{
			BucketStart: bucket, UserID: 7, Offered: 2, Answered: 1, AnsweredCalls: 1, TalkSeconds: 30,
		}},
		users: []UserRow{{UserID: 7, Username: "alice"}},
	}
	svc := NewService(store)
	calls, err := svc.Calls(context.Background(), Query{Domain: "example.com", From: from, To: from.Add(2 * time.Hour), Interval: "hour"})
	if err != nil {
		t.Fatal(err)
	}
	if calls.Summary.Total != 3 || calls.Summary.Answered != 2 || calls.Summary.Unanswered != 1 ||
		calls.Summary.AnsweredBillSeconds != 25 || len(calls.Series) != 2 || calls.Series[1].Total != 3 {
		t.Fatalf("unexpected rollup call report: %+v", calls)
	}
	queues, err := svc.Queues(context.Background(), Query{Domain: "example.com", From: from, To: from.Add(2 * time.Hour), Interval: "hour"})
	if err != nil {
		t.Fatal(err)
	}
	if queues.Summary.Offered != 2 || queues.Summary.Answered != 2 || queues.Summary.AnsweredWithinTarget != 1 ||
		!almostEqual(queues.Summary.ServiceLevelPct, 50) || queues.Summary.MaxWaitSeconds != 8 {
		t.Fatalf("unexpected rollup queue report: %+v", queues.Summary)
	}
	agents, err := svc.Agents(context.Background(), Query{Domain: "example.com", From: from, To: from.Add(2 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if len(agents.Agents) != 1 {
		t.Fatalf("agents = %+v", agents.Agents)
	}
	row := agents.Agents[0]
	if row.IdleSeconds != 90 || row.Offered != 2 || row.Answered != 1 || row.Missed != 1 ||
		row.AnsweredCalls != 1 || row.TalkSeconds != 30 || row.LoggedInSeconds != 90 {
		t.Fatalf("unexpected rollup agent row: %+v", row)
	}
}

type boundaryQueryStore struct {
	fakeQueryStore
	calls       []CallRow
	rollups     []CallRollupRow
	rawRanges   [][2]time.Time
	rollupRange [][2]time.Time
}

func (s *boundaryQueryStore) ForEachCallRow(
	_ context.Context, _ string, from, to time.Time, fn func(CallRow) error,
) error {
	s.rawRanges = append(s.rawRanges, [2]time.Time{from, to})
	for _, row := range s.calls {
		if row.StartedAt.Before(from) || !row.StartedAt.Before(to) {
			continue
		}
		if err := fn(row); err != nil {
			return err
		}
	}
	return nil
}

func (s *boundaryQueryStore) ForEachCallRollup(
	_ context.Context, _ string, from, to time.Time, direction string, fn func(CallRollupRow) error,
) error {
	s.rollupRange = append(s.rollupRange, [2]time.Time{from, to})
	for _, row := range s.rollups {
		if row.BucketStart.Before(from) || !row.BucketStart.Before(to) {
			continue
		}
		if direction != "" && row.Direction != direction {
			continue
		}
		if err := fn(row); err != nil {
			return err
		}
	}
	return nil
}

func (s *boundaryQueryStore) ForEachQueueRollup(context.Context, string, time.Time, time.Time, string, func(QueueRollupRow) error) error {
	return nil
}

func (s *boundaryQueryStore) ForEachAgentStateRollup(context.Context, string, uint64, time.Time, time.Time, func(AgentStateRollupRow) error) error {
	return nil
}

func (s *boundaryQueryStore) ForEachAgentActivityRollup(context.Context, string, uint64, time.Time, time.Time, func(AgentActivityRollupRow) error) error {
	return nil
}

func TestReportsAlignToCompletedWholeHours(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	useLocalZone(t, loc)
	from := time.Date(2026, 12, 21, 0, 30, 0, 0, loc)
	to := time.Date(2026, 12, 21, 3, 30, 0, 0, loc)
	now := time.Date(2026, 12, 21, 5, 0, 0, 0, loc)
	store := &boundaryQueryStore{
		rollups: []CallRollupRow{
			{BucketStart: time.Date(2026, 12, 21, 1, 0, 0, 0, loc), Direction: "inbound", Total: 1},
			{BucketStart: time.Date(2026, 12, 21, 2, 0, 0, 0, loc), Direction: "inbound", Total: 1},
			{BucketStart: time.Date(2026, 12, 21, 3, 0, 0, 0, loc), Direction: "inbound", Total: 99},
		},
	}
	svc := NewService(store)
	svc.now = func() time.Time { return now }
	report, err := svc.Calls(context.Background(), Query{
		Domain: "example.com", From: from, To: to, Interval: "hour",
	})
	if err != nil {
		t.Fatal(err)
	}
	if report.Summary.Total != 2 {
		t.Fatalf("summary total = %d, want 2: %+v", report.Summary.Total, report.Summary)
	}
	if len(store.rawRanges) != 0 {
		t.Fatalf("report must not scan raw rows: %+v", store.rawRanges)
	}
	if len(store.rollupRange) != 1 ||
		!store.rollupRange[0][0].Equal(time.Date(2026, 12, 21, 1, 0, 0, 0, loc)) ||
		!store.rollupRange[0][1].Equal(time.Date(2026, 12, 21, 3, 0, 0, 0, loc)) {
		t.Fatalf("rollup ranges = %+v", store.rollupRange)
	}
	if report.From != time.Date(2026, 12, 21, 1, 0, 0, 0, loc).Format(time.RFC3339) ||
		report.To != time.Date(2026, 12, 21, 3, 0, 0, 0, loc).Format(time.RFC3339) {
		t.Fatalf("effective window = %s..%s", report.From, report.To)
	}
}
