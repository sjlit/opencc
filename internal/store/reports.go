package store

import (
	"context"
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

// ReportRepository backs agent state history persistence and report queries.
type ReportRepository struct {
	db *gorm.DB
}

func (s *Store) Reports() *ReportRepository {
	return &ReportRepository{db: s.db}
}

// --- reports.HistoryStore ---

func (r *ReportRepository) CreateInterval(ctx context.Context, row reports.StateInterval) (uint64, error) {
	now := timebase.Now()
	m := model.AgentStateInterval{
		Domain:          normalizeFlowDomain(row.Domain),
		UserID:          row.UserID,
		DeviceNumber:    row.DeviceNumber,
		State:           row.State,
		PauseReason:     row.PauseReason,
		CallID:          row.CallID,
		StartedAt:       timebase.In(row.StartedAt),
		LastSeenAt:      timePtr(row.LastSeenAt),
		EndedAt:         timePtr(row.EndedAt),
		DurationSeconds: row.DurationSeconds,
		EndReason:       row.EndReason,
		UpdatedAt:       now,
	}
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&m).Error; err != nil {
			return fmt.Errorf("create agent interval: %w", err)
		}
		return markAgentIntervalStartTx(tx, m.Domain, m.StartedAt)
	})
	if err != nil {
		return 0, err
	}
	return m.ID, nil
}

func (r *ReportRepository) CloseInterval(ctx context.Context, id uint64, endedAt time.Time, endReason string) error {
	endedAt = timebase.In(endedAt)
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row model.AgentStateInterval
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND ended_at IS NULL", id).First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return fmt.Errorf("load agent interval %d: %w", id, err)
		}
		closeAt := endedAt
		if closeAt.Before(row.StartedAt) {
			closeAt = row.StartedAt
		}
		lastSeen := row.StartedAt
		if closeAt.After(lastSeen) {
			lastSeen = closeAt
		}
		if row.LastSeenAt != nil && row.LastSeenAt.After(lastSeen) {
			lastSeen = *row.LastSeenAt
		}
		var seconds int64
		if closeAt.After(row.StartedAt) {
			seconds = int64(closeAt.Sub(row.StartedAt) / time.Second)
		}
		res := tx.Model(&model.AgentStateInterval{}).
			Where("id = ? AND ended_at IS NULL", id).
			Updates(map[string]any{
				"ended_at":         closeAt,
				"last_seen_at":     lastSeen,
				"duration_seconds": seconds,
				"end_reason":       endReason,
				"updated_at":       timebase.Now(),
			})
		if res.Error != nil {
			return fmt.Errorf("close agent interval %d: %w", id, res.Error)
		}
		if res.RowsAffected > 0 {
			return markAgentIntervalRangeTx(tx, row.Domain, row.StartedAt, closeAt)
		}
		return nil
	})
}

func (r *ReportRepository) TouchIntervals(ctx context.Context, ids []uint64, at time.Time) error {
	if len(ids) == 0 {
		return nil
	}
	return r.db.WithContext(ctx).Model(&model.AgentStateInterval{}).
		Where("id IN ? AND ended_at IS NULL", ids).
		Updates(map[string]any{"last_seen_at": timebase.In(at), "updated_at": timebase.Now()}).Error
}

func (r *ReportRepository) CloseStaleOpen(ctx context.Context, endReason string) (int64, error) {
	var rows []model.AgentStateInterval
	if err := r.db.WithContext(ctx).Where("ended_at IS NULL").Find(&rows).Error; err != nil {
		return 0, fmt.Errorf("list stale agent intervals: %w", err)
	}
	var affected int64
	for _, row := range rows {
		endedAt := row.StartedAt
		if row.LastSeenAt != nil && row.LastSeenAt.After(endedAt) {
			endedAt = *row.LastSeenAt
		}
		var seconds int64
		if endedAt.After(row.StartedAt) {
			seconds = int64(endedAt.Sub(row.StartedAt) / time.Second)
		}
		err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			res := tx.Model(&model.AgentStateInterval{}).
				Where("id = ? AND ended_at IS NULL", row.ID).
				Updates(map[string]any{
					"ended_at":         endedAt,
					"last_seen_at":     endedAt,
					"duration_seconds": seconds,
					"end_reason":       endReason,
					"updated_at":       timebase.Now(),
				})
			if res.Error != nil {
				return fmt.Errorf("close stale agent interval %d: %w", row.ID, res.Error)
			}
			if res.RowsAffected > 0 {
				affected += res.RowsAffected
				return markAgentIntervalRangeTx(tx, row.Domain, row.StartedAt, endedAt)
			}
			return nil
		})
		if err != nil {
			return affected, err
		}
	}
	return affected, nil
}

