package store

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/sjlit/opencc/internal/reports"
	"github.com/sjlit/opencc/internal/store/model"
	"github.com/sjlit/opencc/internal/timebase"
)

// alignedRollupWindow reports whether [from, to) consists solely of complete
// system-time-zone hour buckets. Partial boundary hours must be read from raw
// facts because an hourly rollup cannot be clipped.
func alignedRollupWindow(from, to time.Time) bool {
	return from.Equal(timebase.StartOfHour(from)) && to.Equal(timebase.StartOfHour(to))
}

// rollupCoverage returns the buckets that have at least one rollup row for the
// domain. A bucket absent from the map has never been built (or was purged)
// and is therefore read from raw facts instead of being treated as zero.
func (r *ReportRepository) rollupCoverage(
	ctx context.Context,
	table any,
	domain string,
	from, to time.Time,
) (map[time.Time]bool, error) {
	var rows []struct {
		BucketStart time.Time `gorm:"column:bucket_start"`
	}
	if err := r.db.WithContext(ctx).Model(table).
		Select("DISTINCT bucket_start").
		Where("domain = ? AND bucket_start >= ? AND bucket_start < ?", domain, from, to).
		Find(&rows).Error; err != nil {
		return nil, err
	}
	covered := make(map[time.Time]bool, len(rows))
	for _, row := range rows {
		covered[timebase.StartOfHour(row.BucketStart)] = true
	}
	return covered, nil
}

// DirtyRollupBuckets finds hourly buckets touched by raw rows updated since
// the supplied watermark. Buckets are computed in the system time zone.
func (r *ReportRepository) DirtyRollupBuckets(ctx context.Context, since time.Time) ([]reports.DirtyBucket, error) {
	seen := make(map[reports.DirtyBucket]struct{})
	add := func(domain string, at time.Time) {
		if domain == "" || at.IsZero() {
			return
		}
		bucket := timebase.StartOfHour(at)
		seen[reports.DirtyBucket{Domain: domain, BucketStart: bucket}] = struct{}{}
	}
	type timedRow struct {
		Domain     string
		StartedAt  time.Time
		UpdatedAt  time.Time
		EndedAt    *time.Time
		LastSeenAt *time.Time
	}
	// Calls and queue attempts contribute to the bucket of their start time.
	var calls []struct {
		Domain    string
		StartedAt time.Time
	}
	if err := r.db.WithContext(ctx).Model(&model.CDRCall{}).
		Select("domain, started_at").
		Where("updated_at >= ? OR finalized_at >= ?", since, since).
		Find(&calls).Error; err != nil {
		return nil, fmt.Errorf("dirty call rollup buckets: %w", err)
	}
	for _, row := range calls {
		add(row.Domain, row.StartedAt)
	}
	var attempts []struct {
		Domain     string
		EnqueuedAt time.Time
	}
	if err := r.db.WithContext(ctx).Model(&model.CDRQueueAttempt{}).
		Select("domain, enqueued_at").
		Where("updated_at >= ? OR finalized_at >= ?", since, since).
		Find(&attempts).Error; err != nil {
		return nil, fmt.Errorf("dirty queue rollup buckets: %w", err)
	}
	for _, row := range attempts {
		add(row.Domain, row.EnqueuedAt)
	}
	var legs []struct {
		Domain    string
		StartedAt time.Time
	}
	if err := r.db.WithContext(ctx).Model(&model.CDRLeg{}).
		Select("domain, started_at").
		Where("updated_at >= ?", since).
		Find(&legs).Error; err != nil {
		return nil, fmt.Errorf("dirty agent activity rollup buckets: %w", err)
	}
	for _, row := range legs {
		add(row.Domain, row.StartedAt)
	}
	// An interval closing or receiving a heartbeat can touch every hour it
	// spans, including historical buckets.
	var intervals []model.AgentStateInterval
	if err := r.db.WithContext(ctx).
		Select("domain", "started_at", "ended_at", "last_seen_at", "updated_at").
		Where("updated_at >= ? OR last_seen_at >= ? OR ended_at >= ? OR ended_at IS NULL", since, since, since).
		Find(&intervals).Error; err != nil {
		return nil, fmt.Errorf("dirty agent state rollup buckets: %w", err)
	}
	now := timebase.Now()
	for _, row := range intervals {
		start := timebase.StartOfHour(row.StartedAt)
		end := now
		if row.EndedAt != nil && !row.EndedAt.IsZero() {
			end = *row.EndedAt
		} else if row.LastSeenAt != nil && !row.LastSeenAt.IsZero() && row.LastSeenAt.After(end) {
			end = *row.LastSeenAt
		}
		last := timebase.StartOfHour(end)
		for bucket := start; !bucket.After(last); bucket = bucket.Add(time.Hour) {
			seen[reports.DirtyBucket{Domain: row.Domain, BucketStart: bucket}] = struct{}{}
			if len(seen) > 100000 {
				break
			}
		}
	}
	result := make([]reports.DirtyBucket, 0, len(seen))
	for bucket := range seen {
		result = append(result, bucket)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Domain == result[j].Domain {
			return result[i].BucketStart.Before(result[j].BucketStart)
		}
		return result[i].Domain < result[j].Domain
	})
	return result, nil
}

