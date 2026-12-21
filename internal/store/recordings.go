package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/sjlit/opencc/internal/retention"
	"github.com/sjlit/opencc/internal/store/model"
)

var ErrRecordingNotFound = errors.New("recording not found")

const (
	RecordingStatusRecording   = "recording"
	RecordingStatusCompleted   = "completed"
	RecordingStatusFailed      = "failed"
	RecordingStatusInterrupted = "interrupted"
	RecordingStatusMissing     = "missing"
	RecordingStatusPurged      = "purged"
)

type Recording struct {
	ID           uint64
	RecordingID  string
	Domain       string
	Node         string
	CallID       string
	LegID        string
	UserID       uint64
	DeviceNumber string
	FilePath     string
	Status       string
	StartedAt    time.Time
	StoppedAt    *time.Time
	SizeBytes    int64
	Error        string
	PurgedAt     *time.Time
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

type RecordingRepository struct {
	db *gorm.DB
}

func (s *Store) Recordings() *RecordingRepository {
	return &RecordingRepository{db: s.db}
}

func recordingFromModel(row model.Recording) Recording {
	return Recording{
		ID:           row.ID,
		RecordingID:  row.RecordingID,
		Domain:       row.Domain,
		Node:         row.Node,
		CallID:       row.CallID,
		LegID:        row.LegID,
		UserID:       row.UserID,
		DeviceNumber: row.DeviceNumber,
		FilePath:     row.FilePath,
		Status:       row.Status,
		StartedAt:    row.StartedAt,
		StoppedAt:    row.StoppedAt,
		SizeBytes:    row.SizeBytes,
		Error:        row.Error,
		PurgedAt:     row.PurgedAt,
		CreatedAt:    row.CreatedAt,
		UpdatedAt:    row.UpdatedAt,
	}
}

// UpsertRecordingStarted inserts the initial metadata row once. A duplicate
// start callback is a no-op.
func (r *RecordingRepository) UpsertRecordingStarted(ctx context.Context, rec Recording) error {
	now := time.Now()
	row := model.Recording{
		RecordingID:  rec.RecordingID,
		Domain:       normalizeFlowDomain(rec.Domain),
		Node:         rec.Node,
		CallID:       rec.CallID,
		LegID:        rec.LegID,
		UserID:       rec.UserID,
		DeviceNumber: rec.DeviceNumber,
		FilePath:     rec.FilePath,
		Status:       RecordingStatusRecording,
		StartedAt:    rec.StartedAt,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "recording_id"}},
		DoNothing: true,
	}).Create(&row).Error; err != nil {
		return fmt.Errorf("insert recording %s: %w", rec.RecordingID, err)
	}
	return nil
}

// UpsertRecordingStopped writes the final metadata row. It creates the row if
// the start callback was lost (for example a crash between start and insert).
func (r *RecordingRepository) UpsertRecordingStopped(ctx context.Context, rec Recording) error {
	now := time.Now()
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = now
	}
	row := model.Recording{
		RecordingID:  rec.RecordingID,
		Domain:       normalizeFlowDomain(rec.Domain),
		Node:         rec.Node,
		CallID:       rec.CallID,
		LegID:        rec.LegID,
		UserID:       rec.UserID,
		DeviceNumber: rec.DeviceNumber,
		FilePath:     rec.FilePath,
		Status:       rec.Status,
		StartedAt:    rec.StartedAt,
		StoppedAt:    rec.StoppedAt,
		SizeBytes:    rec.SizeBytes,
		Error:        rec.Error,
		CreatedAt:    rec.CreatedAt,
		UpdatedAt:    now,
	}
	if err := r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "recording_id"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"domain", "node", "call_id", "leg_id", "user_id", "device_number",
			"file_path", "status", "started_at", "stopped_at", "size_bytes",
			"error", "updated_at",
		}),
	}).Create(&row).Error; err != nil {
		return fmt.Errorf("upsert stopped recording %s: %w", rec.RecordingID, err)
	}
	return nil
}

func (r *RecordingRepository) GetRecording(ctx context.Context, domain, recordingID string) (*Recording, error) {
	domain = normalizeFlowDomain(domain)
	var row model.Recording
	err := r.db.WithContext(ctx).
		Where("domain = ? AND recording_id = ?", domain, recordingID).
		First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrRecordingNotFound
		}
		return nil, fmt.Errorf("get recording %s: %w", recordingID, err)
	}
	rec := recordingFromModel(row)
	return &rec, nil
}

func (r *RecordingRepository) MarkRecordingMissing(ctx context.Context, domain, recordingID string) error {
	domain = normalizeFlowDomain(domain)
	res := r.db.WithContext(ctx).Model(&model.Recording{}).
		Where("domain = ? AND recording_id = ? AND status NOT IN ?", domain, recordingID,
			[]string{RecordingStatusPurged, RecordingStatusInterrupted}).
		Updates(map[string]any{
			"status":     RecordingStatusMissing,
			"updated_at": time.Now(),
		})
	if res.Error != nil {
		return fmt.Errorf("mark recording missing %s: %w", recordingID, res.Error)
	}
	return nil
}

// MarkInProgressInterrupted closes rows left in recording state by a previous
// process. It is called during startup before new recordings begin.
func (r *RecordingRepository) MarkInProgressInterrupted(ctx context.Context, at time.Time) (int64, error) {
	res := r.db.WithContext(ctx).Model(&model.Recording{}).
		Where("status = ?", RecordingStatusRecording).
		Updates(map[string]any{
			"status":     RecordingStatusInterrupted,
			"stopped_at": at,
			"error":      "process_restart",
			"updated_at": at,
		})
	if res.Error != nil {
		return 0, fmt.Errorf("mark interrupted recordings: %w", res.Error)
	}
	return res.RowsAffected, nil
}

func (r *RecordingRepository) ListPurgeableRecordings(
	ctx context.Context,
	cutoff time.Time,
	limit int,
) ([]retention.RecordingCandidate, error) {
	if limit <= 0 {
		limit = 1000
	}
	var rows []model.Recording
	err := r.db.WithContext(ctx).
		Where("status IN ? AND COALESCE(stopped_at, updated_at) < ?",
			[]string{
				RecordingStatusCompleted,
				RecordingStatusFailed,
				RecordingStatusInterrupted,
				RecordingStatusMissing,
			}, cutoff).
		Order("id").
		Limit(limit).
		Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list purgeable recordings: %w", err)
	}
	result := make([]retention.RecordingCandidate, 0, len(rows))
	for _, row := range rows {
		result = append(result, retention.RecordingCandidate{
			ID:          row.ID,
			RecordingID: row.RecordingID,
			FilePath:    row.FilePath,
		})
	}
	return result, nil
}

func (r *RecordingRepository) MarkRecordingPurged(ctx context.Context, id uint64, at time.Time) error {
	res := r.db.WithContext(ctx).Model(&model.Recording{}).
		Where("id = ?", id).
		Updates(map[string]any{
			"status":     RecordingStatusPurged,
			"file_path":  "",
			"size_bytes": 0,
			"purged_at":  at,
			"updated_at": at,
		})
	if res.Error != nil {
		return fmt.Errorf("mark recording purged %d: %w", id, res.Error)
	}
	return nil
}
