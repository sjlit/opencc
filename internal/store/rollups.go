package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/sjlit/opencc/internal/reports"
	"github.com/sjlit/opencc/internal/store/model"
	"github.com/sjlit/opencc/internal/timebase"
)

var reportKinds = []string{
	model.ReportKindCalls,
	model.ReportKindQueues,
	model.ReportKindAgentState,
	model.ReportKindAgentActivity,
}

const (
	reportBucketPending     = "pending"
	reportBucketDirty       = "dirty"
	reportBucketReady       = "ready"
	reportBucketFailed      = "failed"
	reportBucketClaimLease  = 2 * time.Minute
	reportBootstrapLookback = 366 * 24 * time.Hour
)

func reportKindFromStore(kind string) string {
	switch strings.TrimSpace(kind) {
	case reports.RollupKindCalls:
		return model.ReportKindCalls
	case reports.RollupKindQueues:
		return model.ReportKindQueues
	case reports.RollupKindAgentState:
		return model.ReportKindAgentState
	case reports.RollupKindAgentActivity:
		return model.ReportKindAgentActivity
	default:
		return strings.TrimSpace(kind)
	}
}

// --- fact-write dirty marking ---

type reportDirtyKey struct {
	kind   string
	domain string
	bucket time.Time
}

// markReportBucketsDirty increments the revision and marks each bucket dirty
// inside the fact write transaction. It is intentionally batched by callers
// so one flush only touches each (kind,domain,hour) row once.
func markReportBucketsDirty(tx *gorm.DB, marks map[reportDirtyKey]struct{}) error {
	if len(marks) == 0 {
		return nil
	}
	now := timebase.Now()
	keys := make([]reportDirtyKey, 0, len(marks))
	for key := range marks {
		if key.kind == "" || key.domain == "" || key.bucket.IsZero() {
			continue
		}
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].kind != keys[j].kind {
			return keys[i].kind < keys[j].kind
		}
		if keys[i].domain != keys[j].domain {
			return keys[i].domain < keys[j].domain
		}
		return keys[i].bucket.Before(keys[j].bucket)
	})
	for _, key := range keys {
		bucket := timebase.StartOfHour(key.bucket)
		err := tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{
				{Name: "kind"}, {Name: "domain"}, {Name: "bucket_start"},
			},
			DoUpdates: clause.Assignments(map[string]any{
				"revision":   gorm.Expr("revision + 1"),
				"status":     reportBucketDirty,
				"updated_at": now,
			}),
		}).Create(&model.ReportBucket{
			Kind:        key.kind,
			Domain:      key.domain,
			BucketStart: bucket,
			Status:      reportBucketPending,
			Revision:    0,
			UpdatedAt:   now,
		}).Error
		if err != nil {
			return fmt.Errorf("mark report bucket dirty %s/%s/%s: %w", key.kind, key.domain, timebase.Format(bucket), err)
		}
	}
	return nil
}

func addReportMark(marks map[reportDirtyKey]struct{}, kind, domain string, at time.Time) {
	if marks == nil || at.IsZero() {
		return
	}
	domain = normalizeFlowDomain(domain)
	if domain == "" {
		return
	}
	marks[reportDirtyKey{kind: kind, domain: domain, bucket: timebase.StartOfHour(at)}] = struct{}{}
}

// --- worker-facing bucket lifecycle ---