// RebuildRollupBucket recomputes all report rollups for one system-time-zone
// hour bucket and replaces the bucket atomically.
func (r *ReportRepository) RebuildRollupBucket(ctx context.Context, domain string, bucketStart time.Time) error {
	domain = normalizeFlowDomain(domain)
	bucketStart = timebase.StartOfHour(bucketStart)
	bucketEnd := bucketStart.Add(time.Hour)
	now := timebase.Now()
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("domain = ? AND bucket_start = ?", domain, bucketStart).
			Delete(&model.ReportCallRollup{}).Error; err != nil {
			return fmt.Errorf("clear call rollup: %w", err)
		}
		var callRows []struct {
			Direction                string `gorm:"column:direction"`
			Total                    int64  `gorm:"column:total"`
			SystemAnswered           int64  `gorm:"column:system_answered"`
			Answered                 int64  `gorm:"column:answered"`
			BillSeconds              int64  `gorm:"column:bill_seconds"`
			AgentTalkSeconds         int64  `gorm:"column:agent_talk_seconds"`
			AnsweredBillSeconds      int64  `gorm:"column:answered_bill_seconds"`
			AnsweredAgentTalkSeconds int64  `gorm:"column:answered_agent_talk_seconds"`
		}
		if err := tx.Model(&model.CDRCall{}).
			Select(`direction,
				COUNT(*) AS total,
				SUM(CASE WHEN answered_at IS NOT NULL THEN 1 ELSE 0 END) AS system_answered,
				SUM(CASE WHEN first_agent_answered_at IS NOT NULL THEN 1 ELSE 0 END) AS answered,
				COALESCE(SUM(bill_seconds), 0) AS bill_seconds,
				COALESCE(SUM(agent_talk_seconds), 0) AS agent_talk_seconds,
				COALESCE(SUM(CASE WHEN first_agent_answered_at IS NOT NULL THEN bill_seconds ELSE 0 END), 0) AS answered_bill_seconds,
				COALESCE(SUM(CASE WHEN first_agent_answered_at IS NOT NULL THEN agent_talk_seconds ELSE 0 END), 0) AS answered_agent_talk_seconds`).
			Where("domain = ? AND started_at >= ? AND started_at < ?", domain, bucketStart, bucketEnd).
			Group("direction").
			Scan(&callRows).Error; err != nil {
			return fmt.Errorf("aggregate call rollup: %w", err)
		}
		for _, row := range callRows {
			item := model.ReportCallRollup{
				Domain:                   domain,
				BucketStart:              bucketStart,
				Direction:                row.Direction,
				Total:                    row.Total,
				SystemAnswered:           row.SystemAnswered,
				Answered:                 row.Answered,
				Unanswered:               row.Total - row.Answered,
				BillSeconds:              row.BillSeconds,
				AgentTalkSeconds:         row.AgentTalkSeconds,
				AnsweredBillSeconds:      row.AnsweredBillSeconds,
				AnsweredAgentTalkSeconds: row.AnsweredAgentTalkSeconds,
				UpdatedAt:                now,
			}
			if err := tx.Create(&item).Error; err != nil {
				return fmt.Errorf("insert call rollup: %w", err)
			}
		}

		if err := tx.Where("domain = ? AND bucket_start = ?", domain, bucketStart).
			Delete(&model.ReportQueueRollup{}).Error; err != nil {
			return fmt.Errorf("clear queue rollup: %w", err)
		}
		var queueRows []struct {
			QueueName              string `gorm:"column:queue_name"`
			Result                 string `gorm:"column:result"`
			Count                  int64  `gorm:"column:bucket_count"`
			Finished               int64  `gorm:"column:finished"`
			WaitSumSeconds         int64  `gorm:"column:wait_sum_seconds"`
			WaitCount              int64  `gorm:"column:wait_count"`
			AnsweredWaitSumSeconds int64  `gorm:"column:answered_wait_sum_seconds"`
			AnsweredCount          int64  `gorm:"column:answered_count"`
			AnsweredWithinTarget   int64  `gorm:"column:answered_within_target"`
			MaxWaitSeconds         int64  `gorm:"column:max_wait_seconds"`
		}
		if err := tx.Model(&model.CDRQueueAttempt{}).
			Select(`queue_name, result,
				COUNT(*) AS bucket_count,
				SUM(CASE WHEN finished THEN 1 ELSE 0 END) AS finished,
				COALESCE(SUM(CASE WHEN finished THEN wait_seconds ELSE 0 END), 0) AS wait_sum_seconds,
				SUM(CASE WHEN finished THEN 1 ELSE 0 END) AS wait_count,
				COALESCE(SUM(CASE WHEN LOWER(TRIM(result)) = 'answered' THEN wait_seconds ELSE 0 END), 0) AS answered_wait_sum_seconds,
				SUM(CASE WHEN LOWER(TRIM(result)) = 'answered' THEN 1 ELSE 0 END) AS answered_count,
				SUM(CASE WHEN LOWER(TRIM(result)) = 'answered' AND service_level_target_seconds > 0 AND wait_seconds <= service_level_target_seconds THEN 1 ELSE 0 END) AS answered_within_target,
				COALESCE(MAX(CASE WHEN finished THEN wait_seconds ELSE 0 END), 0) AS max_wait_seconds`).
			Where("domain = ? AND enqueued_at >= ? AND enqueued_at < ?", domain, bucketStart, bucketEnd).
			Group("queue_name, result").
			Scan(&queueRows).Error; err != nil {
			return fmt.Errorf("aggregate queue rollup: %w", err)
		}
		for _, row := range queueRows {
			item := model.ReportQueueRollup{
				Domain:                 domain,
				BucketStart:            bucketStart,
				QueueName:              row.QueueName,
				Result:                 row.Result,
				Count:                  row.Count,
				Finished:               row.Finished,
				WaitSumSeconds:         row.WaitSumSeconds,
				WaitCount:              row.WaitCount,
				AnsweredWaitSumSeconds: row.AnsweredWaitSumSeconds,
				AnsweredCount:          row.AnsweredCount,
				AnsweredWithinTarget:   row.AnsweredWithinTarget,
				MaxWaitSeconds:         row.MaxWaitSeconds,
				UpdatedAt:              now,
			}
			if err := tx.Create(&item).Error; err != nil {
				return fmt.Errorf("insert queue rollup: %w", err)
			}
		}

		if err := tx.Where("domain = ? AND bucket_start = ?", domain, bucketStart).
			Delete(&model.ReportAgentStateRollup{}).Error; err != nil {
			return fmt.Errorf("clear agent state rollup: %w", err)
		}
		var intervals []model.AgentStateInterval
		if err := tx.Where("domain = ? AND started_at < ? AND (ended_at IS NULL OR ended_at > ?)",
			domain, bucketEnd, bucketStart).Find(&intervals).Error; err != nil {
			return fmt.Errorf("load agent intervals for rollup: %w", err)
		}
		type stateAgg struct {
			userID      uint64
			state       string
			pauseReason string
			millis      int64
		}
		stateTotals := make(map[stateAgg]int64)
		for _, item := range intervals {
			start := item.StartedAt
			if start.Before(bucketStart) {
				start = bucketStart
			}
			end := now
			if item.EndedAt != nil && !item.EndedAt.IsZero() {
				end = *item.EndedAt
			}
			if end.After(bucketEnd) {
				end = bucketEnd
			}
			if !end.After(start) {
				continue
			}
			key := stateAgg{userID: item.UserID, state: item.State, pauseReason: item.PauseReason}
			stateTotals[key] += end.Sub(start).Milliseconds()
		}
		for key, millis := range stateTotals {
			if millis <= 0 {
				continue
			}
			item := model.ReportAgentStateRollup{
				Domain:         domain,
				BucketStart:    bucketStart,
				UserID:         key.userID,
				State:          key.state,
				PauseReason:    key.pauseReason,
				DurationMillis: millis,
				UpdatedAt:      now,
			}
			if err := tx.Create(&item).Error; err != nil {
				return fmt.Errorf("insert agent state rollup: %w", err)
			}
		}

		if err := tx.Where("domain = ? AND bucket_start = ?", domain, bucketStart).
			Delete(&model.ReportAgentActivityRollup{}).Error; err != nil {
			return fmt.Errorf("clear agent activity rollup: %w", err)
		}
		var activityRows []struct {
			UserID        uint64 `gorm:"column:user_id"`
			Offered       int64  `gorm:"column:offered"`
			Answered      int64  `gorm:"column:answered"`
			AnsweredCalls int64  `gorm:"column:answered_calls"`
			TalkSeconds   int64  `gorm:"column:talk_seconds"`
		}
		if err := tx.Model(&model.CDRLeg{}).
			Select(`user_id,
				COUNT(*) AS offered,
				SUM(CASE WHEN answered_at IS NOT NULL THEN 1 ELSE 0 END) AS answered,
				COUNT(DISTINCT CASE WHEN answered_at IS NOT NULL THEN call_id ELSE NULL END) AS answered_calls,
				COALESCE(SUM(CASE WHEN answered_at IS NOT NULL THEN bill_seconds ELSE 0 END), 0) AS talk_seconds`).
			Where("domain = ? AND leg_role = ? AND user_id > 0 AND (queue_attempt_id IS NOT NULL OR queue_name <> '') AND started_at >= ? AND started_at < ?",
				domain, "agent", bucketStart, bucketEnd).
			Group("user_id").
			Scan(&activityRows).Error; err != nil {
			return fmt.Errorf("aggregate agent activity rollup: %w", err)
		}
		for _, row := range activityRows {
			item := model.ReportAgentActivityRollup{
				Domain:        domain,
				BucketStart:   bucketStart,
				UserID:        row.UserID,
				Offered:       row.Offered,
				Answered:      row.Answered,
				AnsweredCalls: row.AnsweredCalls,
				TalkSeconds:   row.TalkSeconds,
				UpdatedAt:     now,
			}
			if err := tx.Create(&item).Error; err != nil {
				return fmt.Errorf("insert agent activity rollup: %w", err)
			}
		}
		return nil
	})
}

