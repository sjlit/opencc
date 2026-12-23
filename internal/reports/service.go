package reports

import (
	"context"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/sjlit/opencc/internal/timebase"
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

func location(Query) *time.Location {
	return timebase.Location()
}

func formatIn(t time.Time, loc *time.Location) string {
	if t.IsZero() {
		return ""
	}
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

func bucketIndex(buckets []time.Time, at time.Time) int {
	if len(buckets) == 0 {
		return -1
	}
	idx := sort.Search(len(buckets), func(i int) bool {
		return buckets[i].After(at)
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
	if rs, ok := s.repo.(RollupQueryStore); ok {
		return s.callsFromRollup(ctx, rs, q)
	}
	loc := location(q)
	interval := queryInterval(q)
	buckets := bucketStarts(q.From, q.To, interval, loc)
	report := CallReport{
		From:     formatIn(q.From, loc),
		To:       formatIn(q.To, loc),
		Interval: interval,
		Timezone: timebase.ZoneName(),
		Series:   make([]CallBucket, len(buckets)),
	}
	bucketAnswered := make([]int64, len(buckets))
	for i, start := range buckets {
		report.Series[i] = CallBucket{
			Bucket: start.Format(time.RFC3339),
		}
	}
	err := s.repo.ForEachCallRow(ctx, q.Domain, q.From, q.To, func(row CallRow) error {
		if q.Direction != "" && row.Direction != q.Direction {
			return nil
		}
		addCallTotals(&report.Summary, row)
		idx := bucketIndex(buckets, row.StartedAt)
		if idx >= 0 {
			addCallBucket(&report.Series[idx], row)
			if !row.FirstAgentAnsweredAt.IsZero() {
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
	if !row.AnsweredAt.IsZero() {
		summary.SystemAnswered++
	}
	summary.TotalBillSeconds += row.BillSeconds
	summary.TotalAgentTalkSeconds += row.AgentTalkSeconds
	if !row.FirstAgentAnsweredAt.IsZero() {
		summary.Answered++
		summary.AnsweredBillSeconds += row.BillSeconds
		summary.AnsweredAgentTalkSeconds += row.AgentTalkSeconds
	} else {
		summary.Unanswered++
	}
}

func addCallBucket(bucket *CallBucket, row CallRow) {
	bucket.Total++
	if !row.AnsweredAt.IsZero() {
		bucket.SystemAnswered++
	}
	bucket.TotalBillSeconds += row.BillSeconds
	bucket.TotalAgentTalkSeconds += row.AgentTalkSeconds
	if !row.FirstAgentAnsweredAt.IsZero() {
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
	if rs, ok := s.repo.(RollupQueryStore); ok {
		return s.queuesFromRollup(ctx, rs, q)
	}
	loc := location(q)
	interval := queryInterval(q)
	buckets := bucketStarts(q.From, q.To, interval, loc)
	report := QueueReport{
		From:     formatIn(q.From, loc),
		To:       formatIn(q.To, loc),
		Interval: interval,
		Timezone: timebase.ZoneName(),
		Series:   make([]QueueBucket, len(buckets)),
	}
	for i, start := range buckets {
		report.Series[i] = QueueBucket{
			Bucket:     start.Format(time.RFC3339),
			QueueStats: newQueueStats(),
		}
	}
	byQueue := make(map[string]*QueueStats)
	err := s.repo.ForEachQueueAttemptRow(ctx, q.Domain, q.From, q.To, q.QueueName, func(row QueueAttemptRow) error {
		addQueueRow(&report.Summary, row)
		if idx := bucketIndex(buckets, row.EnqueuedAt); idx >= 0 {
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
	if rs, ok := s.repo.(RollupQueryStore); ok {
		return s.agentsFromRollup(ctx, rs, q)
	}
	loc := location(q)
	now := s.clock()
	if now.After(q.To) {
		now = q.To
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
	err = s.repo.ForEachAgentInterval(ctx, q.Domain, q.UserID, q.From, q.To, func(item StateInterval) error {
		row := ensure(item.UserID)
		start := item.StartedAt
		if start.Before(q.From) {
			start = q.From
		}
		end := item.EndedAt
		if end.IsZero() || end.After(now) {
			end = now
		}
		if end.After(q.To) {
			end = q.To
		}
		if !end.After(start) {
			return nil
		}
		seconds := int64(end.Sub(start) / time.Second)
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
	err = s.repo.ForEachAgentLegRow(ctx, q.Domain, q.From, q.To, q.UserID, func(leg AgentLegRow) error {
		if strings.TrimSpace(leg.QueueAttemptID) == "" && strings.TrimSpace(leg.QueueName) == "" {
			return nil
		}
		row := ensure(leg.UserID)
		row.Offered++
		if !leg.AnsweredAt.IsZero() {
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
		Timezone: timebase.ZoneName(),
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
	now := s.clock()
	report := TimelineReport{
		UserID:    userID,
		From:      formatIn(from, loc),
		To:        formatIn(to, loc),
		Intervals: make([]TimelineInterval, 0),
	}
	err := s.repo.ForEachAgentInterval(ctx, domain, userID, from, to, func(item StateInterval) error {
		startedAt := item.StartedAt
		if startedAt.Before(from) {
			startedAt = from
		}
		if !startedAt.Before(to) {
			return nil
		}
		endedAt := item.EndedAt
		open := endedAt.IsZero()
		if open {
			endedAt = now
		}
		if endedAt.After(to) {
			endedAt = to
		}
		if !endedAt.After(startedAt) {
			return nil
		}
		duration := int64(endedAt.Sub(startedAt) / time.Second)
		endedText := ""
		if !open {
			endedText = formatIn(endedAt, loc)
		}
		report.Intervals = append(report.Intervals, TimelineInterval{
			ID:              item.ID,
			DeviceNumber:    item.DeviceNumber,
			State:           item.State,
			PauseReason:     item.PauseReason,
			CallID:          item.CallID,
			StartedAt:       formatIn(startedAt, loc),
			EndedAt:         endedText,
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

// rawRange is one raw-fact slice of a report window. Raw reads are needed
// for windows that do not align to system-time-zone hour boundaries and for
// the not-yet-complete current hour.
type rawRange struct {
	from time.Time
	to   time.Time
}

// ceilHour returns the start of the system-time-zone hour if t is exactly on
// an hour boundary, otherwise the start of the following hour.
func ceilHour(t time.Time) time.Time {
	local := timebase.In(t)
	start := timebase.StartOfHour(local)
	if start.Equal(local) {
		return start
	}
	return time.Date(local.Year(), local.Month(), local.Day(), local.Hour()+1, 0, 0, 0, timebase.Location())
}

// rollupPlan returns the completed whole-hour range covered by rollups and
// the raw ranges needed for partial boundary hours and the current hour.
// Hourly rollups cannot answer partial-hour queries without over- or
// under-counting, so those edges always come from raw facts.
func (s *Service) rollupPlan(q Query) (rollupFrom, rollupTo time.Time, raw []rawRange) {
	if !q.From.Before(q.To) {
		return time.Time{}, time.Time{}, nil
	}
	from := timebase.In(q.From)
	to := timebase.In(q.To)
	rollupFrom = ceilHour(from)
	rollupTo = timebase.StartOfHour(to)
	curStart := timebase.StartOfHour(s.clock())
	if rollupTo.After(curStart) {
		rollupTo = curStart
	}
	if !rollupFrom.Before(rollupTo) {
		return time.Time{}, time.Time{}, []rawRange{{from: from, to: to}}
	}
	if from.Before(rollupFrom) {
		raw = append(raw, rawRange{from: from, to: rollupFrom})
	}
	if rollupTo.Before(to) {
		raw = append(raw, rawRange{from: rollupTo, to: to})
	}
	return rollupFrom, rollupTo, raw
}

func (s *Service) callsFromRollup(ctx context.Context, rs RollupQueryStore, q Query) (CallReport, error) {
	loc := location(q)
	interval := queryInterval(q)
	buckets := bucketStarts(q.From, q.To, interval, loc)
	report := CallReport{
		From:     formatIn(q.From, loc),
		To:       formatIn(q.To, loc),
		Interval: interval,
		Timezone: timebase.ZoneName(),
		Series:   make([]CallBucket, len(buckets)),
	}
	bucketAnswered := make([]int64, len(buckets))
	for i, start := range buckets {
		report.Series[i] = CallBucket{Bucket: start.Format(time.RFC3339)}
	}
	addRollup := func(row CallRollupRow) {
		summary := &report.Summary
		summary.Total += row.Total
		summary.SystemAnswered += row.SystemAnswered
		summary.Answered += row.Answered
		summary.Unanswered += row.Total - row.Answered
		summary.TotalBillSeconds += row.BillSeconds
		summary.TotalAgentTalkSeconds += row.AgentTalkSeconds
		summary.AnsweredBillSeconds += row.AnsweredBillSeconds
		summary.AnsweredAgentTalkSeconds += row.AnsweredAgentTalkSeconds
		idx := bucketIndex(buckets, row.BucketStart)
		if idx >= 0 {
			b := &report.Series[idx]
			b.Total += row.Total
			b.SystemAnswered += row.SystemAnswered
			b.Answered += row.Answered
			b.Unanswered += row.Total - row.Answered
			b.TotalBillSeconds += row.BillSeconds
			b.TotalAgentTalkSeconds += row.AgentTalkSeconds
			b.AnsweredBillSeconds += row.AnsweredBillSeconds
			b.AnsweredAgentTalkSeconds += row.AnsweredAgentTalkSeconds
			bucketAnswered[idx] += row.Answered
		}
	}
	rollupFrom, rollupTo, rawRanges := s.rollupPlan(q)
	if rollupFrom.Before(rollupTo) {
		if err := rs.ForEachCallRollup(ctx, q.Domain, rollupFrom, rollupTo, q.Direction, func(row CallRollupRow) error {
			addRollup(row)
			return nil
		}); err != nil {
			return CallReport{}, err
		}
	}
	for _, raw := range rawRanges {
		if !raw.from.Before(raw.to) {
			continue
		}
		err := s.repo.ForEachCallRow(ctx, q.Domain, raw.from, raw.to, func(row CallRow) error {
			if q.Direction != "" && row.Direction != q.Direction {
				return nil
			}
			addCallTotals(&report.Summary, row)
			idx := bucketIndex(buckets, row.StartedAt)
			if idx >= 0 {
				addCallBucket(&report.Series[idx], row)
				if !row.FirstAgentAnsweredAt.IsZero() {
					bucketAnswered[idx]++
				}
			}
			return nil
		})
		if err != nil {
			return CallReport{}, err
		}
	}
	for i := range report.Series {
		report.Series[i].AvgBillSeconds = average(report.Series[i].AnsweredBillSeconds, bucketAnswered[i])
		report.Series[i].AvgAgentTalkSeconds = average(report.Series[i].AnsweredAgentTalkSeconds, bucketAnswered[i])
	}
	report.Summary.AvgBillSeconds = average(report.Summary.AnsweredBillSeconds, report.Summary.Answered)
	report.Summary.AvgAgentTalkSeconds = average(report.Summary.AnsweredAgentTalkSeconds, report.Summary.Answered)
	return report, nil
}

func addQueueRollup(stats *QueueStats, row QueueRollupRow) {
	stats.Offered += row.Count
	stats.Finished += row.Finished
	stats.Unfinished += row.Count - row.Finished
	if stats.ByResult == nil {
		stats.ByResult = make(map[string]int64)
	}
	result := strings.ToLower(strings.TrimSpace(row.Result))
	if result == "" {
		result = "unknown"
	}
	stats.ByResult[result] += row.Count
	switch result {
	case "answered":
		stats.Answered += row.AnsweredCount
	case "abandoned":
		stats.Abandoned += row.Count
	case "timeout":
		stats.Timeout += row.Count
	case "overflow":
		stats.Overflow += row.Count
	case "unavailable":
		stats.Unavailable += row.Count
	case "canceled":
		stats.Canceled += row.Count
	case "node_restart":
		stats.NodeRestart += row.Count
	case "interrupted":
		stats.Interrupted += row.Count
	default:
		stats.Other += row.Count
	}
	stats.AnsweredWithinTarget += row.AnsweredWithinTarget
	stats.answeredWaitSum += row.AnsweredWaitSumSeconds
	stats.waitSum += row.WaitSumSeconds
	stats.waitCount += row.WaitCount
	if row.MaxWaitSeconds > stats.MaxWaitSeconds {
		stats.MaxWaitSeconds = row.MaxWaitSeconds
	}
}

func (s *Service) queuesFromRollup(ctx context.Context, rs RollupQueryStore, q Query) (QueueReport, error) {
	loc := location(q)
	interval := queryInterval(q)
	buckets := bucketStarts(q.From, q.To, interval, loc)
	report := QueueReport{
		From:     formatIn(q.From, loc),
		To:       formatIn(q.To, loc),
		Interval: interval,
		Timezone: timebase.ZoneName(),
		Series:   make([]QueueBucket, len(buckets)),
	}
	for i, start := range buckets {
		report.Series[i] = QueueBucket{Bucket: start.Format(time.RFC3339), QueueStats: newQueueStats()}
	}
	byQueue := make(map[string]*QueueStats)
	addRollup := func(row QueueRollupRow) {
		addQueueRollup(&report.Summary, row)
		if idx := bucketIndex(buckets, row.BucketStart); idx >= 0 {
			addQueueRollup(&report.Series[idx].QueueStats, row)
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
		addQueueRollup(stats, row)
	}
	rollupFrom, rollupTo, rawRanges := s.rollupPlan(q)
	if rollupFrom.Before(rollupTo) {
		if err := rs.ForEachQueueRollup(ctx, q.Domain, rollupFrom, rollupTo, q.QueueName, func(row QueueRollupRow) error {
			addRollup(row)
			return nil
		}); err != nil {
			return QueueReport{}, err
		}
	}
	for _, raw := range rawRanges {
		if !raw.from.Before(raw.to) {
			continue
		}
		err := s.repo.ForEachQueueAttemptRow(ctx, q.Domain, raw.from, raw.to, q.QueueName, func(row QueueAttemptRow) error {
			addQueueRow(&report.Summary, row)
			if idx := bucketIndex(buckets, row.EnqueuedAt); idx >= 0 {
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

func (s *Service) agentsFromRollup(ctx context.Context, rs RollupQueryStore, q Query) (AgentReport, error) {
	loc := location(q)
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
	stateMillis := make(map[uint64]map[string]int64)
	pauseMillis := make(map[uint64]map[string]int64)
	addState := func(userID uint64, state, pauseReason string, millis int64) {
		if millis <= 0 {
			return
		}
		if stateMillis[userID] == nil {
			stateMillis[userID] = make(map[string]int64)
		}
		stateMillis[userID][state] += millis
		if state == StatePaused {
			if pauseMillis[userID] == nil {
				pauseMillis[userID] = make(map[string]int64)
			}
			pauseMillis[userID][pauseReason] += millis
		}
	}
	rollupFrom, rollupTo, rawRanges := s.rollupPlan(q)
	if rollupFrom.Before(rollupTo) {
		err := rs.ForEachAgentStateRollup(ctx, q.Domain, q.UserID, rollupFrom, rollupTo, func(row AgentStateRollupRow) error {
			ensure(row.UserID)
			addState(row.UserID, row.State, row.PauseReason, row.DurationMillis)
			return nil
		})
		if err != nil {
			return AgentReport{}, err
		}
		err = rs.ForEachAgentActivityRollup(ctx, q.Domain, q.UserID, rollupFrom, rollupTo, func(row AgentActivityRollupRow) error {
			work := ensure(row.UserID)
			work.Offered += row.Offered
			work.Answered += row.Answered
			work.AnsweredCalls += row.AnsweredCalls
			work.TalkSeconds += row.TalkSeconds
			return nil
		})
		if err != nil {
			return AgentReport{}, err
		}
	}
	rawAnsweredCalls := make(map[uint64]map[string]struct{})
	for _, raw := range rawRanges {
		if !raw.from.Before(raw.to) {
			continue
		}
		now := s.clock()
		if now.After(raw.to) {
			now = raw.to
		}
		err := s.repo.ForEachAgentInterval(ctx, q.Domain, q.UserID, raw.from, raw.to, func(item StateInterval) error {
			ensure(item.UserID)
			start := item.StartedAt
			if start.Before(raw.from) {
				start = raw.from
			}
			end := item.EndedAt
			if end.IsZero() || end.After(now) {
				end = now
			}
			if end.After(raw.to) {
				end = raw.to
			}
			if end.After(start) {
				addState(item.UserID, item.State, item.PauseReason, end.Sub(start).Milliseconds())
			}
			return nil
		})
		if err != nil {
			return AgentReport{}, err
		}
		err = s.repo.ForEachAgentLegRow(ctx, q.Domain, raw.from, raw.to, q.UserID, func(leg AgentLegRow) error {
			if strings.TrimSpace(leg.QueueAttemptID) == "" && strings.TrimSpace(leg.QueueName) == "" {
				return nil
			}
			row := ensure(leg.UserID)
			row.Offered++
			if !leg.AnsweredAt.IsZero() {
				row.Answered++
				row.TalkSeconds += leg.BillSeconds
				if leg.CallID != "" {
					if rawAnsweredCalls[leg.UserID] == nil {
						rawAnsweredCalls[leg.UserID] = make(map[string]struct{})
					}
					rawAnsweredCalls[leg.UserID][leg.CallID] = struct{}{}
				}
			}
			return nil
		})
		if err != nil {
			return AgentReport{}, err
		}
	}
	for userID, calls := range rawAnsweredCalls {
		ensure(userID).AnsweredCalls += int64(len(calls))
	}
	if counter, ok := s.repo.(AnsweredCallsCounter); ok {
		counts, err := counter.CountAnsweredCalls(ctx, q.Domain, q.From, q.To, q.UserID)
		if err != nil {
			return AgentReport{}, err
		}
		for _, id := range order {
			byUser[id].AnsweredCalls = counts[id]
		}
	}
	for userID, states := range stateMillis {
		row := ensure(userID)
		for state, millis := range states {
			seconds := millis / 1000
			switch state {
			case StateIdle:
				row.IdleSeconds += seconds
			case StateUnavailable:
				row.UnavailableSeconds += seconds
			case StatePaused:
				row.PausedSeconds += seconds
			case StateRinging:
				row.RingingSeconds += seconds
			case StateTalking:
				row.TalkingSeconds += seconds
			case StateWrapUp:
				row.WrapUpSeconds += seconds
			default:
				continue
			}
			row.LoggedInSeconds += seconds
		}
		for reason, millis := range pauseMillis[userID] {
			reason = strings.TrimSpace(reason)
			if reason == "" {
				reason = "unspecified"
			}
			row.PauseReasons[reason] += millis / 1000
		}
	}
	sort.Slice(order, func(i, j int) bool { return order[i] < order[j] })
	report := AgentReport{
		From:     formatIn(q.From, loc),
		To:       formatIn(q.To, loc),
		Timezone: timebase.ZoneName(),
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
