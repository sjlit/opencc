package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/sjlit/opencc/internal/cdr"
	"github.com/sjlit/opencc/internal/store/model"
	"github.com/sjlit/opencc/internal/timebase"
)

// --- cdr.CheckpointStore implementation on Store ---

func (s *Store) SaveCallCheckpoint(ctx context.Context, record cdr.Record) error {
	if s == nil || s.db == nil {
		return errors.New("store is not open")
	}
	call := record.Call
	if call.Node == "" || call.CallID == "" {
		return nil
	}
	data, err := json.Marshal(record)
	if err != nil {
		return fmt.Errorf("encode cdr call checkpoint: %w", err)
	}
	now := timebase.Now()
	row := model.CDRCallCheckpoint{
		Node:      call.Node,
		CallID:    call.CallID,
		Domain:    normalizeFlowDomain(call.Domain),
		CallMonth: timebase.MonthKey(call.StartedAt),
		StartedAt: timebase.In(call.StartedAt),
		Snapshot:  string(data),
		UpdatedAt: now,
	}
	if err := s.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "node"}, {Name: "call_id"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"domain", "call_month", "started_at", "snapshot", "updated_at",
		}),
	}).Create(&row).Error; err != nil {
		return fmt.Errorf("save cdr call checkpoint %s/%s: %w", call.Node, call.CallID, err)
	}
	return nil
}

func (s *Store) DeleteCallCheckpoint(ctx context.Context, node, callID string) error {
	if s == nil || s.db == nil {
		return nil
	}
	if err := s.db.WithContext(ctx).
		Where("node = ? AND call_id = ?", node, callID).
		Delete(&model.CDRCallCheckpoint{}).Error; err != nil {
		return fmt.Errorf("delete cdr call checkpoint %s/%s: %w", node, callID, err)
	}
	return nil
}

func (s *Store) SaveQueueAttemptCheckpoint(ctx context.Context, record cdr.QueueAttemptRecord) error {
	if s == nil || s.db == nil {
		return errors.New("store is not open")
	}
	if record.ID == "" {
		return nil
	}
	data, err := json.Marshal(record)
	if err != nil {
		return fmt.Errorf("encode cdr queue checkpoint: %w", err)
	}
	now := timebase.Now()
	row := model.CDRQueueAttemptCheckpoint{
		ID:         record.ID,
		Domain:     normalizeFlowDomain(record.Domain),
		Node:       record.Node,
		CallID:     record.CallID,
		QueueName:  record.QueueName,
		CallMonth:  timebase.MonthKey(record.CallStartedAt),
		EnqueuedAt: timebase.In(record.EnqueuedAt),
		Snapshot:   string(data),
		UpdatedAt:  now,
	}
	if err := s.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"domain", "node", "call_id", "queue_name", "call_month",
			"enqueued_at", "snapshot", "updated_at",
		}),
	}).Create(&row).Error; err != nil {
		return fmt.Errorf("save cdr queue checkpoint %s: %w", record.ID, err)
	}
	return nil
}

func (s *Store) DeleteQueueAttemptCheckpoint(ctx context.Context, id string) error {
	if s == nil || s.db == nil {
		return nil
	}
	if err := s.db.WithContext(ctx).
		Where("id = ?", id).Delete(&model.CDRQueueAttemptCheckpoint{}).Error; err != nil {
		return fmt.Errorf("delete cdr queue checkpoint %s: %w", id, err)
	}
	return nil
}

// ListCallCheckpoints decodes active-call checkpoints, optionally restricted
// to the given node names (empty means all nodes).
func (s *Store) ListCallCheckpoints(ctx context.Context, nodes []string) ([]cdr.Record, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("store is not open")
	}
	query := s.db.WithContext(ctx).Model(&model.CDRCallCheckpoint{})
	if len(nodes) > 0 {
		query = query.Where("node IN ?", nodes)
	}
	var rows []model.CDRCallCheckpoint
	if err := query.Order("updated_at").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list cdr call checkpoints: %w", err)
	}
	result := make([]cdr.Record, 0, len(rows))
	for _, row := range rows {
		var record cdr.Record
		if err := json.Unmarshal([]byte(row.Snapshot), &record); err != nil {
			// A single malformed checkpoint must not prevent startup recovery
			// of every other active call; log and leave it for operator review.
			log.Printf("skip corrupt cdr call checkpoint %s/%s: %v", row.Node, row.CallID, err)
			continue
		}
		if record.Call.StartedAt.IsZero() && !row.StartedAt.IsZero() {
			record.Call.StartedAt = row.StartedAt
		}
		if record.Call.Domain == "" {
			record.Call.Domain = row.Domain
		}
		result = append(result, record)
	}
	return result, nil
}

// ListQueueAttemptCheckpoints decodes active queue-attempt checkpoints,
// optionally restricted to the given node names.
func (s *Store) ListQueueAttemptCheckpoints(ctx context.Context, nodes []string) ([]cdr.QueueAttemptRecord, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("store is not open")
	}
	query := s.db.WithContext(ctx).Model(&model.CDRQueueAttemptCheckpoint{})
	if len(nodes) > 0 {
		query = query.Where("node IN ?", nodes)
	}
	var rows []model.CDRQueueAttemptCheckpoint
	if err := query.Order("updated_at").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list cdr queue checkpoints: %w", err)
	}
	result := make([]cdr.QueueAttemptRecord, 0, len(rows))
	for _, row := range rows {
		var record cdr.QueueAttemptRecord
		if err := json.Unmarshal([]byte(row.Snapshot), &record); err != nil {
			log.Printf("skip corrupt cdr queue checkpoint %s: %v", row.ID, err)
			continue
		}
		if record.EnqueuedAt.IsZero() && !row.EnqueuedAt.IsZero() {
			record.EnqueuedAt = row.EnqueuedAt
		}
		result = append(result, record)
	}
	return result, nil
}

// StaleCallCheckpoints returns active checkpoints updated before the cutoff.
// It is used by the janitor path for stale active rows.
func (s *Store) StaleCallCheckpoints(ctx context.Context, before time.Time, limit int) ([]cdr.Record, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("store is not open")
	}
	if limit <= 0 {
		limit = 500
	}
	var rows []model.CDRCallCheckpoint
	if err := s.db.WithContext(ctx).
		Where("updated_at < ?", before).
		Order("updated_at").
		Limit(limit).
		Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list stale cdr checkpoints: %w", err)
	}
	result := make([]cdr.Record, 0, len(rows))
	for _, row := range rows {
		var record cdr.Record
		if err := json.Unmarshal([]byte(row.Snapshot), &record); err != nil {
			continue
		}
		result = append(result, record)
	}
	return result, nil
}

func (s *Store) StaleQueueAttemptCheckpoints(ctx context.Context, before time.Time) ([]cdr.QueueAttemptRecord, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("store is not open")
	}
	var rows []model.CDRQueueAttemptCheckpoint
	if err := s.db.WithContext(ctx).Where("updated_at < ?", before).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list stale cdr queue checkpoints: %w", err)
	}
	result := make([]cdr.QueueAttemptRecord, 0, len(rows))
	for _, row := range rows {
		var record cdr.QueueAttemptRecord
		if err := json.Unmarshal([]byte(row.Snapshot), &record); err != nil {
			continue
		}
		result = append(result, record)
	}
	return result, nil
}

// ensure gorm is retained for compile-time reference in this file.
var _ = gorm.ErrRecordNotFound
