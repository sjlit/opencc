package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/sjlit/opencc/internal/reports/facts"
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
	reportBootstrapLookback = (5*366 + 35) * 24 * time.Hour
)

func reportKindFromStore(kind string) string {
	switch strings.TrimSpace(kind) {
	case facts.RollupKindCalls:
		return model.ReportKindCalls
	case facts.RollupKindQueues:
		return model.ReportKindQueues
	case facts.RollupKindAgentState:
		return model.ReportKindAgentState
	case facts.RollupKindAgentActivity:
		return model.ReportKindAgentActivity
	default:
		return strings.TrimSpace(kind)
	}
}

func gormContext(tx *gorm.DB) context.Context {
	if tx != nil && tx.Statement != nil && tx.Statement.Context != nil {
		return tx.Statement.Context
	}
	return context.Background()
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
			Status:      reportBucketDirty,
			Revision:    1,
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
				if err := ensureReportWatermarkTx(tx, r.querySource, kind, domain, now, closed); err != nil {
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

func ensureReportWatermarkTx(tx *gorm.DB, backend CDRReportSource, kind, domain string, now, closed time.Time) error {
	var wm model.ReportWatermark
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("kind = ? AND domain = ?", kind, domain).
		First(&wm).Error
	now = timebase.In(now)
	closed = timebase.StartOfHour(closed)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		earliest, err := reportBootstrapStart(tx, backend, kind, domain, now)
		if err != nil {
			return err
		}
		if earliest.After(closed) {
			earliest = closed
		}
		wm = model.ReportWatermark{
			Kind: kind, Domain: domain, StartAt: closed, DataUntil: closed,
			EnsuredUntil: closed, UpdatedAt: now,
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

func reportBootstrapStart(tx *gorm.DB, backend CDRReportSource, kind, domain string, now time.Time) (time.Time, error) {
	now = timebase.In(now)
	earliestAt := timebase.StartOfHour(now)
	if kind == model.ReportKindAgentState {
		var earliest sql.NullTime
		if err := tx.Raw("SELECT MIN(started_at) FROM agent_state_intervals WHERE domain = ?", domain).Row().Scan(&earliest); err != nil {
			return time.Time{}, fmt.Errorf("bootstrap report start %s/%s: %w", kind, domain, err)
		}
		if earliest.Valid && !earliest.Time.IsZero() {
			earliestAt = timebase.StartOfHour(earliest.Time)
		}
	} else {
		if backend == nil {
			return time.Time{}, errors.New("cdr backend is not configured")
		}
		earliest, found, err := backend.BootstrapEarliest(gormContext(tx), kind, domain, now)
		if err != nil {
			return time.Time{}, err
		}
		if found {
			earliestAt = timebase.StartOfHour(earliest)
		}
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
) ([]facts.BucketTask, error) {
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
	tasks := make([]facts.BucketTask, 0, len(candidates))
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
		tasks = append(tasks, facts.BucketTask{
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
	task facts.BucketTask,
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
		if err := rebuildReportBucketTx(tx, r.querySource, kind, domain, bucketStart, now, row.Revision); err != nil {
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
	task facts.BucketTask,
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

func rebuildReportBucketTx(tx *gorm.DB, backend CDRReportSource, kind, domain string, bucketStart, now time.Time, version uint64) error {
	switch kind {
	case model.ReportKindCalls:
		return rebuildCallRollupTx(tx, backend, domain, bucketStart, now, version)
	case model.ReportKindQueues:
		return rebuildQueueRollupTx(tx, backend, domain, bucketStart, now, version)
	case model.ReportKindAgentState:
		return rebuildAgentStateRollupTx(tx, domain, bucketStart, now)
	case model.ReportKindAgentActivity:
		return rebuildAgentActivityRollupTx(tx, backend, domain, bucketStart, now, version)
	default:
		return fmt.Errorf("unknown report kind %q", kind)
	}
}

func rebuildCallRollupTx(tx *gorm.DB, backend CDRReportSource, domain string, bucketStart, now time.Time, version uint64) error {
	if backend == nil {
		return errors.New("cdr backend is not configured")
	}
	bucketEnd := timebase.NextHour(bucketStart)
	rows, err := backend.AggregateCallRollup(gormContext(tx), domain, bucketStart, bucketEnd)
	if err != nil {
		return err
	}
	if rollup, ok := backend.(rollupBucketStore); ok {
		payload := make([]facts.CallRollupRow, 0, len(rows))
		for _, row := range rows {
			payload = append(payload, facts.CallRollupRow{
				BucketStart: bucketStart, Direction: row.Direction,
				Total: row.Total, SystemAnswered: row.SystemAnswered,
				Answered:    row.Answered,
				BillSeconds: row.BillSeconds, AgentTalkSeconds: row.AgentTalkSeconds,
				AnsweredBillSeconds:      row.AnsweredBillSeconds,
				AnsweredAgentTalkSeconds: row.AnsweredAgentTalkSeconds,
			})
		}
		return rollup.upsertReportRollupBucket(gormContext(tx), model.ReportKindCalls, domain, bucketStart, version, payload)
	}
	if err := tx.Where("domain = ? AND bucket_start = ?", domain, bucketStart).
		Delete(&model.ReportCallRollup{}).Error; err != nil {
		return fmt.Errorf("clear call rollup: %w", err)
	}
	for _, row := range rows {
		item := model.ReportCallRollup{
			Domain: domain, BucketStart: bucketStart, Direction: row.Direction,
			Total: row.Total, SystemAnswered: row.SystemAnswered, Answered: row.Answered,
			Unanswered: row.Total - row.Answered, BillSeconds: row.BillSeconds,
			AgentTalkSeconds: row.AgentTalkSeconds, AnsweredBillSeconds: row.AnsweredBillSeconds,
			AnsweredAgentTalkSeconds: row.AnsweredAgentTalkSeconds, UpdatedAt: now,
		}
		if err := tx.Create(&item).Error; err != nil {
			return fmt.Errorf("insert call rollup: %w", err)
		}
	}
	return nil
}

func rebuildQueueRollupTx(tx *gorm.DB, backend CDRReportSource, domain string, bucketStart, now time.Time, version uint64) error {
	if backend == nil {
		return errors.New("cdr backend is not configured")
	}
	bucketEnd := timebase.NextHour(bucketStart)
	rows, err := backend.AggregateQueueRollup(gormContext(tx), domain, bucketStart, bucketEnd)
	if err != nil {
		return err
	}
	if rollup, ok := backend.(rollupBucketStore); ok {
		payload := make([]facts.QueueRollupRow, 0, len(rows))
		for _, row := range rows {
			payload = append(payload, facts.QueueRollupRow{
				BucketStart: bucketStart, QueueName: row.QueueName, Result: row.Result,
				Count: row.Count, Finished: row.Finished, WaitSumSeconds: row.WaitSumSeconds,
				WaitCount: row.WaitCount, AnsweredWaitSumSeconds: row.AnsweredWaitSumSeconds,
				AnsweredCount: row.AnsweredCount, AnsweredWithinTarget: row.AnsweredWithinTarget,
				MaxWaitSeconds: row.MaxWaitSeconds,
			})
		}
		return rollup.upsertReportRollupBucket(gormContext(tx), model.ReportKindQueues, domain, bucketStart, version, payload)
	}
	if err := tx.Where("domain = ? AND bucket_start = ?", domain, bucketStart).
		Delete(&model.ReportQueueRollup{}).Error; err != nil {
		return fmt.Errorf("clear queue rollup: %w", err)
	}
	for _, row := range rows {
		item := model.ReportQueueRollup{
			Domain: domain, BucketStart: bucketStart, QueueName: row.QueueName, Result: row.Result,
			Count: row.Count, Finished: row.Finished, WaitSumSeconds: row.WaitSumSeconds,
			WaitCount: row.WaitCount, AnsweredWaitSumSeconds: row.AnsweredWaitSumSeconds,
			AnsweredCount: row.AnsweredCount, AnsweredWithinTarget: row.AnsweredWithinTarget,
			MaxWaitSeconds: row.MaxWaitSeconds, UpdatedAt: now,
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

func rebuildAgentActivityRollupTx(tx *gorm.DB, backend CDRReportSource, domain string, bucketStart, now time.Time, version uint64) error {
	if backend == nil {
		return errors.New("cdr backend is not configured")
	}
	bucketEnd := timebase.NextHour(bucketStart)
	activityRows, answeredCalls, err := backend.AggregateAgentActivity(gormContext(tx), domain, bucketStart, bucketEnd)
	if err != nil {
		return err
	}
	if rollup, ok := backend.(rollupBucketStore); ok {
		byUser := make(map[uint64]facts.AgentActivityRollupRow)
		for _, row := range activityRows {
			byUser[row.UserID] = facts.AgentActivityRollupRow{
				BucketStart: bucketStart, UserID: row.UserID,
				Offered: row.Offered, Answered: row.Answered,
				AnsweredCalls: answeredCalls[row.UserID], TalkSeconds: row.TalkSeconds,
			}
			delete(answeredCalls, row.UserID)
		}
		for userID, count := range answeredCalls {
			if count <= 0 {
				continue
			}
			byUser[userID] = facts.AgentActivityRollupRow{
				BucketStart: bucketStart, UserID: userID, AnsweredCalls: count,
			}
		}
		users := make([]uint64, 0, len(byUser))
		for userID := range byUser {
			users = append(users, userID)
		}
		sort.Slice(users, func(i, j int) bool { return users[i] < users[j] })
		payload := make([]facts.AgentActivityRollupRow, 0, len(users))
		for _, userID := range users {
			payload = append(payload, byUser[userID])
		}
		return rollup.upsertReportRollupBucket(gormContext(tx), model.ReportKindAgentActivity, domain, bucketStart, version, payload)
	}
	if err := tx.Where("domain = ? AND bucket_start = ?", domain, bucketStart).
		Delete(&model.ReportAgentActivityRollup{}).Error; err != nil {
		return fmt.Errorf("clear agent activity rollup: %w", err)
	}
	byUser := make(map[uint64]model.ReportAgentActivityRollup)
	for _, row := range activityRows {
		byUser[row.UserID] = model.ReportAgentActivityRollup{
			Domain: domain, BucketStart: bucketStart, UserID: row.UserID,
			Offered: row.Offered, Answered: row.Answered,
			AnsweredCalls: answeredCalls[row.UserID], TalkSeconds: row.TalkSeconds, UpdatedAt: now,
		}
		delete(answeredCalls, row.UserID)
	}
	for userID, count := range answeredCalls {
		if count <= 0 {
			continue
		}
		byUser[userID] = model.ReportAgentActivityRollup{
			Domain: domain, BucketStart: bucketStart, UserID: userID,
			AnsweredCalls: count, UpdatedAt: now,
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
	fn func(facts.CallRollupRow) error,
) error {
	if !from.Before(to) {
		return nil
	}
	if r.rollups != nil {
		from, to = timebase.In(from), timebase.In(to)
		return r.rollups.forEachReportRollupBucket(ctx, model.ReportKindCalls, domain, from, to,
			func(bucketStart time.Time, payload string) error {
				var rows []facts.CallRollupRow
				if err := json.Unmarshal([]byte(payload), &rows); err != nil {
					return fmt.Errorf("decode call rollup bucket: %w", err)
				}
				for _, row := range rows {
					row.BucketStart = bucketStart
					if direction != "" && row.Direction != direction {
						continue
					}
					if err := fn(row); err != nil {
						return err
					}
				}
				return nil
			})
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
		if err := fn(facts.CallRollupRow{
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
	fn func(facts.QueueRollupRow) error,
) error {
	if !from.Before(to) {
		return nil
	}
	if r.rollups != nil {
		from, to = timebase.In(from), timebase.In(to)
		return r.rollups.forEachReportRollupBucket(ctx, model.ReportKindQueues, domain, from, to,
			func(bucketStart time.Time, payload string) error {
				var rows []facts.QueueRollupRow
				if err := json.Unmarshal([]byte(payload), &rows); err != nil {
					return fmt.Errorf("decode queue rollup bucket: %w", err)
				}
				for _, row := range rows {
					row.BucketStart = bucketStart
					if queueName != "" && row.QueueName != queueName {
						continue
					}
					if err := fn(row); err != nil {
						return err
					}
				}
				return nil
			})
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
		if err := fn(facts.QueueRollupRow{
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
	fn func(facts.AgentStateRollupRow) error,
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
		if err := fn(facts.AgentStateRollupRow{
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
	fn func(facts.AgentActivityRollupRow) error,
) error {
	if !from.Before(to) {
		return nil
	}
	if r.rollups != nil {
		from, to = timebase.In(from), timebase.In(to)
		return r.rollups.forEachReportRollupBucket(ctx, model.ReportKindAgentActivity, domain, from, to,
			func(bucketStart time.Time, payload string) error {
				var rows []facts.AgentActivityRollupRow
				if err := json.Unmarshal([]byte(payload), &rows); err != nil {
					return fmt.Errorf("decode agent activity rollup bucket: %w", err)
				}
				for _, row := range rows {
					row.BucketStart = bucketStart
					if userID > 0 && row.UserID != userID {
						continue
					}
					if err := fn(row); err != nil {
						return err
					}
				}
				return nil
			})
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
		if err := fn(facts.AgentActivityRollupRow{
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
) (facts.ReportWindow, error) {
	kind = reportKindFromStore(kind)
	domain = normalizeFlowDomain(domain)
	closed := timebase.StartOfHour(now)
	var wm model.ReportWatermark
	err := r.db.WithContext(ctx).
		Where("kind = ? AND domain = ?", kind, domain).
		First(&wm).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return facts.ReportWindow{StartAt: closed, DataUntil: closed, Initialized: false}, nil
	}
	if err != nil {
		return facts.ReportWindow{}, fmt.Errorf("load report watermark: %w", err)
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
		return facts.ReportWindow{}, fmt.Errorf("check report backfill backlog: %w", err)
	}
	return facts.ReportWindow{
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
) ([]facts.RollupBucketState, error) {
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
	result := make([]facts.RollupBucketState, 0, len(rows))
	for _, row := range rows {
		result = append(result, facts.RollupBucketState{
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