func (r *ReportRepository) ForEachCallRollup(
	ctx context.Context,
	domain string,
	from, to time.Time,
	direction string,
	fn func(reports.CallRollupRow) error,
) error {
	if !from.Before(to) {
		return nil
	}
	from, to = timebase.In(from), timebase.In(to)
	domain = normalizeFlowDomain(domain)
	if !alignedRollupWindow(from, to) {
		return r.fallbackCallRollups(ctx, domain, from, to, direction, fn)
	}
	from = timebase.StartOfHour(from)
	query := r.db.WithContext(ctx).Model(&model.ReportCallRollup{}).
		Where("domain = ? AND bucket_start >= ? AND bucket_start < ?", domain, from, to)
	if direction != "" {
		query = query.Where("direction = ?", direction)
	}
	var rows []model.ReportCallRollup
	if err := query.Order("bucket_start, direction").Find(&rows).Error; err != nil {
		return fmt.Errorf("query call rollups: %w", err)
	}
	covered, err := r.rollupCoverage(ctx, &model.ReportCallRollup{}, domain, from, to)
	if err != nil {
		return fmt.Errorf("query call rollup coverage: %w", err)
	}
	byBucket := make(map[time.Time][]model.ReportCallRollup)
	for _, row := range rows {
		bucket := timebase.StartOfHour(row.BucketStart)
		byBucket[bucket] = append(byBucket[bucket], row)
	}
	emit := func(bucket time.Time) error {
		for _, row := range byBucket[bucket] {
			item := reports.CallRollupRow{
				BucketStart:              bucket,
				Direction:                row.Direction,
				Total:                    row.Total,
				SystemAnswered:           row.SystemAnswered,
				Answered:                 row.Answered,
				AnsweredBillSeconds:      row.AnsweredBillSeconds,
				AnsweredAgentTalkSeconds: row.AnsweredAgentTalkSeconds,
				BillSeconds:              row.BillSeconds,
				AgentTalkSeconds:         row.AgentTalkSeconds,
			}
			if err := fn(item); err != nil {
				return err
			}
		}
		return nil
	}
	for start := from; start.Before(to); {
		if covered[start] {
			if err := emit(start); err != nil {
				return err
			}
			start = start.Add(time.Hour)
			continue
		}
		runStart := start
		for start.Before(to) && !covered[start] {
			start = start.Add(time.Hour)
		}
		if err := r.fallbackCallRollups(ctx, domain, runStart, start, direction, fn); err != nil {
			return err
		}
	}
	return nil
}

