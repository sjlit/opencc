package reports

import (
	"context"
	"sort"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/timebase"
)

type fakeRollupBuilder struct {
	dirty   []DirtyBucket
	rebuilt []string
}

func (f *fakeRollupBuilder) DirtyRollupBuckets(context.Context, time.Time) ([]DirtyBucket, error) {
	return f.dirty, nil
}

func (f *fakeRollupBuilder) RebuildRollupBucket(_ context.Context, domain string, bucket time.Time) error {
	f.rebuilt = append(f.rebuilt, domain+"@"+timebase.Format(bucket))
	return nil
}

func TestRollupWorkerRebuildsDirtyAndCurrentBuckets(t *testing.T) {
	orig := time.Local
	loc := time.FixedZone("CST", 8*3600)
	time.Local = loc
	t.Cleanup(func() { time.Local = orig })

	current := timebase.StartOfHour(timebase.Now())
	dirtyBucket := current.Add(-48 * time.Hour)
	builder := &fakeRollupBuilder{dirty: []DirtyBucket{{Domain: "a.example.com", BucketStart: dirtyBucket}}}
	worker := NewRollupWorker(RollupWorkerOptions{
		Builder: builder,
		Domains: []string{"a.example.com"},
	})
	worker.Warmup(context.Background())
	sort.Strings(builder.rebuilt)
	wantDirty := "a.example.com@" + timebase.Format(dirtyBucket)
	wantCurrent := "a.example.com@" + timebase.Format(current)
	if len(builder.rebuilt) != 2 || builder.rebuilt[0] != wantDirty || builder.rebuilt[1] != wantCurrent {
		t.Fatalf("rebuilt = %v, want [%s %s]", builder.rebuilt, wantDirty, wantCurrent)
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

func TestReportsSplitPartialBoundaryHoursFromRollups(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	useLocalZone(t, loc)
	from := time.Date(2026, 12, 21, 0, 30, 0, 0, loc)
	to := time.Date(2026, 12, 21, 3, 30, 0, 0, loc)
	now := time.Date(2026, 12, 21, 5, 0, 0, 0, loc)
	store := &boundaryQueryStore{
		calls: []CallRow{
			{StartedAt: time.Date(2026, 12, 21, 0, 45, 0, 0, loc), Direction: "inbound"},
			{StartedAt: time.Date(2026, 12, 21, 3, 15, 0, 0, loc), Direction: "inbound"},
		},
		rollups: []CallRollupRow{
			{BucketStart: time.Date(2026, 12, 21, 1, 0, 0, 0, loc), Direction: "inbound", Total: 1},
			{BucketStart: time.Date(2026, 12, 21, 2, 0, 0, 0, loc), Direction: "inbound", Total: 1},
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
	if report.Summary.Total != 4 {
		t.Fatalf("summary total = %d, want 4: %+v", report.Summary.Total, report.Summary)
	}
	if len(store.rawRanges) != 2 ||
		!store.rawRanges[0][0].Equal(from) || !store.rawRanges[0][1].Equal(time.Date(2026, 12, 21, 1, 0, 0, 0, loc)) ||
		!store.rawRanges[1][0].Equal(time.Date(2026, 12, 21, 3, 0, 0, 0, loc)) || !store.rawRanges[1][1].Equal(to) {
		t.Fatalf("raw ranges = %+v", store.rawRanges)
	}
	if len(store.rollupRange) != 1 ||
		!store.rollupRange[0][0].Equal(time.Date(2026, 12, 21, 1, 0, 0, 0, loc)) ||
		!store.rollupRange[0][1].Equal(time.Date(2026, 12, 21, 3, 0, 0, 0, loc)) {
		t.Fatalf("rollup ranges = %+v", store.rollupRange)
	}
}
