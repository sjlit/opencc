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

// Calls builds the call volume report from pre-aggregated hourly rollups.
func (s *Service) Calls(ctx context.Context, q Query) (CallReport, error) {
	rs, ok := s.repo.(RollupQueryStore)
	if !ok {
		return CallReport{}, ErrReportStoreUnavailable
	}
	return s.callsFromRollup(ctx, rs, q)
}

// Queues builds the queue/SLA report from pre-aggregated hourly rollups.
func (s *Service) Queues(ctx context.Context, q Query) (QueueReport, error) {
	rs, ok := s.repo.(RollupQueryStore)
	if !ok {
		return QueueReport{}, ErrReportStoreUnavailable
	}
	return s.queuesFromRollup(ctx, rs, q)
}

func newQueueStats() QueueStats {
	return QueueStats{ByResult: make(map[string]int64)}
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

// Agents builds the agent occupancy/activity report from hourly rollups.
func (s *Service) Agents(ctx context.Context, q Query) (AgentReport, error) {
	rs, ok := s.repo.(RollupQueryStore)
	if !ok {
		return AgentReport{}, ErrReportStoreUnavailable
	}
	return s.agentsFromRollup(ctx, rs, q)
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

// ceilHour returns the start of the system-time-zone hour if t is exactly on
// an hour boundary, otherwise the start of the following hour.
func ceilHour(t time.Time) time.Time {
	local := timebase.In(t)
	start := timebase.StartOfHour(local)
	if start.Equal(local) {
		return start
	}
	return timebase.NextHour(local)
}

type resolvedReportWindow struct {
	from      time.Time
	to        time.Time
	dataUntil time.Time
	truncated bool
}

// resolveReportWindow normalizes a request to complete closed hours. The
// production store additionally clamps to the published [StartAt, DataUntil)
// window and refuses ranges containing an unpublished historical bucket.
func (s *Service) resolveReportWindow(ctx context.Context, kind string, q Query) (resolvedReportWindow, error) {
	loc := timebase.Location()
	requestedFrom := timebase.In(q.From)
	requestedTo := timebase.In(q.To)
	normalizedFrom := ceilHour(requestedFrom)
	normalizedTo := timebase.StartOfHour(requestedTo)
	closed := timebase.StartOfHour(s.clock())
	if normalizedTo.After(closed) {
		normalizedTo = closed
	}
	from := normalizedFrom
	to := normalizedTo
	dataUntil := normalizedTo
	if ws, ok := s.repo.(ReportWindowStore); ok {
		window, err := ws.ReportWindow(ctx, kind, q.Domain, s.clock())
		if err != nil {
			return resolvedReportWindow{}, err
		}
		if !window.Initialized {
			return resolvedReportWindow{}, &RecomputingError{
				Kind:       kind,
				Domain:     q.Domain,
				RetryAfter: 2 * time.Second,
			}
		}
		dataUntil = timebase.In(window.DataUntil)
		startAt := timebase.In(window.StartAt)
		if normalizedFrom.Before(normalizedTo) && !normalizedTo.After(startAt) {
			// The whole request lies before the published start boundary.
			// If historical backfill rows are still pending, report that
			// instead of returning an apparently empty successful report.
			if window.Backfilling {
				return resolvedReportWindow{}, &RecomputingError{
					Kind:       kind,
					Domain:     q.Domain,
					Buckets:    []time.Time{normalizedFrom},
					RetryAfter: 2 * time.Second,
				}
			}
		}
		if from.Before(startAt) {
			from = startAt
		}
		if to.After(dataUntil) {
			to = dataUntil
		}
		if from.Before(to) {
			pending, err := ws.PendingBuckets(ctx, kind, q.Domain, from, to)
			if err != nil {
				return resolvedReportWindow{}, err
			}
			if len(pending) > 0 {
				return resolvedReportWindow{}, &RecomputingError{
					Kind:       kind,
					Domain:     q.Domain,
					Buckets:    pending,
					RetryAfter: 2 * time.Second,
				}
			}
		}
	}
	if dataUntil.IsZero() {
		dataUntil = to
	}
	if !from.Before(to) {
		from = to
	}
	return resolvedReportWindow{
		from:      from.In(loc),
		to:        to.In(loc),
		dataUntil: dataUntil.In(loc),
		truncated: to.Before(requestedTo) || from.After(normalizedFrom),
	}, nil
}

type bucketStateSnapshot map[time.Time]RollupBucketState

func (s *Service) snapshotBucketStates(
	ctx context.Context,
	kind, domain string,
	from, to time.Time,
) (bucketStateSnapshot, bool, error) {
	store, ok := s.repo.(RollupStateStore)
	if !ok || !from.Before(to) {
		return nil, false, nil
	}
	rows, err := store.RollupBucketStates(ctx, kind, domain, from, to)
	if err != nil {
		return nil, true, err
	}
	snapshot := make(bucketStateSnapshot, len(rows))
	for _, row := range rows {
		snapshot[timebase.StartOfHour(row.BucketStart)] = row
	}
	return snapshot, true, nil
}

func verifyBucketStates(
	ctx context.Context,
	repo QueryStore,
	kind, domain string,
	from, to time.Time,
	before bucketStateSnapshot,
	tracked bool,
) error {
	if !tracked {
		return nil
	}
	store, ok := repo.(RollupStateStore)
	if !ok {
		return nil
	}
	rows, err := store.RollupBucketStates(ctx, kind, domain, from, to)
	if err != nil {
		return err
	}
	after := make(bucketStateSnapshot, len(rows))
	for _, row := range rows {
		after[timebase.StartOfHour(row.BucketStart)] = row
	}
	changed := make([]time.Time, 0)
	for bucket, prev := range before {
		next, ok := after[bucket]
		if !ok || next.Status != "ready" || next.BuiltRevision != next.Revision ||
			next.Status != prev.Status || next.Revision != prev.Revision || next.BuiltRevision != prev.BuiltRevision {
			changed = append(changed, bucket)
		}
	}
	for bucket := range after {
		if _, ok := before[bucket]; !ok {
			changed = append(changed, bucket)
		}
	}
	if len(changed) == 0 {
		return nil
	}
	sort.Slice(changed, func(i, j int) bool { return changed[i].Before(changed[j]) })
	return &RecomputingError{
		Kind:       kind,
		Domain:     domain,
		Buckets:    changed,
		RetryAfter: 2 * time.Second,
	}
}

func (s *Service) verifyReadStability(
	ctx context.Context,
	kind, domain string,
	from, to time.Time,
	before bucketStateSnapshot,
	tracked bool,
) error {
	return verifyBucketStates(ctx, s.repo, kind, domain, from, to, before, tracked)
}

func (s *Service) normalizeRollupQuery(ctx context.Context, kind string, q Query) (Query, resolvedReportWindow, error) {
	window, err := s.resolveReportWindow(ctx, kind, q)
	if err != nil {
		return Query{}, resolvedReportWindow{}, err
	}
	q.From = window.from
	q.To = window.to
	return q, window, nil
}

func (s *Service) callsFromRollup(ctx context.Context, rs RollupQueryStore, q Query) (CallReport, error) {
	q, window, err := s.normalizeRollupQuery(ctx, RollupKindCalls, q)
	if err != nil {
		return CallReport{}, err
	}
	loc := location(q)
	interval := queryInterval(q)
	buckets := bucketStarts(q.From, q.To, interval, loc)
	report := CallReport{
		From:      formatIn(q.From, loc),
		To:        formatIn(q.To, loc),
		DataUntil: formatIn(window.dataUntil, loc),
		Truncated: window.truncated,
		Interval:  interval,
		Timezone:  timebase.ZoneName(),
		Series:    make([]CallBucket, len(buckets)),
	}
	bucketAnswered := make([]int64, len(buckets))
	for i, start := range buckets {
		report.Series[i] = CallBucket{Bucket: start.Format(time.RFC3339)}
	}
	var states bucketStateSnapshot
	var tracked bool
	if q.From.Before(q.To) {
		states, tracked, err = s.snapshotBucketStates(ctx, RollupKindCalls, q.Domain, q.From, q.To)
		if err != nil {
			return CallReport{}, err
		}
		err := rs.ForEachCallRollup(ctx, q.Domain, q.From, q.To, q.Direction, func(row CallRollupRow) error {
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
			return nil
		})
		if err != nil {
			return CallReport{}, err
		}
		if err := s.verifyReadStability(ctx, RollupKindCalls, q.Domain, q.From, q.To, states, tracked); err != nil {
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
	q, window, err := s.normalizeRollupQuery(ctx, RollupKindQueues, q)
	if err != nil {
		return QueueReport{}, err
	}
	loc := location(q)
	interval := queryInterval(q)
	buckets := bucketStarts(q.From, q.To, interval, loc)
	report := QueueReport{
		From:      formatIn(q.From, loc),
		To:        formatIn(q.To, loc),
		DataUntil: formatIn(window.dataUntil, loc),
		Truncated: window.truncated,
		Interval:  interval,
		Timezone:  timebase.ZoneName(),
		Series:    make([]QueueBucket, len(buckets)),
	}
	for i, start := range buckets {
		report.Series[i] = QueueBucket{Bucket: start.Format(time.RFC3339), QueueStats: newQueueStats()}
	}
	byQueue := make(map[string]*QueueStats)
	var states bucketStateSnapshot
	var tracked bool
	if q.From.Before(q.To) {
		states, tracked, err = s.snapshotBucketStates(ctx, RollupKindQueues, q.Domain, q.From, q.To)
		if err != nil {
			return QueueReport{}, err
		}
		err = rs.ForEachQueueRollup(ctx, q.Domain, q.From, q.To, q.QueueName, func(row QueueRollupRow) error {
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
			return nil
		})
		if err != nil {
			return QueueReport{}, err
		}
		if err := s.verifyReadStability(ctx, RollupKindQueues, q.Domain, q.From, q.To, states, tracked); err != nil {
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
	stateWindow, err := s.resolveReportWindow(ctx, RollupKindAgentState, q)
	if err != nil {
		return AgentReport{}, err
	}
	activityWindow, err := s.resolveReportWindow(ctx, RollupKindAgentActivity, q)
	if err != nil {
		return AgentReport{}, err
	}
	window := stateWindow
	if activityWindow.from.After(window.from) {
		window.from = activityWindow.from
	}
	if activityWindow.to.Before(window.to) {
		window.to = activityWindow.to
	}
	if activityWindow.dataUntil.Before(window.dataUntil) {
		window.dataUntil = activityWindow.dataUntil
	}
	window.truncated = window.truncated || activityWindow.truncated || window.dataUntil.Before(activityWindow.dataUntil)
	if !window.from.Before(window.to) {
		window.from = window.to
	}
	q.From = window.from
	q.To = window.to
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
	var stateStates, activityStates bucketStateSnapshot
	var stateTracked, activityTracked bool
	if q.From.Before(q.To) {
		stateStates, stateTracked, err = s.snapshotBucketStates(ctx, RollupKindAgentState, q.Domain, q.From, q.To)
		if err != nil {
			return AgentReport{}, err
		}
		activityStates, activityTracked, err = s.snapshotBucketStates(ctx, RollupKindAgentActivity, q.Domain, q.From, q.To)
		if err != nil {
			return AgentReport{}, err
		}
		if err := rs.ForEachAgentStateRollup(ctx, q.Domain, q.UserID, q.From, q.To, func(row AgentStateRollupRow) error {
			ensure(row.UserID)
			addState(row.UserID, row.State, row.PauseReason, row.DurationMillis)
			return nil
		}); err != nil {
			return AgentReport{}, err
		}
		if err := rs.ForEachAgentActivityRollup(ctx, q.Domain, q.UserID, q.From, q.To, func(row AgentActivityRollupRow) error {
			work := ensure(row.UserID)
			work.Offered += row.Offered
			work.Answered += row.Answered
			work.AnsweredCalls += row.AnsweredCalls
			work.TalkSeconds += row.TalkSeconds
			return nil
		}); err != nil {
			return AgentReport{}, err
		}
		if err := s.verifyReadStability(ctx, RollupKindAgentState, q.Domain, q.From, q.To, stateStates, stateTracked); err != nil {
			return AgentReport{}, err
		}
		if err := s.verifyReadStability(ctx, RollupKindAgentActivity, q.Domain, q.From, q.To, activityStates, activityTracked); err != nil {
			return AgentReport{}, err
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
		From:      formatIn(q.From, loc),
		To:        formatIn(q.To, loc),
		DataUntil: formatIn(window.dataUntil, loc),
		Truncated: window.truncated,
		Timezone:  timebase.ZoneName(),
		Agents:    make([]AgentRow, 0, len(order)),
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