func (r *ReportRepository) ForEachQueueRollup(
	ctx context.Context,
	domain string,
	from, to time.Time,
	queueName string,
	fn func(reports.QueueRollupRow) error,
) error {
	if !from.Before(to) {
		return nil
	}
	from, to = timebase.In(from), timebase.In(to)
	domain = normalizeFlowDomain(domain)
	if !alignedRollupWindow(from, to) {
		return r.fallbackQueueRollups(ctx, domain, from, to, queueName, fn)
	}
	from = timebase.StartOfHour(from)
	query := r.db.WithContext(ctx).Model(&model.ReportQueueRollup{}).
		Where("domain = ? AND bucket_start >= ? AND bucket_start < ?", domain, from, to)
	if queueName != "" {
		query = query.Where("queue_name = ?", queueName)
	}
	var rows []model.ReportQueueRollup
	if err := query.Order("bucket_start, queue_name, result").Find(&rows).Error; err != nil {
		return fmt.Errorf("query queue rollups: %w", err)
	}
	covered, err := r.rollupCoverage(ctx, &model.ReportQueueRollup{}, domain, from, to)
	if err != nil {
		return fmt.Errorf("query queue rollup coverage: %w", err)
	}
	byBucket := make(map[time.Time][]model.ReportQueueRollup)
	for _, row := range rows {
		bucket := timebase.StartOfHour(row.BucketStart)
		byBucket[bucket] = append(byBucket[bucket], row)
	}
	emit := func(bucket time.Time) error {
		for _, row := range byBucket[bucket] {
			item := reports.QueueRollupRow{
				BucketStart:            bucket,
				QueueName:              row.QueueName,
				Result:                 row.Result,
				Count:                  row.Count,
				Finished:               row.Finished,
				WaitSumSeconds:         row.WaitSumSeconds,
				WaitCount:              row.WaitCount,
				AnsweredWaitSumSeconds: row.AnsweredWaitSumSeconds,
				AnsweredCount:          row.AnsweredCount,
				AnsweredWithinTarget:   row.AnsweredWithinTarget,
				MaxWaitSeconds:         row.MaxWaitSeconds,
			}
			if err := fn(item); err != nil {
				return err
			}
		}
		return nil
	}
	for start := from; start.Before(to); {
		if covered[start] {
			if err := emit(start); err != nil {
				return err
			}
			start = start.Add(time.Hour)
			continue
		}
		runStart := start
		for start.Before(to) && !covered[start] {
			start = start.Add(time.Hour)
		}
		if err := r.fallbackQueueRollups(ctx, domain, runStart, start, queueName, fn); err != nil {
			return err
		}
	}
	return nil
}