func (r *ReportRepository) EnsureReportBuckets(ctx context.Context, domains []string, now time.Time) error {
	if r == nil || r.db == nil {
		return errors.New("store database is not configured")
	}
	closed := timebase.StartOfHour(now)
	if len(domains) == 0 {
		return nil
	}
	for _, raw := range domains {
		domain := normalizeFlowDomain(raw)
		if domain == "" {
			continue
		}
		if err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			for _, kind := range reportKinds {
				if err := ensureReportWatermarkTx(tx, kind, domain, now, closed); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

func ensureReportWatermarkTx(tx *gorm.DB, kind, domain string, now, closed time.Time) error {
	var wm model.ReportWatermark
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("kind = ? AND domain = ?", kind, domain).
		First(&wm).Error
	now = timebase.In(now)
	closed = timebase.StartOfHour(closed)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		earliest, err := reportBootstrapStart(tx, kind, domain, now)
		if err != nil {
			return err
		}
		if earliest.After(closed) {
			earliest = closed
		}
		// New watermarks publish the current closed boundary immediately.
		// Historical buckets are inserted as pending backfill rows and become
		// visible from the newest hour backwards as the worker rebuilds them.
		wm = model.ReportWatermark{
			Kind:         kind,
			Domain:       domain,
			StartAt:      closed,
			DataUntil:    closed,
			EnsuredUntil: closed,
			UpdatedAt:    now,
		}
		if err := tx.Create(&wm).Error; err != nil {
			return fmt.Errorf("create report watermark %s/%s: %w", kind, domain, err)
		}
		if earliest.Before(closed) {
			if err := insertReportBucketRows(tx, kind, domain, earliest, closed, now); err != nil {
				return err
			}
		}
	} else if err != nil {
		return fmt.Errorf("load report watermark %s/%s: %w", kind, domain, err)
	}
	from := wm.EnsuredUntil
	if from.IsZero() || from.Before(wm.DataUntil) {
		from = wm.DataUntil
	}
	if from.IsZero() || from.Before(wm.StartAt) {
		from = wm.StartAt
	}
	if from.IsZero() {
		from = closed
	}
	if from.Before(closed) {
		if err := insertReportBucketRows(tx, kind, domain, from, closed, now); err != nil {
			return err
		}
	}
	if wm.EnsuredUntil.Before(closed) {
		if err := tx.Model(&model.ReportWatermark{}).
			Where("kind = ? AND domain = ?", kind, domain).
			Updates(map[string]any{"ensured_until": closed, "updated_at": now}).Error; err != nil {
			return fmt.Errorf("advance ensured report watermark %s/%s: %w", kind, domain, err)
		}
	}
	return nil
}

func reportBootstrapStart(tx *gorm.DB, kind, domain string, now time.Time) (time.Time, error) {
	var earliest sql.NullTime
	var query string
	var args []any
	switch kind {
	case model.ReportKindCalls:
		query = "SELECT MIN(started_at) FROM cdr_calls WHERE domain = ?"
		args = []any{domain}
	case model.ReportKindQueues:
		query = "SELECT MIN(enqueued_at) FROM cdr_queue_attempts WHERE domain = ?"
		args = []any{domain}
	case model.ReportKindAgentState:
		query = "SELECT MIN(started_at) FROM agent_state_intervals WHERE domain = ?"
		args = []any{domain}
	case model.ReportKindAgentActivity:
		query = `SELECT MIN(l.started_at) FROM cdr_legs AS l
			JOIN cdr_calls AS c ON c.node = l.node AND c.call_id = l.call_id
			WHERE l.domain = ? AND l.leg_role = ? AND l.user_id > 0`
		args = []any{domain, "agent"}
	default:
		return timebase.StartOfHour(now), nil
	}
	if err := tx.Raw(query, args...).Row().Scan(&earliest); err != nil {
		return time.Time{}, fmt.Errorf("bootstrap report start %s/%s: %w", kind, domain, err)
	}
	earliestAt := timebase.StartOfHour(now)
	if earliest.Valid && !earliest.Time.IsZero() {
		earliestAt = timebase.StartOfHour(earliest.Time)
	}
	minAllowed := timebase.StartOfHour(now.Add(-reportBootstrapLookback))
	if earliestAt.Before(minAllowed) {
		earliestAt = minAllowed
	}
	return earliestAt, nil
}

func insertReportBucketRows(tx *gorm.DB, kind, domain string, from, to, now time.Time) error {
	from = timebase.StartOfHour(from)
	to = timebase.StartOfHour(to)
	if !from.Before(to) {
		return nil
	}
	rows := make([]model.ReportBucket, 0, 128)
	for cursor := from; cursor.Before(to); cursor = timebase.NextHour(cursor) {
		rows = append(rows, model.ReportBucket{
			Kind:        kind,
			Domain:      domain,
			BucketStart: cursor,
			Status:      reportBucketPending,
			UpdatedAt:   now,
		})
		if len(rows) >= 500 {
			if err := insertReportBucketChunk(tx, rows); err != nil {
				return err
			}
			rows = rows[:0]
		}
	}
	if len(rows) > 0 {
		if err := insertReportBucketChunk(tx, rows); err != nil {
			return err
		}
	}
	return nil
}

func insertReportBucketChunk(tx *gorm.DB, rows []model.ReportBucket) error {
	if err := tx.Clauses(clause.OnConflict{
		Columns: []clause.Column{
			{Name: "kind"}, {Name: "domain"}, {Name: "bucket_start"},
		},
		DoNothing: true,
	}).CreateInBatches(rows, 500).Error; err != nil {
		return fmt.Errorf("insert report bucket rows: %w", err)
	}
	return nil
}

// ClaimRollupBuckets leases due closed-hour bucket rebuild jobs. A lease
// avoids relying on database-specific SKIP LOCKED syntax.
func (r *ReportRepository) ClaimRollupBuckets(
	ctx context.Context,
	workerID string,
	now time.Time,
	limit int,
) ([]reports.BucketTask, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("store database is not configured")
	}
	if limit <= 0 || limit > 256 {
		limit = 32
	}
	now = timebase.In(now)
	closed := timebase.StartOfHour(now)
	leaseCutoff := now.Add(-reportBucketClaimLease)
	var candidates []model.ReportBucket
	if err := r.db.WithContext(ctx).
		Where("bucket_start < ?", closed).
		Where("(status IN ? OR built_revision < revision)",
			[]string{reportBucketPending, reportBucketDirty, reportBucketFailed}).
		Where("(next_attempt_at IS NULL OR next_attempt_at <= ?)", now).
		Where("(claimed_at IS NULL OR claimed_at < ?)", leaseCutoff).
		Order("bucket_start DESC, kind ASC, domain ASC").
		Limit(limit).
		Find(&candidates).Error; err != nil {
		return nil, fmt.Errorf("list report bucket candidates: %w", err)
	}
	tasks := make([]reports.BucketTask, 0, len(candidates))
	for _, row := range candidates {
		res := r.db.WithContext(ctx).Model(&model.ReportBucket{}).
			Where("kind = ? AND domain = ? AND bucket_start = ?", row.Kind, row.Domain, row.BucketStart).
			Where("(claimed_at IS NULL OR claimed_at < ?)", leaseCutoff).
			Updates(map[string]any{
				"claimed_by": workerID,
				"claimed_at": now,
				"updated_at": now,
			})
		if res.Error != nil {
			return nil, fmt.Errorf("claim report bucket %s/%s/%s: %w",
				row.Kind, row.Domain, timebase.Format(row.BucketStart), res.Error)
		}
		if res.RowsAffected == 0 {
			continue
		}
		tasks = append(tasks, reports.BucketTask{
			Kind:        reportKindFromStore(row.Kind),
			Domain:      row.Domain,
			BucketStart: timebase.In(row.BucketStart),
			Revision:    row.Revision,
			ClaimedBy:   workerID,
		})
	}
	return tasks, nil
}

func (r *ReportRepository) RebuildRollupBucket(
	ctx context.Context,
	task reports.BucketTask,
	closedBoundary time.Time,
) error {
	kind := reportKindFromStore(task.Kind)
	if kind == "" || task.Domain == "" || task.BucketStart.IsZero() {
		return errors.New("invalid report bucket task")
	}
	domain := normalizeFlowDomain(task.Domain)
	bucketStart := timebase.StartOfHour(task.BucketStart)
	closedBoundary = timebase.StartOfHour(closedBoundary)
	if !bucketStart.Before(closedBoundary) {
		return errors.New("refusing to build the open current hour")
	}
	now := timebase.Now()
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row model.ReportBucket
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("kind = ? AND domain = ? AND bucket_start = ?", kind, domain, bucketStart).
			First(&row).Error; err != nil {
			return fmt.Errorf("lock report bucket: %w", err)
		}
		if task.ClaimedBy != "" && row.ClaimedBy != task.ClaimedBy {
			return fmt.Errorf("report bucket claim lost: owner %q", row.ClaimedBy)
		}
		if err := rebuildReportBucketTx(tx, kind, domain, bucketStart, now); err != nil {
			return err
		}
		if err := tx.Model(&model.ReportBucket{}).
			Where("kind = ? AND domain = ? AND bucket_start = ?", kind, domain, bucketStart).
			Updates(map[string]any{
				"built_revision":  row.Revision,
				"status":          reportBucketReady,
				"attempt_count":   0,
				"next_attempt_at": nil,
				"claimed_by":      "",
				"claimed_at":      nil,
				"built_at":        now,
				"last_error":      "",
				"updated_at":      now,
			}).Error; err != nil {
			return fmt.Errorf("mark report bucket ready: %w", err)
		}
		return advanceReportWatermarkTx(tx, kind, domain, closedBoundary, now)
	})
}

