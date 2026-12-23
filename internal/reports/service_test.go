package reports

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/telephony"
	"github.com/sjlit/opencc/internal/timebase"
)

type fakeQueryStore struct {
	calls     []CallRow
	attempts  []QueueAttemptRow
	legs      []AgentLegRow
	intervals []StateInterval
	users     []UserRow
}

func (f *fakeQueryStore) ForEachCallRow(_ context.Context, _ string, _, _ time.Time, fn func(CallRow) error) error {
	for _, row := range f.calls {
		if err := fn(row); err != nil {
			return err
		}
	}
	return nil
}

func (f *fakeQueryStore) ForEachQueueAttemptRow(_ context.Context, _ string, _, _ time.Time, queueName string, fn func(QueueAttemptRow) error) error {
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

func (f *fakeQueryStore) ForEachAgentLegRow(_ context.Context, _ string, _, _ time.Time, userID uint64, fn func(AgentLegRow) error) error {
	for _, row := range f.legs {
		if userID > 0 && row.UserID != userID {
			continue
		}
		if err := fn(row); err != nil {
			return err
		}
	}
	return nil
}

func (f *fakeQueryStore) ForEachAgentInterval(_ context.Context, _ string, userID uint64, _, _ time.Time, fn func(StateInterval) error) error {
	for _, row := range f.intervals {
		if userID > 0 && row.UserID != userID {
			continue
		}
		if err := fn(row); err != nil {
			return err
		}
	}
	return nil
}

func (f *fakeQueryStore) ReportAgentUsers(context.Context, string) ([]UserRow, error) {
	return f.users, nil
}

func almostEqual(a, b float64) bool { return math.Abs(a-b) < 0.01 }

func useLocalZone(t *testing.T, loc *time.Location) {
	t.Helper()
	orig := time.Local
	time.Local = loc
	t.Cleanup(func() { time.Local = orig })
}

func TestClassifyAgentState(t *testing.T) {
	now := time.Unix(1700000000, 0)
	until := now.Add(10 * time.Second)
	connected := now.Add(-5 * time.Second)
	cases := []struct {
		name string
		view telephony.AgentView
		want string
	}{
		{"logged out", telephony.AgentView{Domain: "example.com", ACDState: telephony.AcdLoggedOut}, StateLoggedOut},
		{"paused", telephony.AgentView{ACDState: telephony.AcdPaused, PauseReason: "break"}, StatePaused},
		{"ringing", telephony.AgentView{ACDState: telephony.AcdAvailable, Registered: true, Assignment: &telephony.AcdAssignmentInfo{CallID: "c1", OfferedAt: now}}, StateRinging},
		{"talking", telephony.AgentView{ACDState: telephony.AcdAvailable, Registered: true, Assignment: &telephony.AcdAssignmentInfo{CallID: "c1", ConnectedAt: &connected}}, StateTalking},
		{"wrap up state", telephony.AgentView{ACDState: telephony.AcdWrapUp, Registered: true, WrapUpUntil: &until}, StateWrapUp},
		{"cooldown", telephony.AgentView{ACDState: telephony.AcdAvailable, Registered: true, NextEligibleAt: &until}, StateWrapUp},
		{"unavailable", telephony.AgentView{ACDState: telephony.AcdAvailable, Registered: false}, StateUnavailable},
		{"idle", telephony.AgentView{ACDState: telephony.AcdAvailable, Registered: true}, StateIdle},
	}
	for _, tc := range cases {
		got := Classify(tc.view, now)
		if got.State != tc.want {
			t.Errorf("%s: state = %q, want %q", tc.name, got.State, tc.want)
		}
	}
	ring := Classify(telephony.AgentView{ACDState: telephony.AcdAvailable, Assignment: &telephony.AcdAssignmentInfo{CallID: "call-9"}}, now)
	if ring.CallID != "call-9" {
		t.Fatalf("ringing call_id = %q", ring.CallID)
	}
	pause := Classify(telephony.AgentView{ACDState: telephony.AcdPaused, PauseReason: "break"}, now)
	if pause.PauseReason != "break" {
		t.Fatalf("pause reason = %q", pause.PauseReason)
	}
}

func TestCallsReport(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	useLocalZone(t, loc)
	from := time.Date(2026, 12, 21, 0, 0, 0, 0, loc)
	to := from.Add(3 * time.Hour)
	b0 := from
	b1 := from.Add(time.Hour)
	b2 := from.Add(2 * time.Hour)
	store := &fakeRollupStore{calls: []CallRollupRow{
		{BucketStart: b0, Direction: "inbound", Total: 1, SystemAnswered: 1, Answered: 1,
			BillSeconds: 30, AgentTalkSeconds: 20, AnsweredBillSeconds: 30, AnsweredAgentTalkSeconds: 20},
		{BucketStart: b1, Direction: "inbound", Total: 1},
		{BucketStart: b2, Direction: "outbound", Total: 1, SystemAnswered: 1, Answered: 1,
			BillSeconds: 10, AgentTalkSeconds: 5, AnsweredBillSeconds: 10, AnsweredAgentTalkSeconds: 5},
	}}
	svc := NewService(store)
	report, err := svc.Calls(context.Background(), Query{Domain: "example.com", From: from, To: to, Interval: "hour"})
	if err != nil {
		t.Fatal(err)
	}
	if report.Timezone != timebase.ZoneName() || report.Interval != "hour" || len(report.Series) != 3 {
		t.Fatalf("unexpected report shape: %+v", report)
	}
	sum := report.Summary
	if sum.Total != 3 || sum.Answered != 2 || sum.Unanswered != 1 || sum.SystemAnswered != 2 {
		t.Fatalf("unexpected summary counts: %+v", sum)
	}
	if sum.TotalBillSeconds != 40 || sum.TotalAgentTalkSeconds != 25 ||
		sum.AnsweredBillSeconds != 40 || sum.AnsweredAgentTalkSeconds != 25 ||
		!almostEqual(sum.AvgBillSeconds, 20) || !almostEqual(sum.AvgAgentTalkSeconds, 12.5) {
		t.Fatalf("unexpected summary durations: %+v", sum)
	}
	if !almostEqual(report.Series[0].AvgBillSeconds, 30) || !almostEqual(report.Series[2].AvgAgentTalkSeconds, 5) {
		t.Fatalf("unexpected bucket averages: %+v", report.Series)
	}
	if report.Series[0].Total != 1 || report.Series[0].Answered != 1 || report.Series[1].Total != 1 || report.Series[1].Unanswered != 1 || report.Series[2].Total != 1 {
		t.Fatalf("unexpected buckets: %+v", report.Series)
	}
	if report.Series[1].Bucket != "2026-12-21T01:00:00+08:00" {
		t.Fatalf("bucket label = %q", report.Series[1].Bucket)
	}
	filtered, err := svc.Calls(context.Background(), Query{Domain: "example.com", From: from, To: to, Interval: "hour", Direction: "outbound"})
	if err != nil {
		t.Fatal(err)
	}
	if filtered.Summary.Total != 1 || filtered.Summary.Answered != 1 || filtered.Summary.TotalBillSeconds != 10 {
		t.Fatalf("direction filter failed: %+v", filtered.Summary)
	}
}

func TestQueueReport(t *testing.T) {
	loc := time.UTC
	useLocalZone(t, loc)
	from := time.Date(2026, 12, 21, 0, 0, 0, 0, loc)
	to := from.Add(2 * time.Hour)
	b0 := from
	b1 := from.Add(time.Hour)
	store := &fakeRollupStore{attempts: []QueueRollupRow{
		{BucketStart: b0, QueueName: "sales", Result: "answered", Count: 1, Finished: 1,
			WaitSumSeconds: 10, WaitCount: 1, AnsweredWaitSumSeconds: 10, AnsweredCount: 1,
			AnsweredWithinTarget: 1, MaxWaitSeconds: 10},
		{BucketStart: b0, QueueName: "sales", Result: "abandoned", Count: 1, Finished: 1,
			WaitSumSeconds: 40, WaitCount: 1, MaxWaitSeconds: 40},
		{BucketStart: b1, QueueName: "support", Result: "timeout", Count: 1, Finished: 1,
			WaitSumSeconds: 60, WaitCount: 1, MaxWaitSeconds: 60},
		{BucketStart: b1, QueueName: "support", Result: "answered", Count: 1, Finished: 1,
			WaitSumSeconds: 25, WaitCount: 1, AnsweredWaitSumSeconds: 25, AnsweredCount: 1,
			AnsweredWithinTarget: 1, MaxWaitSeconds: 25},
	}}
	svc := NewService(store)
	report, err := svc.Queues(context.Background(), Query{Domain: "example.com", From: from, To: to, Interval: "hour"})
	if err != nil {
		t.Fatal(err)
	}
	sum := report.Summary
	if sum.Offered != 4 || sum.Finished != 4 || sum.Unfinished != 0 || sum.Answered != 2 || sum.Abandoned != 1 || sum.Timeout != 1 {
		t.Fatalf("unexpected queue summary: %+v", sum)
	}
	if sum.AnsweredWithinTarget != 2 || !almostEqual(sum.ServiceLevelPct, 100) || !almostEqual(sum.AnswerRatePct, 50) || !almostEqual(sum.AbandonmentRatePct, 25) {
		t.Fatalf("unexpected queue rates: %+v", sum)
	}
	if !almostEqual(sum.AvgWaitSeconds, 33.75) || !almostEqual(sum.AvgAnsweredWaitSeconds, 17.5) || sum.MaxWaitSeconds != 60 {
		t.Fatalf("unexpected wait stats: %+v", sum)
	}
	if len(report.Queues) != 2 || report.Queues[0].QueueName != "sales" || report.Queues[1].QueueName != "support" {
		t.Fatalf("unexpected queue rows: %+v", report.Queues)
	}
	sales := report.Queues[0]
	if sales.Offered != 2 || sales.Answered != 1 || sales.Abandoned != 1 || sales.Unfinished != 0 ||
		!almostEqual(sales.AvgWaitSeconds, 25) || !almostEqual(sales.ServiceLevelPct, 100) {
		t.Fatalf("unexpected sales row: %+v", sales)
	}
	support := report.Queues[1]
	if support.Offered != 2 || support.Answered != 1 || support.Timeout != 1 || !almostEqual(support.AnswerRatePct, 50) ||
		!almostEqual(support.AvgWaitSeconds, 42.5) {
		t.Fatalf("unexpected support row: %+v", support)
	}
	if len(report.Series) != 2 || report.Series[0].Offered != 2 || report.Series[1].Offered != 2 {
		t.Fatalf("unexpected queue series: %+v", report.Series)
	}
	filtered, err := svc.Queues(context.Background(), Query{Domain: "example.com", From: from, To: to, Interval: "hour", QueueName: "support"})
	if err != nil {
		t.Fatal(err)
	}
	if filtered.Summary.Offered != 2 || len(filtered.Queues) != 1 {
		t.Fatalf("queue filter failed: %+v", filtered)
	}
}

func TestAgentReportAndTimeline(t *testing.T) {
	loc := time.UTC
	useLocalZone(t, loc)
	from := time.Date(2026, 12, 21, 0, 0, 0, 0, loc)
	to := from.Add(time.Hour)
	now := to
	bucket := from
	store := &fakeRollupStore{
		fakeQueryStore: fakeQueryStore{
			users: []UserRow{
				{UserID: 1, Username: "alice", DisplayName: "Alice", Enabled: true},
				{UserID: 2, Username: "bob", DisplayName: "Bob", Enabled: true},
				{UserID: 3, Username: "carol", DisplayName: "Carol", Enabled: true},
			},
			intervals: []StateInterval{
				{ID: 1, Domain: "example.com", UserID: 1, State: StateIdle, StartedAt: from, EndedAt: from.Add(10 * time.Minute), DurationSeconds: 600},
				{ID: 2, Domain: "example.com", UserID: 1, State: StateTalking, CallID: "c1", StartedAt: from.Add(10 * time.Minute), EndedAt: from.Add(20 * time.Minute), DurationSeconds: 600},
				{ID: 3, Domain: "example.com", UserID: 1, State: StateWrapUp, StartedAt: from.Add(20 * time.Minute), EndedAt: from.Add(30 * time.Minute), DurationSeconds: 600},
				{ID: 4, Domain: "example.com", UserID: 1, State: StatePaused, PauseReason: "break", StartedAt: from.Add(30 * time.Minute), EndedAt: from.Add(40 * time.Minute), DurationSeconds: 600},
				{ID: 5, Domain: "example.com", UserID: 1, State: StateUnavailable, StartedAt: from.Add(40 * time.Minute), EndedAt: from.Add(50 * time.Minute), DurationSeconds: 600},
				{ID: 6, Domain: "example.com", UserID: 1, State: StateIdle, StartedAt: from.Add(50 * time.Minute), EndedAt: time.Time{}, LastSeenAt: to},
				{ID: 7, Domain: "example.com", UserID: 2, State: StatePaused, PauseReason: "lunch", StartedAt: from, EndedAt: to, DurationSeconds: 3600},
			},
		},
		states: []AgentStateRollupRow{
			{BucketStart: bucket, UserID: 1, State: StateIdle, DurationMillis: 1_200_000},
			{BucketStart: bucket, UserID: 1, State: StateTalking, DurationMillis: 600_000},
			{BucketStart: bucket, UserID: 1, State: StateWrapUp, DurationMillis: 600_000},
			{BucketStart: bucket, UserID: 1, State: StatePaused, PauseReason: "break", DurationMillis: 600_000},
			{BucketStart: bucket, UserID: 1, State: StateUnavailable, DurationMillis: 600_000},
			{BucketStart: bucket, UserID: 2, State: StatePaused, PauseReason: "lunch", DurationMillis: 3_600_000},
		},
		activity: []AgentActivityRollupRow{
			{BucketStart: bucket, UserID: 1, Offered: 2, Answered: 1, AnsweredCalls: 1, TalkSeconds: 300},
		},
	}
	svc := NewService(store)
	svc.now = func() time.Time { return now }
	report, err := svc.Agents(context.Background(), Query{Domain: "example.com", From: from, To: to})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Agents) != 3 {
		t.Fatalf("agents = %d: %+v", len(report.Agents), report.Agents)
	}
	alice := report.Agents[0]
	if alice.UserID != 1 || alice.LoggedInSeconds != 3600 || alice.IdleSeconds != 1200 || alice.TalkingSeconds != 600 ||
		alice.WrapUpSeconds != 600 || alice.PausedSeconds != 600 || alice.UnavailableSeconds != 600 {
		t.Fatalf("unexpected alice durations: %+v", alice)
	}
	if !almostEqual(alice.OccupancyPct, 33.33) {
		t.Fatalf("alice occupancy = %v", alice.OccupancyPct)
	}
	if alice.Offered != 2 || alice.Answered != 1 || alice.Missed != 1 || alice.AnsweredCalls != 1 || alice.TalkSeconds != 300 {
		t.Fatalf("unexpected alice call stats: %+v", alice)
	}
	if alice.PauseReasons["break"] != 600 {
		t.Fatalf("alice pause reasons = %+v", alice.PauseReasons)
	}
	bob := report.Agents[1]
	if bob.LoggedInSeconds != 3600 || bob.PausedSeconds != 3600 || bob.IdleSeconds != 0 {
		t.Fatalf("unexpected bob durations: %+v", bob)
	}
	if report.Agents[2].LoggedInSeconds != 0 {
		t.Fatalf("carol should be empty: %+v", report.Agents[2])
	}
	sum := report.Summary
	if sum.LoggedInSeconds != 7200 || sum.PausedSeconds != 4200 || !almostEqual(sum.OccupancyPct, 16.67) ||
		sum.PauseReasons["break"] != 600 || sum.PauseReasons["lunch"] != 3600 {
		t.Fatalf("unexpected agent summary: %+v", sum)
	}
	filtered, err := svc.Agents(context.Background(), Query{Domain: "example.com", From: from, To: to, UserID: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(filtered.Agents) != 1 || filtered.Agents[0].UserID != 2 {
		t.Fatalf("user filter failed: %+v", filtered.Agents)
	}
	timeline, err := svc.Timeline(context.Background(), "example.com", 1, from, to, loc)
	if err != nil {
		t.Fatal(err)
	}
	if len(timeline.Intervals) != 6 {
		t.Fatalf("timeline len = %d", len(timeline.Intervals))
	}
	last := timeline.Intervals[len(timeline.Intervals)-1]
	if !last.Open || last.DurationSeconds != 600 || last.EndedAt != "" {
		t.Fatalf("open interval timeline = %+v", last)
	}
}

func TestCallReportAnsweredAveragesExcludeUnansweredBill(t *testing.T) {
	loc := time.UTC
	useLocalZone(t, loc)
	from := time.Date(2026, 12, 21, 0, 0, 0, 0, loc)
	to := from.Add(time.Hour)
	store := &fakeRollupStore{calls: []CallRollupRow{{
		BucketStart: from, Direction: "inbound", Total: 2, SystemAnswered: 2, Answered: 1,
		BillSeconds: 140, AgentTalkSeconds: 110,
		AnsweredBillSeconds: 40, AnsweredAgentTalkSeconds: 30,
	}}}
	report, err := NewService(store).Calls(context.Background(), Query{Domain: "example.com", From: from, To: to, Interval: "hour"})
	if err != nil {
		t.Fatal(err)
	}
	if report.Summary.TotalBillSeconds != 140 || report.Summary.AnsweredBillSeconds != 40 ||
		!almostEqual(report.Summary.AvgBillSeconds, 40) || !almostEqual(report.Summary.AvgAgentTalkSeconds, 30) {
		t.Fatalf("unexpected answered averages: %+v", report.Summary)
	}
	if report.Series[0].TotalBillSeconds != 140 || !almostEqual(report.Series[0].AvgBillSeconds, 40) {
		t.Fatalf("unexpected bucket answered averages: %+v", report.Series[0])
	}
}

func TestTimelineClipsIntervalsToQueryWindow(t *testing.T) {
	loc := time.UTC
	useLocalZone(t, loc)
	from := time.Date(2026, 12, 21, 10, 0, 0, 0, loc)
	to := from.Add(10 * time.Minute)
	now := to.Add(30 * time.Minute)
	store := &fakeQueryStore{intervals: []StateInterval{
		// Closed interval spanning both boundaries: clipped to [from, to).
		{ID: 1, Domain: "example.com", UserID: 1, State: StateIdle,
			StartedAt: from.Add(-30 * time.Minute), EndedAt: to.Add(30 * time.Minute), DurationSeconds: 3600},
		// Open interval that started before the window: clipped to [from, min(now,to)).
		{ID: 2, Domain: "example.com", UserID: 1, State: StateTalking,
			StartedAt: from.Add(-5 * time.Minute), EndedAt: time.Time{}, DurationSeconds: 9999},
	}}
	svc := NewService(store)
	svc.now = func() time.Time { return now }
	report, err := svc.Timeline(context.Background(), "example.com", 1, from, to, loc)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Intervals) != 2 {
		t.Fatalf("timeline len = %d: %+v", len(report.Intervals), report.Intervals)
	}
	first := report.Intervals[0]
	if first.StartedAt != from.Format(time.RFC3339) || first.EndedAt != to.Format(time.RFC3339) ||
		first.DurationSeconds != 600 || first.Open {
		t.Fatalf("closed interval not clipped: %+v", first)
	}
	second := report.Intervals[1]
	if second.StartedAt != from.Format(time.RFC3339) || second.DurationSeconds != 600 || !second.Open ||
		second.EndedAt != "" {
		t.Fatalf("open interval not clipped: %+v", second)
	}
}