func (r *ReportRepository) ForEachAgentStateRollup(
	ctx context.Context,
	domain string,
	userID uint64,
	from, to time.Time,
	fn func(reports.AgentStateRollupRow) error,
) error {
	if !from.Before(to) {
		return nil
	}
	from, to = timebase.In(from), timebase.In(to)
	domain = normalizeFlowDomain(domain)
	if !alignedRollupWindow(from, to) {
		return r.fallbackAgentStateRollups(ctx, domain, userID, from, to, fn)
	}
	from = timebase.StartOfHour(from)
	query := r.db.WithContext(ctx).Model(&model.ReportAgentStateRollup{}).
		Where("domain = ? AND bucket_start >= ? AND bucket_start < ?", domain, from, to)
	if userID > 0 {
		query = query.Where("user_id = ?", userID)
	}
	var rows []model.ReportAgentStateRollup
	if err := query.Order("bucket_start, user_id, state, pause_reason").Find(&rows).Error; err != nil {
		return fmt.Errorf("query agent state rollups: %w", err)
	}
	covered, err := r.rollupCoverage(ctx, &model.ReportAgentStateRollup{}, domain, from, to)
	if err != nil {
		return fmt.Errorf("query agent state rollup coverage: %w", err)
	}
	byBucket := make(map[time.Time][]model.ReportAgentStateRollup)
	for _, row := range rows {
		bucket := timebase.StartOfHour(row.BucketStart)
		byBucket[bucket] = append(byBucket[bucket], row)
	}
	emit := func(bucket time.Time) error {
		for _, row := range byBucket[bucket] {
			item := reports.AgentStateRollupRow{
				BucketStart:    bucket,
				UserID:         row.UserID,
				State:          row.State,
				PauseReason:    row.PauseReason,
				DurationMillis: row.DurationMillis,
			}
			if err := fn(item); err != nil {
				return err
			}
		}
		return nil
	}
	for start := from; start.Before(to); {
		if covered[start] {
			if err := emit(start); err != nil {
				return err
			}
			start = start.Add(time.Hour)
			continue
		}
		runStart := start
		for start.Before(to) && !covered[start] {
			start = start.Add(time.Hour)
		}
		if err := r.fallbackAgentStateRollups(ctx, domain, userID, runStart, start, fn); err != nil {
			return err
		}
	}
	return nil
}