func (r *ReportRepository) FailRollupBucket(
	ctx context.Context,
	task reports.BucketTask,
	failure string,
	now time.Time,
) error {
	kind := reportKindFromStore(task.Kind)
	domain := normalizeFlowDomain(task.Domain)
	bucketStart := timebase.StartOfHour(task.BucketStart)
	now = timebase.In(now)
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row model.ReportBucket
		if err := tx.Where("kind = ? AND domain = ? AND bucket_start = ?", kind, domain, bucketStart).
			First(&row).Error; err != nil {
			return err
		}
		delay := time.Second
		for i := 0; i < row.AttemptCount+1 && delay < 5*time.Minute; i++ {
			delay *= 2
		}
		if delay > 5*time.Minute {
			delay = 5 * time.Minute
		}
		next := now.Add(delay)
		if len(failure) > 512 {
			failure = failure[:512]
		}
		query := tx.Model(&model.ReportBucket{}).
			Where("kind = ? AND domain = ? AND bucket_start = ?", kind, domain, bucketStart)
		if task.ClaimedBy != "" {
			query = query.Where("claimed_by = ?", task.ClaimedBy)
		}
		return query.Updates(map[string]any{
			"status":          reportBucketFailed,
			"attempt_count":   row.AttemptCount + 1,
			"next_attempt_at": next,
			"claimed_by":      "",
			"claimed_at":      nil,
			"last_error":      failure,
			"updated_at":      now,
		}).Error
	})
}

