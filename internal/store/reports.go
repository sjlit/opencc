package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/sjlit/opencc/internal/reports/facts"
	"github.com/sjlit/opencc/internal/reportstate"
	"github.com/sjlit/opencc/internal/store/model"
	"github.com/sjlit/opencc/internal/timebase"
)

// ReportRepository backs agent state history persistence and report queries.
type ReportRepository struct {
	db          *gorm.DB
	querySource CDRReportSource
	rollups     rollupBucketStore
}

func (s *Store) Reports() *ReportRepository {
	repo := &ReportRepository{db: s.db}
	if backend := s.CDR(); backend != nil {
		repo.querySource = backend
		if rollups, ok := backend.(rollupBucketStore); ok {
			repo.rollups = rollups
		}
	}
	return repo
}

// --- facts.HistoryStore ---

func (r *ReportRepository) CreateInterval(ctx context.Context, row facts.StateInterval) (uint64, error) {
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
		return reportstate.MarkAgentIntervalStartTx(tx, m.Domain, m.StartedAt)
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
			return reportstate.MarkAgentIntervalRangeTx(tx, row.Domain, row.StartedAt, closeAt)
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
				return reportstate.MarkAgentIntervalRangeTx(tx, row.Domain, row.StartedAt, endedAt)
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
			marks := reportstate.NewDirtySet()
			for domain := range touchedDomains {
				marks.Add(model.ReportKindAgentState, domain, cutoffBucket)
			}
			return marks.MarkTx(tx)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return deleted, nil
}

// --- facts.QueryStore ---

func (r *ReportRepository) ForEachCallRow(
	ctx context.Context, domain string, from, to time.Time, fn func(facts.CallRow) error,
) error {
	if r.querySource == nil {
		return errors.New("cdr backend is not configured")
	}
	return r.querySource.ForEachCallRow(ctx, domain, from, to, fn)
}

func (r *ReportRepository) ForEachQueueAttemptRow(
	ctx context.Context, domain string, from, to time.Time, queueName string, fn func(facts.QueueAttemptRow) error,
) error {
	if r.querySource == nil {
		return errors.New("cdr backend is not configured")
	}
	return r.querySource.ForEachQueueAttemptRow(ctx, domain, from, to, queueName, fn)
}

func (r *ReportRepository) ForEachAgentLegRow(
	ctx context.Context, domain string, from, to time.Time, userID uint64, fn func(facts.AgentLegRow) error,
) error {
	if r.querySource == nil {
		return errors.New("cdr backend is not configured")
	}
	return r.querySource.ForEachAgentLegRow(ctx, domain, from, to, userID, fn)
}

func (r *ReportRepository) ForEachAgentInterval(
	ctx context.Context,
	domain string,
	userID uint64,
	from, to time.Time,
	fn func(facts.StateInterval) error,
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
		var row facts.StateInterval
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

func (r *ReportRepository) ReportAgentUsers(ctx context.Context, domain string) ([]facts.UserRow, error) {
	var rows []model.User
	if err := r.db.WithContext(ctx).
		Where("domain = ? AND acd_enabled = ?", normalizeFlowDomain(domain), true).
		Order("id").
		Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("report agent users: %w", err)
	}
	result := make([]facts.UserRow, 0, len(rows))
	for _, row := range rows {
		result = append(result, facts.UserRow{
			UserID:      row.ID,
			Username:    row.Username,
			DisplayName: row.DisplayName,
			Enabled:     row.Enabled,
		})
	}
	return result, nil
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