// DeleteClosedIntervalsBefore removes expired closed intervals and purges the
// corresponding report state buckets/rollups. Only domains whose deleted
// interval actually overlapped the cutoff hour are marked dirty.
func (r *ReportRepository) DeleteClosedIntervalsBefore(ctx context.Context, cutoff time.Time, limit int) (int64, error) {
	if limit <= 0 {
		limit = 1000
	}
	cutoffAt := timebase.In(cutoff)
	cutoffBucket := timebase.StartOfHour(cutoffAt)
	var deleted int64
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var rows []model.AgentStateInterval
		if err := tx.Select("id", "domain", "started_at", "ended_at").
			Where("ended_at IS NOT NULL AND ended_at < ?", cutoffAt).
			Order("id").
			Limit(limit).
			Find(&rows).Error; err != nil {
			return fmt.Errorf("list expired agent intervals: %w", err)
		}
		var ids []uint64
		touchedDomains := make(map[string]struct{})
		for _, row := range rows {
			ids = append(ids, row.ID)
			domain := normalizeFlowDomain(row.Domain)
			if domain == "" || row.EndedAt == nil || row.EndedAt.IsZero() {
				continue
			}
			// Only an interval ending after the cutoff bucket start has
			// facts inside the crossing hour that must be rebuilt.
			if !row.EndedAt.Before(cutoffBucket) {
				touchedDomains[domain] = struct{}{}
			}
		}
		if len(ids) > 0 {
			res := tx.Where("id IN ?", ids).Delete(&model.AgentStateInterval{})
			if res.Error != nil {
				return fmt.Errorf("delete expired agent intervals: %w", res.Error)
			}
			deleted = res.RowsAffected
		}
		if err := purgeReportKindBeforeTx(tx, model.ReportKindAgentState, cutoffBucket, cutoffAt); err != nil {
			return err
		}
		if len(touchedDomains) > 0 {
			marks := make(map[reportDirtyKey]struct{}, len(touchedDomains))
			for domain := range touchedDomains {
				addReportMark(marks, model.ReportKindAgentState, domain, cutoffBucket)
			}
			return markReportBucketsDirty(tx, marks)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return deleted, nil
}

// --- reports.QueryStore ---

func (r *ReportRepository) ForEachCallRow(
	ctx context.Context,
	domain string,
	from, to time.Time,
	fn func(reports.CallRow) error,
) error {
	query := r.db.WithContext(ctx).Model(&model.CDRCall{}).
		Select("started_at, direction, answered_at, first_agent_answered_at, bill_seconds, agent_talk_seconds").
		Where("domain = ?", normalizeFlowDomain(domain))
	if !from.IsZero() {
		query = query.Where("started_at >= ?", timebase.In(from))
	}
	if !to.IsZero() {
		query = query.Where("started_at < ?", timebase.In(to))
	}
	rows, err := query.Order("started_at, id").Rows()
	if err != nil {
		return fmt.Errorf("report call rows: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var row reports.CallRow
		var answeredAt, firstAgentAnsweredAt *time.Time
		if err := rows.Scan(
			&row.StartedAt,
			&row.Direction,
			&answeredAt,
			&firstAgentAnsweredAt,
			&row.BillSeconds,
			&row.AgentTalkSeconds,
		); err != nil {
			return fmt.Errorf("scan report call row: %w", err)
		}
		row.StartedAt = timebase.In(row.StartedAt)
		row.AnsweredAt = derefTime(answeredAt)
		row.FirstAgentAnsweredAt = derefTime(firstAgentAnsweredAt)
		if err := fn(row); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate report call rows: %w", err)
	}
	return nil
}

func (r *ReportRepository) ForEachQueueAttemptRow(
	ctx context.Context,
	domain string,
	from, to time.Time,
	queueName string,
	fn func(reports.QueueAttemptRow) error,
) error {
	query := r.db.WithContext(ctx).Model(&model.CDRQueueAttempt{}).
		Select("queue_name, enqueued_at, wait_seconds, service_level_target_seconds, result, finished").
		Where("domain = ?", normalizeFlowDomain(domain))
	if !from.IsZero() {
		query = query.Where("enqueued_at >= ?", timebase.In(from))
	}
	if !to.IsZero() {
		query = query.Where("enqueued_at < ?", timebase.In(to))
	}
	if queueName != "" {
		query = query.Where("queue_name = ?", queueName)
	}
	rows, err := query.Order("enqueued_at, id").Rows()
	if err != nil {
		return fmt.Errorf("report queue attempt rows: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var row reports.QueueAttemptRow
		if err := rows.Scan(
			&row.QueueName,
			&row.EnqueuedAt,
			&row.WaitSeconds,
			&row.ServiceLevelTargetSeconds,
			&row.Result,
			&row.Finished,
		); err != nil {
			return fmt.Errorf("scan report queue attempt row: %w", err)
		}
		row.EnqueuedAt = timebase.In(row.EnqueuedAt)
		if err := fn(row); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate report queue attempt rows: %w", err)
	}
	return nil
}

func (r *ReportRepository) ForEachAgentLegRow(
	ctx context.Context,
	domain string,
	from, to time.Time,
	userID uint64,
	fn func(reports.AgentLegRow) error,
) error {
	query := r.db.WithContext(ctx).Table("cdr_legs").
		Select("user_id, call_id, device_number, COALESCE(queue_attempt_id, '') AS queue_attempt_id, queue_name, started_at, answered_at, bill_seconds").
		Where("domain = ? AND leg_role = ? AND user_id > 0",
			normalizeFlowDomain(domain), "agent")
	if !from.IsZero() {
		query = query.Where("started_at >= ?", timebase.In(from))
	}
	if !to.IsZero() {
		query = query.Where("started_at < ?", timebase.In(to))
	}
	if userID > 0 {
		query = query.Where("user_id = ?", userID)
	}
	rows, err := query.Order("started_at, id").Rows()
	if err != nil {
		return fmt.Errorf("report agent leg rows: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var row reports.AgentLegRow
		var answeredAt *time.Time
		if err := rows.Scan(
			&row.UserID,
			&row.CallID,
			&row.DeviceNumber,
			&row.QueueAttemptID,
			&row.QueueName,
			&row.StartedAt,
			&answeredAt,
			&row.BillSeconds,
		); err != nil {
			return fmt.Errorf("scan report agent leg row: %w", err)
		}
		row.StartedAt = timebase.In(row.StartedAt)
		row.AnsweredAt = derefTime(answeredAt)
		if err := fn(row); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate report agent leg rows: %w", err)
	}
	return nil
}

func (r *ReportRepository) ForEachAgentInterval(
	ctx context.Context,
	domain string,
	userID uint64,
	from, to time.Time,
	fn func(reports.StateInterval) error,
) error {
	query := r.db.WithContext(ctx).Model(&model.AgentStateInterval{}).
		Select("id, domain, user_id, device_number, state, pause_reason, call_id, "+
			"started_at, ended_at, last_seen_at, duration_seconds, end_reason").
		Where("domain = ?", normalizeFlowDomain(domain))
	if !from.IsZero() {
		query = query.Where("started_at < ? AND (ended_at IS NULL OR ended_at > ?)", timebase.In(to), timebase.In(from))
	}
	if userID > 0 {
		query = query.Where("user_id = ?", userID)
	}
	rows, err := query.Order("started_at, id").Rows()
	if err != nil {
		return fmt.Errorf("report agent intervals: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var row reports.StateInterval
		var endedAt, lastSeenAt *time.Time
		if err := rows.Scan(
			&row.ID,
			&row.Domain,
			&row.UserID,
			&row.DeviceNumber,
			&row.State,
			&row.PauseReason,
			&row.CallID,
			&row.StartedAt,
			&endedAt,
			&lastSeenAt,
			&row.DurationSeconds,
			&row.EndReason,
		); err != nil {
			return fmt.Errorf("scan report agent interval: %w", err)
		}
		row.StartedAt = timebase.In(row.StartedAt)
		row.EndedAt = derefTime(endedAt)
		row.LastSeenAt = derefTime(lastSeenAt)
		if err := fn(row); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate report agent intervals: %w", err)
	}
	return nil
}

func (r *ReportRepository) ReportAgentUsers(ctx context.Context, domain string) ([]reports.UserRow, error) {
	var rows []model.User
	if err := r.db.WithContext(ctx).
		Where("domain = ? AND role = ?", normalizeFlowDomain(domain), UserRoleAgent).
		Order("id").
		Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("report agent users: %w", err)
	}
	result := make([]reports.UserRow, 0, len(rows))
	for _, row := range rows {
		result = append(result, reports.UserRow{
			UserID:      row.ID,
			Username:    row.Username,
			DisplayName: row.DisplayName,
			Enabled:     row.Enabled,
		})
	}
	return result, nil
}

// PurgeCDRBefore removes one batch of expired calls and all rows attached to
// those calls in a single transaction. Report state buckets crossing the
// retention cutoff are marked dirty so a partial hour is rebuilt, while fully
// expired buckets and rollups are deleted.
func (r *CDRRepository) PurgeCDRBefore(ctx context.Context, cutoff time.Time, batch int, node string) (int64, error) {
	if batch <= 0 {
		batch = 1000
	}
	cutoffAt := timebase.In(cutoff)
	cutoffBucket := timebase.StartOfHour(cutoffAt)
	db := r.db.WithContext(ctx)
	nodeFilter := func(q *gorm.DB) *gorm.DB {
		if node != "" {
			return q.Where("node = ?", node)
		}
		return q
	}
	type callRow struct {
		Node      string
		CallID    string
		Domain    string
		StartedAt time.Time
	}
	var calls []callRow
	q := nodeFilter(db.Model(&model.CDRCall{})).
		Select("node", "call_id", "domain", "started_at").
		Where("started_at < ?", cutoffAt).
		Order("started_at, id").
		Limit(batch)
	if err := q.Find(&calls).Error; err != nil {
		return 0, fmt.Errorf("list expired cdr calls: %w", err)
	}
	keys := make([]nodeCallPair, 0, len(calls))
	seen := make(map[nodeCallPair]struct{}, len(calls))
	callDomain := make(map[nodeCallPair]string, len(calls))
	for _, call := range calls {
		k := nodeCallPair{Node: call.Node, CallID: call.CallID}
		if _, ok := seen[k]; ok {
			continue
		}
		seen[k] = struct{}{}
		callDomain[k] = normalizeFlowDomain(call.Domain)
		keys = append(keys, k)
	}
	var deleted int64
	err := r.transaction(ctx, func(tx *gorm.DB) error {
		marks := make(map[reportDirtyKey]struct{})
		for _, call := range calls {
			domain := normalizeFlowDomain(call.Domain)
			if domain == "" {
				continue
			}
			if !call.StartedAt.Before(cutoffBucket) {
				addReportMark(marks, model.ReportKindCalls, domain, call.StartedAt)
			}
		}
		attributionPairs := make(map[domainCallPair]struct{})
		for _, call := range calls {
			if domain := normalizeFlowDomain(call.Domain); domain != "" {
				attributionPairs[domainCallPair{Domain: domain, CallID: call.CallID}] = struct{}{}
			}
		}
		// Collect leg/attempt buckets and attribution domains in chunks.
		type legRow struct {
			Node      string
			CallID    string
			Domain    string
			StartedAt time.Time
		}
		for start := 0; start < len(keys); start += 200 {
			end := start + 200
			if end > len(keys) {
				end = len(keys)
			}
			chunk := keys[start:end]
			var legs []legRow
			if err := nodeCallPairQuery(tx.Model(&model.CDRLeg{}).
				Select("node", "call_id", "domain", "started_at"), chunk).Find(&legs).Error; err != nil {
				return fmt.Errorf("load purge leg times: %w", err)
			}
			for _, leg := range legs {
				domain := normalizeFlowDomain(leg.Domain)
				if domain == "" {
					domain = callDomain[nodeCallPair{Node: leg.Node, CallID: leg.CallID}]
				}
				if domain != "" {
					attributionPairs[domainCallPair{Domain: domain, CallID: leg.CallID}] = struct{}{}
					if !leg.StartedAt.Before(cutoffBucket) {
						addReportMark(marks, model.ReportKindAgentActivity, domain, leg.StartedAt)
					}
				}
			}
			type attemptRow struct {
				Node       string
				CallID     string
				Domain     string
				EnqueuedAt time.Time
			}
			var attempts []attemptRow
			if err := nodeCallPairQuery(tx.Model(&model.CDRQueueAttempt{}).
				Select("node", "call_id", "domain", "enqueued_at"), chunk).Find(&attempts).Error; err != nil {
				return fmt.Errorf("load purge attempt times: %w", err)
			}
			for _, attempt := range attempts {
				domain := normalizeFlowDomain(attempt.Domain)
				if domain == "" {
					domain = callDomain[nodeCallPair{Node: attempt.Node, CallID: attempt.CallID}]
				}
				if domain != "" && !attempt.EnqueuedAt.Before(cutoffBucket) {
					addReportMark(marks, model.ReportKindQueues, domain, attempt.EnqueuedAt)
				}
			}
		}
		// Attribution rows are looked up by every domain observed on the
		// deleted call/leg pair, covering cross-domain leg metadata.
		pairList := make([]domainCallPair, 0, len(attributionPairs))
		for pair := range attributionPairs {
			pairList = append(pairList, pair)
		}
		sort.Slice(pairList, func(i, j int) bool {
			if pairList[i].Domain != pairList[j].Domain {
				return pairList[i].Domain < pairList[j].Domain
			}
			return pairList[i].CallID < pairList[j].CallID
		})
		deleteAttribution := make(map[domainCallPair]struct{})
		for start := 0; start < len(pairList); start += 200 {
			end := start + 200
			if end > len(pairList) {
				end = len(pairList)
			}
			chunk := pairList[start:end]
			var rows []model.ReportAnsweredCall
			if err := domainCallPairQuery(tx.Model(&model.ReportAnsweredCall{}).
				Select("domain", "call_id", "bucket_start"), chunk).Find(&rows).Error; err != nil {
				return fmt.Errorf("load purge answered attributions: %w", err)
			}
			for _, row := range rows {
				pair := domainCallPair{Domain: normalizeFlowDomain(row.Domain), CallID: row.CallID}
				deleteAttribution[pair] = struct{}{}
				if !row.BucketStart.Before(cutoffBucket) {
					addReportMark(marks, model.ReportKindAgentActivity, pair.Domain, row.BucketStart)
				}
			}
		}
		// Delete children and calls in chunks.
		for start := 0; start < len(keys); start += 200 {
			end := start + 200
			if end > len(keys) {
				end = len(keys)
			}
			chunk := keys[start:end]
			for _, target := range []any{&model.CDRQueueAttempt{}, &model.CDRLeg{}} {
				if err := nodeCallPairQuery(tx, chunk).Delete(target).Error; err != nil {
					return fmt.Errorf("purge cdr child rows: %w", err)
				}
			}
			res := nodeCallPairQuery(tx, chunk).Delete(&model.CDRCall{})
			if res.Error != nil {
				return fmt.Errorf("purge cdr calls: %w", res.Error)
			}
			deleted += res.RowsAffected
		}
		attrList := make([]domainCallPair, 0, len(deleteAttribution))
		for pair := range deleteAttribution {
			attrList = append(attrList, pair)
		}
		sort.Slice(attrList, func(i, j int) bool {
			if attrList[i].Domain != attrList[j].Domain {
				return attrList[i].Domain < attrList[j].Domain
			}
			return attrList[i].CallID < attrList[j].CallID
		})
		for start := 0; start < len(attrList); start += 200 {
			end := start + 200
			if end > len(attrList) {
				end = len(attrList)
			}
			chunk := attrList[start:end]
			if err := domainCallPairQuery(tx, chunk).Delete(&model.ReportAnsweredCall{}).Error; err != nil {
				return fmt.Errorf("purge answered call attribution: %w", err)
			}
		}
		now := timebase.Now()
		for _, kind := range []string{model.ReportKindCalls, model.ReportKindQueues, model.ReportKindAgentActivity} {
			if err := purgeReportKindBeforeTx(tx, kind, cutoffBucket, now); err != nil {
				return err
			}
		}
		if len(marks) > 0 {
			filtered := make(map[reportDirtyKey]struct{}, len(marks))
			for key := range marks {
				if key.kind == "" || key.bucket.Before(cutoffBucket) {
					continue
				}
				filtered[key] = struct{}{}
			}
			if err := markReportBucketsDirty(tx, filtered); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return deleted, nil
}

type nodeCallPair struct {
	Node   string
	CallID string
}

type domainCallPair struct {
	Domain string
	CallID string
}

func nodeCallPairQuery(tx *gorm.DB, pairs []nodeCallPair) *gorm.DB {
	if len(pairs) == 0 {
		return tx.Where("1 = 0")
	}
	parts := make([]string, 0, len(pairs))
	args := make([]any, 0, len(pairs)*2)
	for _, pair := range pairs {
		parts = append(parts, "(node = ? AND call_id = ?)")
		args = append(args, pair.Node, pair.CallID)
	}
	return tx.Where(strings.Join(parts, " OR "), args...)
}

func domainCallPairQuery(tx *gorm.DB, pairs []domainCallPair) *gorm.DB {
	if len(pairs) == 0 {
		return tx.Where("1 = 0")
	}
	parts := make([]string, 0, len(pairs))
	args := make([]any, 0, len(pairs)*2)
	for _, pair := range pairs {
		parts = append(parts, "(domain = ? AND call_id = ?)")
		args = append(args, pair.Domain, pair.CallID)
	}
	return tx.Where(strings.Join(parts, " OR "), args...)
}