func advanceReportWatermarkTx(
	tx *gorm.DB,
	kind, domain string,
	closedBoundary, now time.Time,
) error {
	var wm model.ReportWatermark
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("kind = ? AND domain = ?", kind, domain).First(&wm).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		return err
	}
	newStart := wm.StartAt
	// Extend the published start backwards only through contiguous ready
	// historical buckets. This lets recent reports work while backfill runs.
	for steps := 0; steps < 10000; steps++ {
		var prev model.ReportBucket
		err := tx.Where("kind = ? AND domain = ? AND bucket_start < ?", kind, domain, newStart).
			Order("bucket_start DESC").
			Limit(1).
			Find(&prev).Error
		if err != nil {
			return err
		}
		if prev.BucketStart.IsZero() || prev.Status != reportBucketReady || prev.BuiltRevision != prev.Revision {
			break
		}
		newStart = timebase.In(prev.BucketStart)
	}
	newUntil := wm.DataUntil
	if newUntil.Before(newStart) {
		newUntil = newStart
	}
	if newUntil.Before(closedBoundary) {
		var bad model.ReportBucket
		err := tx.Where("kind = ? AND domain = ? AND bucket_start >= ? AND bucket_start < ?",
			kind, domain, newUntil, closedBoundary).
			Where("status <> ? OR built_revision <> revision", reportBucketReady).
			Order("bucket_start ASC").
			Limit(1).
			Find(&bad).Error
		if err != nil {
			return err
		}
		if bad.BucketStart.IsZero() {
			newUntil = closedBoundary
		} else {
			newUntil = timebase.In(bad.BucketStart)
		}
	}
	updates := map[string]any{"updated_at": now}
	changed := false
	if !newStart.Equal(wm.StartAt) {
		updates["start_at"] = newStart
		changed = true
	}
	if !newUntil.Equal(wm.DataUntil) {
		updates["data_until"] = newUntil
		changed = true
	}
	if !changed {
		return nil
	}
	return tx.Model(&model.ReportWatermark{}).
		Where("kind = ? AND domain = ?", kind, domain).
		Updates(updates).Error
}

// --- rollup rebuild / aggregation ---