func (r *ReportRepository) ForEachAgentActivityRollup(
	ctx context.Context,
	domain string,
	userID uint64,
	from, to time.Time,
	fn func(reports.AgentActivityRollupRow) error,
) error {
	if !from.Before(to) {
		return nil
	}
	from, to = timebase.In(from), timebase.In(to)
	domain = normalizeFlowDomain(domain)
	if !alignedRollupWindow(from, to) {
		return r.fallbackAgentActivityRollups(ctx, domain, userID, from, to, fn)
	}
	from = timebase.StartOfHour(from)
	query := r.db.WithContext(ctx).Model(&model.ReportAgentActivityRollup{}).
		Where("domain = ? AND bucket_start >= ? AND bucket_start < ?", domain, from, to)
	if userID > 0 {
		query = query.Where("user_id = ?", userID)
	}
	var rows []model.ReportAgentActivityRollup
	if err := query.Order("bucket_start, user_id").Find(&rows).Error; err != nil {
		return fmt.Errorf("query agent activity rollups: %w", err)
	}
	covered, err := r.rollupCoverage(ctx, &model.ReportAgentActivityRollup{}, domain, from, to)
	if err != nil {
		return fmt.Errorf("query agent activity rollup coverage: %w", err)
	}
	byBucket := make(map[time.Time][]model.ReportAgentActivityRollup)
	for _, row := range rows {
		bucket := timebase.StartOfHour(row.BucketStart)
		byBucket[bucket] = append(byBucket[bucket], row)
	}
	emit := func(bucket time.Time) error {
		for _, row := range byBucket[bucket] {
			item := reports.AgentActivityRollupRow{
				BucketStart:   bucket,
				UserID:        row.UserID,
				Offered:       row.Offered,
				Answered:      row.Answered,
				AnsweredCalls: row.AnsweredCalls,
				TalkSeconds:   row.TalkSeconds,
			}
			if err := fn(item); err != nil {
				return err
			}
		}
		return nil
	}
	for start := from; start.Before(to); {
		if covered[start] {
			if err := emit(start); err != nil {
				return err
			}
			start = start.Add(time.Hour)
			continue
		}
		runStart := start
		for start.Before(to) && !covered[start] {
			start = start.Add(time.Hour)
		}
		if err := r.fallbackAgentActivityRollups(ctx, domain, userID, runStart, start, fn); err != nil {
			return err
		}
	}
	return nil
}

