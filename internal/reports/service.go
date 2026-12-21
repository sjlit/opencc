package reports

import (
	"context"
	"math"
	"sort"
	"strings"
	"time"
)

// Service computes reports from persisted rows.
type Service struct {
	repo QueryStore
	now  func() time.Time
}

func NewService(repo QueryStore) *Service {
	return &Service{repo: repo, now: time.Now}
}

func (s *Service) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func location(q Query) *time.Location {
	if q.Timezone != nil {
		return q.Timezone
	}
	return time.Local
}

func formatIn(t time.Time, loc *time.Location) string {
	return t.In(loc).Format(time.RFC3339)
}

func queryInterval(q Query) string {
	if strings.TrimSpace(q.Interval) == "day" {
		return "day"
	}
	return "hour"
}

// bucketStarts returns every bucket start covering [from, to) in loc.
func bucketStarts(from, to time.Time, interval string, loc *time.Location) []time.Time {
	if !from.Before(to) {
		return nil
	}
	local := from.In(loc)
	var cursor time.Time
	if interval == "day" {
		cursor = time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
	} else {
		cursor = time.Date(local.Year(), local.Month(), local.Day(), local.Hour(), 0, 0, 0, loc)
	}
	result := make([]time.Time, 0, 32)
	for cursor.Before(to) {
		result = append(result, cursor)
		if interval == "day" {
			cursor = cursor.AddDate(0, 0, 1)
		} else {
			// Rebuild from wall-clock fields so DST transitions stay aligned.
			next := cursor.Add(time.Hour)
			cursor = time.Date(next.Year(), next.Month(), next.Day(), next.Hour(), 0, 0, 0, loc)
			if !cursor.After(result[len(result)-1]) {
				cursor = result[len(result)-1].Add(time.Hour)
			}
		}
		if len(result) > 20000 {
			break
		}
	}
	return result
}