func rebuildReportBucketTx(tx *gorm.DB, kind, domain string, bucketStart, now time.Time) error {
	switch kind {
	case model.ReportKindCalls:
		return rebuildCallRollupTx(tx, domain, bucketStart, now)
	case model.ReportKindQueues:
		return rebuildQueueRollupTx(tx, domain, bucketStart, now)
	case model.ReportKindAgentState:
		return rebuildAgentStateRollupTx(tx, domain, bucketStart, now)
	case model.ReportKindAgentActivity:
		return rebuildAgentActivityRollupTx(tx, domain, bucketStart, now)
	default:
		return fmt.Errorf("unknown report kind %q", kind)
	}
}

func rebuildCallRollupTx(tx *gorm.DB, domain string, bucketStart, now time.Time) error {
	bucketEnd := timebase.NextHour(bucketStart)
	if err := tx.Where("domain = ? AND bucket_start = ?", domain, bucketStart).
		Delete(&model.ReportCallRollup{}).Error; err != nil {
		return fmt.Errorf("clear call rollup: %w", err)
	}
	var rows []struct {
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
		Where("domain = ? AND started_at >= ? AND started_at < ? AND finalized_at IS NOT NULL",
			domain, bucketStart, bucketEnd).
		Group("direction").
		Scan(&rows).Error; err != nil {
		return fmt.Errorf("aggregate call rollup: %w", err)
	}
	for _, row := range rows {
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
	return nil
}

func rebuildQueueRollupTx(tx *gorm.DB, domain string, bucketStart, now time.Time) error {
	bucketEnd := timebase.NextHour(bucketStart)
	if err := tx.Where("domain = ? AND bucket_start = ?", domain, bucketStart).
		Delete(&model.ReportQueueRollup{}).Error; err != nil {
		return fmt.Errorf("clear queue rollup: %w", err)
	}
	var rows []struct {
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
			COUNT(*) AS finished,
			COALESCE(SUM(wait_seconds), 0) AS wait_sum_seconds,
			COUNT(*) AS wait_count,
			COALESCE(SUM(CASE WHEN LOWER(TRIM(result)) = 'answered' THEN wait_seconds ELSE 0 END), 0) AS answered_wait_sum_seconds,
			SUM(CASE WHEN LOWER(TRIM(result)) = 'answered' THEN 1 ELSE 0 END) AS answered_count,
			SUM(CASE WHEN LOWER(TRIM(result)) = 'answered' AND service_level_target_seconds > 0 AND wait_seconds <= service_level_target_seconds THEN 1 ELSE 0 END) AS answered_within_target,
			COALESCE(MAX(wait_seconds), 0) AS max_wait_seconds`).
		Where("domain = ? AND enqueued_at >= ? AND enqueued_at < ? AND finished = ?",
			domain, bucketStart, bucketEnd, true).
		Group("queue_name, result").
		Scan(&rows).Error; err != nil {
		return fmt.Errorf("aggregate queue rollup: %w", err)
	}
	for _, row := range rows {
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
	return nil
}

func rebuildAgentStateRollupTx(tx *gorm.DB, domain string, bucketStart, now time.Time) error {
	bucketEnd := timebase.NextHour(bucketStart)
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
	}
	totals := make(map[stateAgg]int64)
	for _, item := range intervals {
		start := item.StartedAt
		if start.Before(bucketStart) {
			start = bucketStart
		}
		end := bucketEnd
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
		totals[key] += end.Sub(start).Milliseconds()
	}
	for key, millis := range totals {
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
	return nil
}

func rebuildAgentActivityRollupTx(tx *gorm.DB, domain string, bucketStart, now time.Time) error {
	bucketEnd := timebase.NextHour(bucketStart)
	if err := tx.Where("domain = ? AND bucket_start = ?", domain, bucketStart).
		Delete(&model.ReportAgentActivityRollup{}).Error; err != nil {
		return fmt.Errorf("clear agent activity rollup: %w", err)
	}
	var activityRows []struct {
		UserID      uint64 `gorm:"column:user_id"`
		Offered     int64  `gorm:"column:offered"`
		Answered    int64  `gorm:"column:answered"`
		TalkSeconds int64  `gorm:"column:talk_seconds"`
	}
	if err := tx.Table("cdr_legs AS l").
		Joins("JOIN cdr_calls AS c ON c.node = l.node AND c.call_id = l.call_id").
		Select(`l.user_id,
			COUNT(*) AS offered,
			SUM(CASE WHEN l.answered_at IS NOT NULL THEN 1 ELSE 0 END) AS answered,
			COALESCE(SUM(CASE WHEN l.answered_at IS NOT NULL THEN l.bill_seconds ELSE 0 END), 0) AS talk_seconds`).
		Where(`l.domain = ? AND l.leg_role = ? AND l.user_id > 0
			AND (l.queue_attempt_id IS NOT NULL OR l.queue_name <> '')
			AND c.finalized_at IS NOT NULL
			AND l.started_at >= ? AND l.started_at < ?`,
			domain, "agent", bucketStart, bucketEnd).
		Group("l.user_id").
		Scan(&activityRows).Error; err != nil {
		return fmt.Errorf("aggregate agent activity rollup: %w", err)
	}
	answeredCalls := make(map[uint64]int64)
	var answerRows []struct {
		UserID        uint64 `gorm:"column:user_id"`
		AnsweredCalls int64  `gorm:"column:answered_calls"`
	}
	if err := tx.Model(&model.ReportAnsweredCall{}).
		Select("user_id, COUNT(*) AS answered_calls").
		Where("domain = ? AND bucket_start = ?", domain, bucketStart).
		Group("user_id").
		Scan(&answerRows).Error; err != nil {
		return fmt.Errorf("aggregate answered call attribution: %w", err)
	}
	for _, row := range answerRows {
		answeredCalls[row.UserID] = row.AnsweredCalls
	}
	byUser := make(map[uint64]model.ReportAgentActivityRollup)
	for _, row := range activityRows {
		byUser[row.UserID] = model.ReportAgentActivityRollup{
			Domain:        domain,
			BucketStart:   bucketStart,
			UserID:        row.UserID,
			Offered:       row.Offered,
			Answered:      row.Answered,
			AnsweredCalls: answeredCalls[row.UserID],
			TalkSeconds:   row.TalkSeconds,
			UpdatedAt:     now,
		}
		delete(answeredCalls, row.UserID)
	}
	for userID, count := range answeredCalls {
		if count <= 0 {
			continue
		}
		byUser[userID] = model.ReportAgentActivityRollup{
			Domain:        domain,
			BucketStart:   bucketStart,
			UserID:        userID,
			AnsweredCalls: count,
			UpdatedAt:     now,
		}
	}
	users := make([]uint64, 0, len(byUser))
	for userID := range byUser {
		users = append(users, userID)
	}
	sort.Slice(users, func(i, j int) bool { return users[i] < users[j] })
	for _, userID := range users {
		item := byUser[userID]
		if err := tx.Create(&item).Error; err != nil {
			return fmt.Errorf("insert agent activity rollup: %w", err)
		}
	}
	return nil
}

// --- report query helpers ---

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
	query := r.db.WithContext(ctx).Model(&model.ReportCallRollup{}).
		Where("domain = ? AND bucket_start >= ? AND bucket_start < ?", normalizeFlowDomain(domain), from, to)
	if direction != "" {
		query = query.Where("direction = ?", direction)
	}
	var rows []model.ReportCallRollup
	if err := query.Order("bucket_start, direction").Find(&rows).Error; err != nil {
		return fmt.Errorf("query call rollups: %w", err)
	}
	for _, row := range rows {
		if err := fn(reports.CallRollupRow{
			BucketStart:              timebase.In(row.BucketStart),
			Direction:                row.Direction,
			Total:                    row.Total,
			SystemAnswered:           row.SystemAnswered,
			Answered:                 row.Answered,
			BillSeconds:              row.BillSeconds,
			AgentTalkSeconds:         row.AgentTalkSeconds,
			AnsweredBillSeconds:      row.AnsweredBillSeconds,
			AnsweredAgentTalkSeconds: row.AnsweredAgentTalkSeconds,
		}); err != nil {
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
	query := r.db.WithContext(ctx).Model(&model.ReportQueueRollup{}).
		Where("domain = ? AND bucket_start >= ? AND bucket_start < ?", normalizeFlowDomain(domain), from, to)
	if queueName != "" {
		query = query.Where("queue_name = ?", queueName)
	}
	var rows []model.ReportQueueRollup
	if err := query.Order("bucket_start, queue_name, result").Find(&rows).Error; err != nil {
		return fmt.Errorf("query queue rollups: %w", err)
	}
	for _, row := range rows {
		if err := fn(reports.QueueRollupRow{
			BucketStart:            timebase.In(row.BucketStart),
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
		}); err != nil {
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
	query := r.db.WithContext(ctx).Model(&model.ReportAgentStateRollup{}).
		Where("domain = ? AND bucket_start >= ? AND bucket_start < ?", normalizeFlowDomain(domain), from, to)
	if userID > 0 {
		query = query.Where("user_id = ?", userID)
	}
	var rows []model.ReportAgentStateRollup
	if err := query.Order("bucket_start, user_id, state, pause_reason").Find(&rows).Error; err != nil {
		return fmt.Errorf("query agent state rollups: %w", err)
	}
	for _, row := range rows {
		if err := fn(reports.AgentStateRollupRow{
			BucketStart:    timebase.In(row.BucketStart),
			UserID:         row.UserID,
			State:          row.State,
			PauseReason:    row.PauseReason,
			DurationMillis: row.DurationMillis,
		}); err != nil {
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
	query := r.db.WithContext(ctx).Model(&model.ReportAgentActivityRollup{}).
		Where("domain = ? AND bucket_start >= ? AND bucket_start < ?", normalizeFlowDomain(domain), from, to)
	if userID > 0 {
		query = query.Where("user_id = ?", userID)
	}
	var rows []model.ReportAgentActivityRollup
	if err := query.Order("bucket_start, user_id").Find(&rows).Error; err != nil {
		return fmt.Errorf("query agent activity rollups: %w", err)
	}
	for _, row := range rows {
		if err := fn(reports.AgentActivityRollupRow{
			BucketStart:   timebase.In(row.BucketStart),
			UserID:        row.UserID,
			Offered:       row.Offered,
			Answered:      row.Answered,
			AnsweredCalls: row.AnsweredCalls,
			TalkSeconds:   row.TalkSeconds,
		}); err != nil {
			return err
		}
	}
	return nil
}

func (r *ReportRepository) ReportWindow(
	ctx context.Context,
	kind, domain string,
	now time.Time,
) (reports.ReportWindow, error) {
	kind = reportKindFromStore(kind)
	domain = normalizeFlowDomain(domain)
	closed := timebase.StartOfHour(now)
	var wm model.ReportWatermark
	err := r.db.WithContext(ctx).
		Where("kind = ? AND domain = ?", kind, domain).
		First(&wm).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return reports.ReportWindow{StartAt: closed, DataUntil: closed, Initialized: false}, nil
	}
	if err != nil {
		return reports.ReportWindow{}, fmt.Errorf("load report watermark: %w", err)
	}
	start := timebase.In(wm.StartAt)
	until := timebase.In(wm.DataUntil)
	if until.Before(start) {
		until = start
	}
	if until.After(closed) {
		until = closed
	}
	var backlog int64
	if err := r.db.WithContext(ctx).Model(&model.ReportBucket{}).
		Where("kind = ? AND domain = ? AND bucket_start < ?", kind, domain, start).
		Where("status <> ? OR built_revision <> revision", reportBucketReady).
		Limit(1).
		Count(&backlog).Error; err != nil {
		return reports.ReportWindow{}, fmt.Errorf("check report backfill backlog: %w", err)
	}
	return reports.ReportWindow{
		StartAt:     start,
		DataUntil:   until,
		Initialized: true,
		Backfilling: backlog > 0,
	}, nil
}

// RollupBucketStates returns the current readiness/version rows for a closed
// range, enabling the report service to verify a read did not race with a
// dirty write or rebuild.
func (r *ReportRepository) RollupBucketStates(
	ctx context.Context,
	kind, domain string,
	from, to time.Time,
) ([]reports.RollupBucketState, error) {
	kind = reportKindFromStore(kind)
	domain = normalizeFlowDomain(domain)
	from = timebase.StartOfHour(from)
	to = timebase.StartOfHour(to)
	if !from.Before(to) {
		return nil, nil
	}
	var rows []model.ReportBucket
	if err := r.db.WithContext(ctx).
		Select("bucket_start", "status", "revision", "built_revision").
		Where("kind = ? AND domain = ? AND bucket_start >= ? AND bucket_start < ?", kind, domain, from, to).
		Order("bucket_start ASC").
		Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("load report bucket states: %w", err)
	}
	result := make([]reports.RollupBucketState, 0, len(rows))
	for _, row := range rows {
		result = append(result, reports.RollupBucketState{
			BucketStart:   timebase.In(row.BucketStart),
			Status:        row.Status,
			Revision:      row.Revision,
			BuiltRevision: row.BuiltRevision,
		})
	}
	return result, nil
}

func (r *ReportRepository) PendingBuckets(
	ctx context.Context,
	kind, domain string,
	from, to time.Time,
) ([]time.Time, error) {
	kind = reportKindFromStore(kind)
	domain = normalizeFlowDomain(domain)
	from = timebase.StartOfHour(from)
	to = timebase.StartOfHour(to)
	if !from.Before(to) {
		return nil, nil
	}
	var rows []model.ReportBucket
	if err := r.db.WithContext(ctx).
		Select("bucket_start", "status", "revision", "built_revision").
		Where("kind = ? AND domain = ? AND bucket_start >= ? AND bucket_start < ?", kind, domain, from, to).
		Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("load report bucket readiness: %w", err)
	}
	byBucket := make(map[time.Time]model.ReportBucket, len(rows))
	for _, row := range rows {
		byBucket[timebase.StartOfHour(row.BucketStart)] = row
	}
	pending := make([]time.Time, 0)
	for cursor := from; cursor.Before(to); cursor = timebase.NextHour(cursor) {
		row, ok := byBucket[cursor]
		if !ok || row.Status != reportBucketReady || row.BuiltRevision != row.Revision {
			pending = append(pending, cursor)
		}
	}
	return pending, nil
}

// purgeReportKindBeforeTx removes rollup rows and bucket metadata strictly
// before cutoffBucket and advances the kind's watermarks so reports stop
// advertising deleted history.
func purgeReportKindBeforeTx(tx *gorm.DB, kind string, cutoffBucket, now time.Time) error {
	cutoffBucket = timebase.StartOfHour(cutoffBucket)
	var rollups []any
	switch kind {
	case model.ReportKindCalls:
		rollups = []any{&model.ReportCallRollup{}}
	case model.ReportKindQueues:
		rollups = []any{&model.ReportQueueRollup{}}
	case model.ReportKindAgentState:
		rollups = []any{&model.ReportAgentStateRollup{}}
	case model.ReportKindAgentActivity:
		rollups = []any{&model.ReportAgentActivityRollup{}}
	default:
		return fmt.Errorf("unknown report kind %q", kind)
	}
	for _, rollup := range rollups {
		if err := tx.Where("bucket_start < ?", cutoffBucket).Delete(rollup).Error; err != nil {
			return fmt.Errorf("purge report rollups %s: %w", kind, err)
		}
	}
	if err := tx.Where("kind = ? AND bucket_start < ?", kind, cutoffBucket).
		Delete(&model.ReportBucket{}).Error; err != nil {
		return fmt.Errorf("purge report buckets %s: %w", kind, err)
	}
	var watermarks []model.ReportWatermark
	if err := tx.Where("kind = ? AND (start_at < ? OR data_until < ? OR ensured_until < ?)",
		kind, cutoffBucket, cutoffBucket, cutoffBucket).Find(&watermarks).Error; err != nil {
		return fmt.Errorf("load report watermarks %s: %w", kind, err)
	}
	for _, wm := range watermarks {
		updates := map[string]any{"updated_at": now}
		if wm.StartAt.Before(cutoffBucket) {
			updates["start_at"] = cutoffBucket
		}
		if wm.DataUntil.Before(cutoffBucket) {
			updates["data_until"] = cutoffBucket
		}
		if wm.EnsuredUntil.Before(cutoffBucket) {
			updates["ensured_until"] = cutoffBucket
		}
		if err := tx.Model(&model.ReportWatermark{}).
			Where("kind = ? AND domain = ?", kind, wm.Domain).
			Updates(updates).Error; err != nil {
			return fmt.Errorf("advance report watermark %s/%s: %w", kind, wm.Domain, err)
		}
	}
	return nil
}