// CountAnsweredCalls returns exact distinct-call counts per agent for a
// multi-bucket range, avoiding cross-bucket distinct-count overcount.
func (r *ReportRepository) CountAnsweredCalls(
	ctx context.Context,
	domain string,
	from, to time.Time,
	userID uint64,
) (map[uint64]int64, error) {
	type row struct {
		UserID        uint64 `gorm:"column:user_id"`
		AnsweredCalls int64  `gorm:"column:answered_calls"`
	}
	query := r.db.WithContext(ctx).Table("cdr_legs").
		Select("user_id, COUNT(DISTINCT call_id) AS answered_calls").
		Where("domain = ? AND leg_role = ? AND user_id > 0 AND answered_at IS NOT NULL AND (queue_attempt_id IS NOT NULL OR queue_name <> '') AND started_at >= ? AND started_at < ?",
			normalizeFlowDomain(domain), "agent", timebase.In(from), timebase.In(to))
	if userID > 0 {
		query = query.Where("user_id = ?", userID)
	}
	var rows []row
	if err := query.Group("user_id").Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("count answered calls: %w", err)
	}
	result := make(map[uint64]int64, len(rows))
	for _, item := range rows {
		result[item.UserID] = item.AnsweredCalls
	}
	return result, nil
}

// The following fallbacks aggregate raw facts by bucket when no rollup rows
// exist yet, for example immediately after schema creation or during tests
// that do not start the background rollup worker.
func (r *ReportRepository) fallbackCallRollups(
	ctx context.Context,
	domain string,
	from, to time.Time,
	direction string,
	fn func(reports.CallRollupRow) error,
) error {
	type agg struct {
		row reports.CallRollupRow
	}
	byBucket := make(map[time.Time]*agg)
	order := make([]time.Time, 0)
	if err := r.ForEachCallRow(ctx, domain, from, to, func(row reports.CallRow) error {
		if direction != "" && row.Direction != direction {
			return nil
		}
		bucket := timebase.StartOfHour(row.StartedAt)
		item := byBucket[bucket]
		if item == nil {
			item = &agg{row: reports.CallRollupRow{BucketStart: bucket, Direction: direction}}
			byBucket[bucket] = item
			order = append(order, bucket)
		}
		item.row.Total++
		if !row.AnsweredAt.IsZero() {
			item.row.SystemAnswered++
		}
		item.row.BillSeconds += row.BillSeconds
		item.row.AgentTalkSeconds += row.AgentTalkSeconds
		if !row.FirstAgentAnsweredAt.IsZero() {
			item.row.Answered++
			item.row.AnsweredBillSeconds += row.BillSeconds
			item.row.AnsweredAgentTalkSeconds += row.AgentTalkSeconds
		}
		return nil
	}); err != nil {
		return err
	}
	sort.Slice(order, func(i, j int) bool { return order[i].Before(order[j]) })
	for _, bucket := range order {
		if err := fn(byBucket[bucket].row); err != nil {
			return err
		}
	}
	return nil
}

func (r *ReportRepository) fallbackQueueRollups(
	ctx context.Context,
	domain string,
	from, to time.Time,
	queueName string,
	fn func(reports.QueueRollupRow) error,
) error {
	type key struct {
		bucket time.Time
		queue  string
		result string
	}
	byKey := make(map[key]*reports.QueueRollupRow)
	order := make([]key, 0)
	if err := r.ForEachQueueAttemptRow(ctx, domain, from, to, queueName, func(row reports.QueueAttemptRow) error {
		bucket := timebase.StartOfHour(row.EnqueuedAt)
		result := strings.ToLower(strings.TrimSpace(row.Result))
		k := key{bucket: bucket, queue: row.QueueName, result: result}
		item := byKey[k]
		if item == nil {
			item = &reports.QueueRollupRow{BucketStart: bucket, QueueName: row.QueueName, Result: result}
			byKey[k] = item
			order = append(order, k)
		}
		item.Count++
		if row.Finished {
			item.Finished++
			item.WaitSumSeconds += row.WaitSeconds
			item.WaitCount++
			if row.WaitSeconds > item.MaxWaitSeconds {
				item.MaxWaitSeconds = row.WaitSeconds
			}
		}
		if result == "answered" {
			item.AnsweredCount++
			item.AnsweredWaitSumSeconds += row.WaitSeconds
			if row.ServiceLevelTargetSeconds > 0 && row.WaitSeconds <= row.ServiceLevelTargetSeconds {
				item.AnsweredWithinTarget++
			}
		}
		return nil
	}); err != nil {
		return err
	}
	sort.Slice(order, func(i, j int) bool {
		if order[i].bucket.Equal(order[j].bucket) {
			if order[i].queue == order[j].queue {
				return order[i].result < order[j].result
			}
			return order[i].queue < order[j].queue
		}
		return order[i].bucket.Before(order[j].bucket)
	})
	for _, k := range order {
		if err := fn(*byKey[k]); err != nil {
			return err
		}
	}
	return nil
}