func bucketIndex(buckets []time.Time, epoch int64) int {
	if len(buckets) == 0 {
		return -1
	}
	idx := sort.Search(len(buckets), func(i int) bool {
		return buckets[i].Unix() > epoch
	}) - 1
	if idx < 0 {
		return 0
	}
	if idx >= len(buckets) {
		return len(buckets) - 1
	}
	return idx
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

func percent(part, total int64) float64 {
	if total <= 0 {
		return 0
	}
	return round2(float64(part) * 100 / float64(total))
}

func average(total, count int64) float64 {
	if count <= 0 {
		return 0
	}
	return round2(float64(total) / float64(count))
}

// Calls builds the call volume report. Rows are streamed from the store and
// aggregated in a single pass.
func (s *Service) Calls(ctx context.Context, q Query) (CallReport, error) {
	loc := location(q)
	interval := queryInterval(q)
	fromEpoch, toEpoch := q.From.Unix(), q.To.Unix()
	buckets := bucketStarts(q.From, q.To, interval, loc)
	report := CallReport{
		From:     formatIn(q.From, loc),
		To:       formatIn(q.To, loc),
		Interval: interval,
		Timezone: loc.String(),
		Series:   make([]CallBucket, len(buckets)),
	}
	bucketAnswered := make([]int64, len(buckets))
	for i, start := range buckets {
		report.Series[i] = CallBucket{
			Bucket:           start.Format(time.RFC3339),
			BucketStartEpoch: start.Unix(),
		}
	}
	err := s.repo.ForEachCallRow(ctx, q.Domain, fromEpoch, toEpoch, func(row CallRow) error {
		if q.Direction != "" && row.Direction != q.Direction {
			return nil
		}
		addCallTotals(&report.Summary, row)
		idx := bucketIndex(buckets, row.StartedEpoch)
		if idx >= 0 {
			addCallBucket(&report.Series[idx], row)
			if row.FirstAgentAnsweredEpoch > 0 {
				bucketAnswered[idx]++
			}
		}
		return nil
	})
	if err != nil {
		return CallReport{}, err
	}
	for i := range report.Series {
		report.Series[i].AvgBillSeconds = average(report.Series[i].AnsweredBillSeconds, bucketAnswered[i])
		report.Series[i].AvgAgentTalkSeconds = average(report.Series[i].AnsweredAgentTalkSeconds, bucketAnswered[i])
	}
	report.Summary.AvgBillSeconds = average(report.Summary.AnsweredBillSeconds, report.Summary.Answered)
	report.Summary.AvgAgentTalkSeconds = average(report.Summary.AnsweredAgentTalkSeconds, report.Summary.Answered)
	return report, nil
}

func addCallTotals(summary *CallSummary, row CallRow) {
	summary.Total++
	if row.AnsweredEpoch > 0 {
		summary.SystemAnswered++
	}
	summary.TotalBillSeconds += row.BillSeconds
	summary.TotalAgentTalkSeconds += row.AgentTalkSeconds
	if row.FirstAgentAnsweredEpoch > 0 {
		summary.Answered++
		summary.AnsweredBillSeconds += row.BillSeconds
		summary.AnsweredAgentTalkSeconds += row.AgentTalkSeconds
	} else {
		summary.Unanswered++
	}
}

func addCallBucket(bucket *CallBucket, row CallRow) {
	bucket.Total++
	if row.AnsweredEpoch > 0 {
		bucket.SystemAnswered++
	}
	bucket.TotalBillSeconds += row.BillSeconds
	bucket.TotalAgentTalkSeconds += row.AgentTalkSeconds
	if row.FirstAgentAnsweredEpoch > 0 {
		bucket.Answered++
		bucket.AnsweredBillSeconds += row.BillSeconds
		bucket.AnsweredAgentTalkSeconds += row.AgentTalkSeconds
	} else {
		bucket.Unanswered++
	}
}

// Queues builds the queue/SLA report. Rows are streamed and aggregated into
// the overall summary, per-queue rows and time buckets in one pass.
func (s *Service) Queues(ctx context.Context, q Query) (QueueReport, error) {
	loc := location(q)
	interval := queryInterval(q)
	fromEpoch, toEpoch := q.From.Unix(), q.To.Unix()
	buckets := bucketStarts(q.From, q.To, interval, loc)
	report := QueueReport{
		From:     formatIn(q.From, loc),
		To:       formatIn(q.To, loc),
		Interval: interval,
		Timezone: loc.String(),
		Series:   make([]QueueBucket, len(buckets)),
	}
	for i, start := range buckets {
		report.Series[i] = QueueBucket{
			Bucket:           start.Format(time.RFC3339),
			BucketStartEpoch: start.Unix(),
			QueueStats:       newQueueStats(),
		}
	}
	byQueue := make(map[string]*QueueStats)
	err := s.repo.ForEachQueueAttemptRow(ctx, q.Domain, fromEpoch, toEpoch, q.QueueName, func(row QueueAttemptRow) error {
		addQueueRow(&report.Summary, row)
		if idx := bucketIndex(buckets, row.EnqueuedEpoch); idx >= 0 {
			addQueueRow(&report.Series[idx].QueueStats, row)
		}
		name := strings.TrimSpace(row.QueueName)
		if name == "" {
			name = "(unknown)"
		}
		stats := byQueue[name]
		if stats == nil {
			initial := newQueueStats()
			stats = &initial
			byQueue[name] = stats
		}
		addQueueRow(stats, row)
		return nil
	})
	if err != nil {
		return QueueReport{}, err
	}
	report.Summary.finalize()
	for i := range report.Series {
		report.Series[i].QueueStats.finalize()
	}
	names := make([]string, 0, len(byQueue))
	for name := range byQueue {
		names = append(names, name)
	}
	sort.Strings(names)
	report.Queues = make([]QueueRow, 0, len(names))
	for _, name := range names {
		stats := byQueue[name]
		stats.finalize()
		report.Queues = append(report.Queues, QueueRow{QueueName: name, QueueStats: *stats})
	}
	return report, nil
}

func newQueueStats() QueueStats {
	return QueueStats{ByResult: make(map[string]int64)}
}

func addQueueRow(stats *QueueStats, row QueueAttemptRow) {
	stats.Offered++
	if row.Finished {
		stats.Finished++
	} else {
		stats.Unfinished++
	}
	if stats.ByResult == nil {
		stats.ByResult = make(map[string]int64)
	}
	result := strings.ToLower(strings.TrimSpace(row.Result))
	if result == "" {
		result = "unknown"
	}
	stats.ByResult[result]++
	switch result {
	case "answered":
		stats.Answered++
		if row.ServiceLevelTargetSeconds > 0 && row.WaitSeconds <= row.ServiceLevelTargetSeconds {
			stats.AnsweredWithinTarget++
		}
	case "abandoned":
		stats.Abandoned++
	case "timeout":
		stats.Timeout++
	case "overflow":
		stats.Overflow++
	case "unavailable":
		stats.Unavailable++
	case "canceled":
		stats.Canceled++
	case "node_restart":
		stats.NodeRestart++
	case "interrupted":
		stats.Interrupted++
	default:
		stats.Other++
	}
	if result == "answered" {
		stats.answeredWaitSum += row.WaitSeconds
	}
	if row.Finished {
		stats.waitSum += row.WaitSeconds
		stats.waitCount++
		if row.WaitSeconds > stats.MaxWaitSeconds {
			stats.MaxWaitSeconds = row.WaitSeconds
		}
	}
}

// finalize derives percentages and averages after all rows were added.
func (q *QueueStats) finalize() {
	q.ServiceLevelPct = percent(q.AnsweredWithinTarget, q.Answered)
	q.AnswerRatePct = percent(q.Answered, q.Offered)
	q.AbandonmentRatePct = percent(q.Abandoned, q.Offered)
	q.AvgWaitSeconds = average(q.waitSum, q.waitCount)
	q.AvgAnsweredWaitSeconds = average(q.answeredWaitSum, q.Answered)
	if len(q.ByResult) == 0 {
		q.ByResult = nil
	}
}

// Agents builds the agent occupancy/activity report. State intervals and CDR
// legs are streamed and accumulated per user.
func (s *Service) Agents(ctx context.Context, q Query) (AgentReport, error) {
	loc := location(q)
	fromEpoch, toEpoch := q.From.Unix(), q.To.Unix()
	nowEpoch := s.clock().Unix()
	if nowEpoch > toEpoch {
		nowEpoch = toEpoch
	}
	users, err := s.repo.ReportAgentUsers(ctx, q.Domain)
	if err != nil {
		return AgentReport{}, err
	}
	byUser := make(map[uint64]*AgentRow)
	order := make([]uint64, 0)
	ensure := func(id uint64) *AgentRow {
		if row, ok := byUser[id]; ok {
			return row
		}
		row := &AgentRow{UserID: id, PauseReasons: make(map[string]int64)}
		byUser[id] = row
		order = append(order, id)
		return row
	}
	for _, user := range users {
		if q.UserID > 0 && user.UserID != q.UserID {
			continue
		}
		row := ensure(user.UserID)
		row.Username = user.Username
		row.DisplayName = user.DisplayName
	}
	err = s.repo.ForEachAgentInterval(ctx, q.Domain, q.UserID, fromEpoch, toEpoch, func(item StateInterval) error {
		row := ensure(item.UserID)
		start := item.StartedEpoch
		if start < fromEpoch {
			start = fromEpoch
		}
		end := item.EndedEpoch
		if end == 0 || end > nowEpoch {
			end = nowEpoch
		}
		if end > toEpoch {
			end = toEpoch
		}
		if end <= start {
			return nil
		}
		seconds := end - start
		switch item.State {
		case StateIdle:
			row.IdleSeconds += seconds
		case StateUnavailable:
			row.UnavailableSeconds += seconds
		case StatePaused:
			row.PausedSeconds += seconds
			reason := strings.TrimSpace(item.PauseReason)
			if reason == "" {
				reason = "unspecified"
			}
			row.PauseReasons[reason] += seconds
		case StateRinging:
			row.RingingSeconds += seconds
		case StateTalking:
			row.TalkingSeconds += seconds
		case StateWrapUp:
			row.WrapUpSeconds += seconds
		default:
			return nil
		}
		row.LoggedInSeconds += seconds
		return nil
	})
	if err != nil {
		return AgentReport{}, err
	}
	answeredCalls := make(map[uint64]map[string]struct{})
	err = s.repo.ForEachAgentLegRow(ctx, q.Domain, fromEpoch, toEpoch, q.UserID, func(leg AgentLegRow) error {
		if strings.TrimSpace(leg.QueueAttemptID) == "" && strings.TrimSpace(leg.QueueName) == "" {
			return nil
		}
		row := ensure(leg.UserID)
		row.Offered++
		if leg.AnsweredEpoch > 0 {
			row.Answered++
			row.TalkSeconds += leg.BillSeconds
			if answeredCalls[leg.UserID] == nil {
				answeredCalls[leg.UserID] = make(map[string]struct{})
			}
			if leg.CallID != "" {
				answeredCalls[leg.UserID][leg.CallID] = struct{}{}
			}
		}
		return nil
	})
	if err != nil {
		return AgentReport{}, err
	}
	sort.Slice(order, func(i, j int) bool { return order[i] < order[j] })
	report := AgentReport{
		From:     formatIn(q.From, loc),
		To:       formatIn(q.To, loc),
		Timezone: loc.String(),
		Agents:   make([]AgentRow, 0, len(order)),
	}
	summary := &report.Summary
	summary.PauseReasons = make(map[string]int64)
	totalLoggedIn, totalOccupied := int64(0), int64(0)
	for _, id := range order {
		row := byUser[id]
		if row.Offered > row.Answered {
			row.Missed = row.Offered - row.Answered
		}
		if len(answeredCalls[id]) > 0 {
			row.AnsweredCalls = int64(len(answeredCalls[id]))
		}
		occupied := row.RingingSeconds + row.TalkingSeconds + row.WrapUpSeconds
		row.OccupancyPct = percent(occupied, row.LoggedInSeconds)
		if len(row.PauseReasons) == 0 {
			row.PauseReasons = nil
		}
		report.Agents = append(report.Agents, *row)

		summary.LoggedInSeconds += row.LoggedInSeconds
		summary.IdleSeconds += row.IdleSeconds
		summary.UnavailableSeconds += row.UnavailableSeconds
		summary.PausedSeconds += row.PausedSeconds
		summary.RingingSeconds += row.RingingSeconds
		summary.TalkingSeconds += row.TalkingSeconds
		summary.WrapUpSeconds += row.WrapUpSeconds
		summary.Offered += row.Offered
		summary.Answered += row.Answered
		summary.Missed += row.Missed
		summary.AnsweredCalls += row.AnsweredCalls
		summary.TalkSeconds += row.TalkSeconds
		for reason, seconds := range row.PauseReasons {
			summary.PauseReasons[reason] += seconds
		}
		totalLoggedIn += row.LoggedInSeconds
		totalOccupied += occupied
	}
	summary.OccupancyPct = percent(totalOccupied, totalLoggedIn)
	if len(summary.PauseReasons) == 0 {
		summary.PauseReasons = nil
	}
	return report, nil
}

// Timeline returns persisted agent state intervals overlapping the range.
func (s *Service) Timeline(ctx context.Context, domain string, userID uint64, from, to time.Time, loc *time.Location) (TimelineReport, error) {
	if loc == nil {
		loc = time.Local
	}
	nowEpoch := s.clock().Unix()
	fromEpoch, toEpoch := from.Unix(), to.Unix()
	report := TimelineReport{
		UserID:    userID,
		From:      formatIn(from, loc),
		To:        formatIn(to, loc),
		Intervals: make([]TimelineInterval, 0),
	}
	err := s.repo.ForEachAgentInterval(ctx, domain, userID, fromEpoch, toEpoch, func(item StateInterval) error {
		startedEpoch := item.StartedEpoch
		if startedEpoch < fromEpoch {
			startedEpoch = fromEpoch
		}
		if startedEpoch >= toEpoch {
			return nil
		}
		endedEpoch := item.EndedEpoch
		open := endedEpoch == 0
		if open {
			endedEpoch = nowEpoch
		}
		if endedEpoch > toEpoch {
			endedEpoch = toEpoch
		}
		if endedEpoch <= startedEpoch {
			return nil
		}
		duration := endedEpoch - startedEpoch
		endedAt := ""
		if !open {
			endedAt = formatIn(time.Unix(endedEpoch, 0), loc)
		}
		report.Intervals = append(report.Intervals, TimelineInterval{
			ID:              item.ID,
			DeviceNumber:    item.DeviceNumber,
			State:           item.State,
			PauseReason:     item.PauseReason,
			CallID:          item.CallID,
			StartedAt:       formatIn(time.Unix(startedEpoch, 0), loc),
			StartedEpoch:    startedEpoch,
			EndedAt:         endedAt,
			EndedEpoch:      endedEpoch,
			DurationSeconds: duration,
			Open:            open,
			EndReason:       item.EndReason,
		})
		return nil
	})
	if err != nil {
		return TimelineReport{}, err
	}
	return report, nil
}