func (r *ReportRepository) fallbackAgentStateRollups(
	ctx context.Context,
	domain string,
	userID uint64,
	from, to time.Time,
	fn func(reports.AgentStateRollupRow) error,
) error {
	type key struct {
		bucket time.Time
		userID uint64
		state  string
		reason string
	}
	now := timebase.Now()
	totals := make(map[key]int64)
	order := make([]key, 0)
	if err := r.ForEachAgentInterval(ctx, domain, userID, from, to, func(item reports.StateInterval) error {
		start := item.StartedAt
		if start.Before(from) {
			start = from
		}
		end := item.EndedAt
		if end.IsZero() {
			end = now
		}
		if end.After(to) {
			end = to
		}
		if !end.After(start) {
			return nil
		}
		for bucket := timebase.StartOfHour(start); !bucket.After(end); bucket = bucket.Add(time.Hour) {
			s, e := start, end
			if s.Before(bucket) {
				s = bucket
			}
			bucketEnd := bucket.Add(time.Hour)
			if e.After(bucketEnd) {
				e = bucketEnd
			}
			if !e.After(s) {
				continue
			}
			k := key{bucket: bucket, userID: item.UserID, state: item.State, reason: item.PauseReason}
			if _, ok := totals[k]; !ok {
				order = append(order, k)
			}
			totals[k] += e.Sub(s).Milliseconds()
		}
		return nil
	}); err != nil {
		return err
	}
	sort.Slice(order, func(i, j int) bool {
		if order[i].bucket.Equal(order[j].bucket) {
			if order[i].userID == order[j].userID {
				if order[i].state == order[j].state {
					return order[i].reason < order[j].reason
				}
				return order[i].state < order[j].state
			}
			return order[i].userID < order[j].userID
		}
		return order[i].bucket.Before(order[j].bucket)
	})
	for _, k := range order {
		if err := fn(reports.AgentStateRollupRow{
			BucketStart:    k.bucket,
			UserID:         k.userID,
			State:          k.state,
			PauseReason:    k.reason,
			DurationMillis: totals[k],
		}); err != nil {
			return err
		}
	}
	return nil
}

func (r *ReportRepository) fallbackAgentActivityRollups(
	ctx context.Context,
	domain string,
	userID uint64,
	from, to time.Time,
	fn func(reports.AgentActivityRollupRow) error,
) error {
	type key struct {
		bucket time.Time
		userID uint64
	}
	byKey := make(map[key]*reports.AgentActivityRollupRow)
	calls := make(map[key]map[string]struct{})
	order := make([]key, 0)
	if err := r.ForEachAgentLegRow(ctx, domain, from, to, userID, func(leg reports.AgentLegRow) error {
		if leg.QueueAttemptID == "" && leg.QueueName == "" {
			return nil
		}
		bucket := timebase.StartOfHour(leg.StartedAt)
		k := key{bucket: bucket, userID: leg.UserID}
		item := byKey[k]
		if item == nil {
			item = &reports.AgentActivityRollupRow{BucketStart: bucket, UserID: leg.UserID}
			byKey[k] = item
			order = append(order, k)
		}
		item.Offered++
		if !leg.AnsweredAt.IsZero() {
			item.Answered++
			item.TalkSeconds += leg.BillSeconds
			if calls[k] == nil {
				calls[k] = make(map[string]struct{})
			}
			if leg.CallID != "" {
				calls[k][leg.CallID] = struct{}{}
			}
		}
		return nil
	}); err != nil {
		return err
	}
	for k := range calls {
		byKey[k].AnsweredCalls = int64(len(calls[k]))
	}
	sort.Slice(order, func(i, j int) bool {
		if order[i].bucket.Equal(order[j].bucket) {
			return order[i].userID < order[j].userID
		}
		return order[i].bucket.Before(order[j].bucket)
	})
	for _, k := range order {
		if err := fn(*byKey[k]); err != nil {
			return err
		}
	}
	return nil
}
